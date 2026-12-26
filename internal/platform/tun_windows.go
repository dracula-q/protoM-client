//go:build windows

package platform

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wintunRingCapacity = 0x400000 // 4 MiB Wintun ring buffer
	wintunCmdTimeout   = 15 * time.Second
)

// CheckWindowsTunPrivileges verifies Administrator elevation BEFORE loading
// Wintun or modifying OS routes/DNS.
func CheckWindowsTunPrivileges() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return fmt.Errorf("%w: Administrator privileges (or privileged TUN helper) are required on Windows", ErrTunPermission)
	}
	return nil
}

// ValidateWintunDLL resolves wintun.dll via ResolveWintunDLLPath (checking an
// explicit path/directory or next to os.Executable(), never searching PATH),
// verifies the PE architecture matches runtime.GOARCH, and (when expectedSHA256
// is non-empty) verifies the SHA-256 digest.
func ValidateWintunDLL(explicit, expectedSHA256 string) (string, error) {
	fullPath, err := ResolveWintunDLLPath(explicit)
	if err != nil {
		return "", err
	}
	if err := verifyPEArchitecture(fullPath, runtime.GOARCH); err != nil {
		return "", err
	}
	if want := strings.TrimSpace(expectedSHA256); want != "" {
		wantBytes, err := hex.DecodeString(want)
		if err != nil || len(wantBytes) != sha256.Size {
			return "", fmt.Errorf("%w: invalid expected SHA-256 hex digest", ErrWintunInvalid)
		}
		got, err := fileSHA256(fullPath)
		if err != nil {
			return "", fmt.Errorf("%w: hash %s: %v", ErrWintunInvalid, fullPath, err)
		}
		if subtle.ConstantTimeCompare(got[:], wantBytes) != 1 {
			return "", fmt.Errorf("%w: SHA-256 mismatch for %s", ErrWintunInvalid, fullPath)
		}
	}
	return fullPath, nil
}

func verifyPEArchitecture(path, goarch string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%w: open %s: %v", ErrWintunInvalid, path, err)
	}
	defer f.Close()

	var dos [64]byte
	if _, err := io.ReadFull(f, dos[:]); err != nil {
		return fmt.Errorf("%w: truncated DOS header in %s", ErrWintunInvalid, path)
	}
	if dos[0] != 'M' || dos[1] != 'Z' {
		return fmt.Errorf("%w: %s is not a valid PE DLL", ErrWintunInvalid, path)
	}
	peOffset := int64(binary.LittleEndian.Uint32(dos[60:64]))
	var peHdr [6]byte
	if _, err := f.ReadAt(peHdr[:], peOffset); err != nil {
		return fmt.Errorf("%w: unreadable PE header in %s", ErrWintunInvalid, path)
	}
	if peHdr[0] != 'P' || peHdr[1] != 'E' || peHdr[2] != 0 || peHdr[3] != 0 {
		return fmt.Errorf("%w: invalid PE signature in %s", ErrWintunInvalid, path)
	}
	machine := binary.LittleEndian.Uint16(peHdr[4:6])
	var want uint16
	switch goarch {
	case "amd64":
		want = 0x8664
	case "arm64":
		want = 0xAA64
	case "386":
		want = 0x014C
	default:
		return fmt.Errorf("%w: unsupported Windows architecture %q", ErrUnsupported, goarch)
	}
	if machine != want {
		return fmt.Errorf("%w: %s machine 0x%04x does not match %s (0x%04x)", ErrWintunInvalid, path, machine, goarch, want)
	}
	return nil
}

func fileSHA256(path string) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := os.Open(path)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return sum, err
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

type wintunAPI struct {
	dll                *windows.LazyDLL
	createAdapter      *windows.LazyProc
	closeAdapter       *windows.LazyProc
	startSession       *windows.LazyProc
	endSession         *windows.LazyProc
	getReadWaitEvent   *windows.LazyProc
	receivePacket      *windows.LazyProc
	releaseRecvPacket  *windows.LazyProc
	allocateSendPacket *windows.LazyProc
	sendPacket         *windows.LazyProc
}

func loadWintun(fullPath string) (*wintunAPI, error) {
	// windows.NewLazyDLL with an absolute path loads strictly from fullPath.
	dll := windows.NewLazyDLL(fullPath)
	if err := dll.Load(); err != nil {
		return nil, fmt.Errorf("%w: load %s: %v", ErrWintunInvalid, fullPath, err)
	}
	api := &wintunAPI{
		dll:                dll,
		createAdapter:      dll.NewProc("WintunCreateAdapter"),
		closeAdapter:       dll.NewProc("WintunCloseAdapter"),
		startSession:       dll.NewProc("WintunStartSession"),
		endSession:         dll.NewProc("WintunEndSession"),
		getReadWaitEvent:   dll.NewProc("WintunGetReadWaitEvent"),
		receivePacket:      dll.NewProc("WintunReceivePacket"),
		releaseRecvPacket:  dll.NewProc("WintunReleaseReceivePacket"),
		allocateSendPacket: dll.NewProc("WintunAllocateSendPacket"),
		sendPacket:         dll.NewProc("WintunSendPacket"),
	}
	for _, p := range []*windows.LazyProc{
		api.createAdapter, api.closeAdapter, api.startSession, api.endSession,
		api.getReadWaitEvent, api.receivePacket, api.releaseRecvPacket,
		api.allocateSendPacket, api.sendPacket,
	} {
		if err := p.Find(); err != nil {
			return nil, fmt.Errorf("%w: missing export %s: %v", ErrWintunInvalid, p.Name, err)
		}
	}
	return api, nil
}

type windowsDefaultRouteV4 struct {
	Gateway string
	LocalIP string
}

type windowsDefaultRouteV6 struct {
	InterfaceIdx string
	Gateway      string
}

type windowsTunOps struct {
	runOutput         func(name string, args ...string) (string, error)
	findIfaceByIP     func(ip netip.Addr) (name string, ifIdx int)
	ifaceNameByIdx    func(idx int) string
	bypassJournalPath string
}

// DefaultTunBypassJournalPath returns the default crash-recovery journal path
// for Windows TUN bypass and split-tunnel exclude routes.
func DefaultTunBypassJournalPath() string {
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		return filepath.Join(pd, "protoM", "protom-tun-bypass.json")
	}
	return filepath.Join(os.TempDir(), "protom-tun-bypass.json")
}

func defaultWindowsTunOps() windowsTunOps {
	return windowsTunOps{
		runOutput:         runWinNetCmdOutput,
		bypassJournalPath: DefaultTunBypassJournalPath(),
	}
}

func (o windowsTunOps) run(name string, args ...string) error {
	_, err := o.runOutput(name, args...)
	return err
}

func (o windowsTunOps) queryDefaultRouteV4() (windowsDefaultRouteV4, error) {
	out, err := o.runOutput("route", "print", "0.0.0.0")
	if err != nil {
		return windowsDefaultRouteV4{}, err
	}
	return parseWindowsDefaultRouteV4(out)
}

func (o windowsTunOps) queryDefaultGatewayV4() (string, error) {
	r, err := o.queryDefaultRouteV4()
	if err != nil {
		return "", err
	}
	return r.Gateway, nil
}

func (o windowsTunOps) resolveIPv4Egress(defV4 windowsDefaultRouteV4) (dev string, ifIdx int) {
	if defV4.LocalIP != "" {
		if ip, err := netip.ParseAddr(defV4.LocalIP); err == nil {
			if o.findIfaceByIP != nil {
				dev, ifIdx = o.findIfaceByIP(ip)
			} else {
				dev, ifIdx = findNetInterfaceByIP(ip)
			}
		}
	}
	if ifIdx <= 0 {
		if out, err := o.runOutput("netsh", "interface", "ipv4", "show", "route"); err == nil {
			if idx, ok := parseWindowsDefaultIfIdxV4(out); ok && idx > 0 {
				ifIdx = idx
				if dev == "" {
					dev = o.resolveIfaceName(ifIdx)
				}
			}
		}
	}
	return dev, ifIdx
}

func (o windowsTunOps) resolveIfaceName(idx int) string {
	if idx <= 0 {
		return ""
	}
	if o.ifaceNameByIdx != nil {
		return o.ifaceNameByIdx(idx)
	}
	ifi, err := net.InterfaceByIndex(idx)
	if err != nil || ifi == nil {
		return ""
	}
	return ifi.Name
}

func findNetInterfaceByIP(target netip.Addr) (string, int) {
	target = target.Unmap()
	if !target.IsValid() {
		return "", 0
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", 0
	}
	for _, ifi := range ifaces {
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var raw net.IP
			switch v := a.(type) {
			case *net.IPNet:
				raw = v.IP
			case *net.IPAddr:
				raw = v.IP
			default:
				continue
			}
			if ip, ok := netip.AddrFromSlice(raw); ok && ip.Unmap() == target {
				return ifi.Name, ifi.Index
			}
		}
	}
	return "", 0
}

func (o windowsTunOps) queryDefaultRouteV6() (windowsDefaultRouteV6, bool, error) {
	out, err := o.runOutput("netsh", "interface", "ipv6", "show", "route")
	if err != nil {
		return windowsDefaultRouteV6{}, false, err
	}
	r, ok := parseWindowsDefaultRouteV6(out)
	return r, ok, nil
}

type windowsBypassV4 struct {
	cidr    string
	network string
	mask    string
	gateway string
}

func (r windowsBypassV4) addArgs() []string {
	return []string{"add", r.network, "mask", r.mask, r.gateway, "metric", "1"}
}

func (r windowsBypassV4) delArgs() []string {
	return []string{"delete", r.network, "mask", r.mask, r.gateway}
}

type windowsBypassV6 struct {
	cidr    string
	ifIdx   string
	gateway string
}

func (r windowsBypassV6) addArgs() []string {
	args := []string{"interface", "ipv6", "add", "route", r.cidr, "interface=" + r.ifIdx}
	if r.gateway != "" {
		args = append(args, "nexthop="+r.gateway)
	}
	args = append(args, "metric=1", "store=active")
	return args
}

func (r windowsBypassV6) delArgs() []string {
	args := []string{"interface", "ipv6", "delete", "route", r.cidr, "interface=" + r.ifIdx}
	if r.gateway != "" {
		args = append(args, "nexthop="+r.gateway)
	}
	args = append(args, "store=active")
	return args
}

type windowsTunController struct {
	iface        string
	routeDefault bool
	ops          windowsTunOps
	bypassCIDRs  []netip.Prefix

	mu            sync.Mutex
	closed        bool
	egress        PhysicalEgressInfo
	rollbacks     []func() error
	ownedBypassV4 map[string]windowsBypassV4 // canonical CIDR -> route
	ownedBypassV6 map[string]windowsBypassV6 // canonical CIDR -> route
	bypassJournal string
	bypassLock    *fileLock
}

// PhysicalEgress returns the detected physical (non-TUN) IPv4/IPv6 adapter
// names and interface indices captured during TUN setup or bypass refresh.
func (c *windowsTunController) PhysicalEgress() PhysicalEgressInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.egress
}

func (c *windowsTunController) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	rollbacks := slices.Clone(c.rollbacks)
	c.rollbacks = nil

	v4Keys := make([]string, 0, len(c.ownedBypassV4))
	for k := range c.ownedBypassV4 {
		v4Keys = append(v4Keys, k)
	}
	slices.Sort(v4Keys)
	v4List := make([]windowsBypassV4, 0, len(v4Keys))
	for _, k := range v4Keys {
		v4List = append(v4List, c.ownedBypassV4[k])
	}
	c.ownedBypassV4 = nil

	v6Keys := make([]string, 0, len(c.ownedBypassV6))
	for k := range c.ownedBypassV6 {
		v6Keys = append(v6Keys, k)
	}
	slices.Sort(v6Keys)
	v6List := make([]windowsBypassV6, 0, len(v6Keys))
	for _, k := range v6Keys {
		v6List = append(v6List, c.ownedBypassV6[k])
	}
	c.ownedBypassV6 = nil
	bypassJournal := c.bypassJournal
	bypassLock := c.bypassLock
	c.bypassJournal = ""
	c.bypassLock = nil
	c.mu.Unlock()

	var errs []error
	for i := len(rollbacks) - 1; i >= 0; i-- {
		if err := rollbacks[i](); err != nil {
			errs = append(errs, err)
		}
	}
	var remV6 []windowsBypassV6
	for i := len(v6List) - 1; i >= 0; i-- {
		if err := c.ops.run("netsh", v6List[i].delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, err)
			remV6 = append(remV6, v6List[i])
		}
	}
	var remV4 []windowsBypassV4
	for i := len(v4List) - 1; i >= 0; i-- {
		if err := c.ops.run("route", v4List[i].delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, err)
			remV4 = append(remV4, v4List[i])
		}
	}
	if bypassJournal != "" && bypassLock != nil {
		if len(remV4) == 0 && len(remV6) == 0 {
			_ = os.Remove(bypassJournal)
		} else if werr := writeWindowsBypassJournal(bypassJournal, remV4, remV6); werr != nil {
			errs = append(errs, fmt.Errorf("platform: persist remaining Windows bypass routes to %s: %w", bypassJournal, werr))
		}
		_ = bypassLock.Close()
	}
	return errors.Join(errs...)
}

// UpdateBypassIPs refreshes Windows bypass routes on network change or server
// IP re-resolution.
func (c *windowsTunController) UpdateBypassIPs(ips []netip.Addr) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return os.ErrClosed
	}
	if !c.routeDefault {
		return nil
	}
	defV4, err := c.ops.queryDefaultRouteV4()
	if err != nil || strings.TrimSpace(defV4.Gateway) == "" {
		if err == nil {
			err = errors.New("empty default IPv4 gateway")
		}
		return fmt.Errorf("platform: determine Windows IPv4 default gateway for bypass update: %w", err)
	}
	gw := defV4.Gateway
	v4Dev, v4Idx := c.ops.resolveIPv4Egress(defV4)
	c.egress.IPv4Dev = v4Dev
	c.egress.IPv4IfIndex = v4Idx

	v6Route, hasV6, _ := c.ops.queryDefaultRouteV6()
	if hasV6 {
		if idx, convErr := strconv.Atoi(v6Route.InterfaceIdx); convErr == nil && idx > 0 {
			c.egress.IPv6IfIndex = idx
			c.egress.IPv6Dev = c.ops.resolveIfaceName(idx)
		}
	} else {
		c.egress.IPv6IfIndex = 0
		c.egress.IPv6Dev = ""
	}

	wantV4 := make(map[string]windowsBypassV4)
	wantV6 := make(map[string]windowsBypassV6)
	for _, raw := range ips {
		ip := raw.Unmap()
		if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() {
			continue
		}
		if ip.Is4() {
			cidr := ip.String() + "/32"
			wantV4[cidr] = windowsBypassV4{
				cidr:    cidr,
				network: ip.String(),
				mask:    "255.255.255.255",
				gateway: gw,
			}
		} else if ip.Is6() && hasV6 && v6Route.InterfaceIdx != "" {
			cidr := ip.String() + "/128"
			wantV6[cidr] = windowsBypassV6{
				cidr:    cidr,
				ifIdx:   v6Route.InterfaceIdx,
				gateway: v6Route.Gateway,
			}
		}
	}
	for _, p := range c.bypassCIDRs {
		if p.Addr().Is4() {
			cidr := p.String()
			wantV4[cidr] = windowsBypassV4{
				cidr:    cidr,
				network: p.Addr().String(),
				mask:    ipv4PrefixMaskString(p.Bits()),
				gateway: gw,
			}
		} else if p.Addr().Is6() && hasV6 && v6Route.InterfaceIdx != "" {
			cidr := p.String()
			wantV6[cidr] = windowsBypassV6{
				cidr:    cidr,
				ifIdx:   v6Route.InterfaceIdx,
				gateway: v6Route.Gateway,
			}
		}
	}

	var errs []error
	// Add/update IPv4 bypasses in deterministic order.
	v4WantKeys := make([]string, 0, len(wantV4))
	for k := range wantV4 {
		v4WantKeys = append(v4WantKeys, k)
	}
	slices.Sort(v4WantKeys)
	for _, cidr := range v4WantKeys {
		want := wantV4[cidr]
		if cur, ok := c.ownedBypassV4[cidr]; ok {
			if cur == want {
				continue
			}
			if err := c.ops.run("route", cur.delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
				errs = append(errs, fmt.Errorf("delete old IPv4 bypass %s: %w", cidr, err))
				continue
			}
			delete(c.ownedBypassV4, cidr)
		}
		if err := c.ops.run("route", want.addArgs()...); err != nil {
			if isWindowsRouteExistsErr(err) {
				continue
			}
			errs = append(errs, fmt.Errorf("install IPv4 bypass %s: %w", cidr, err))
			continue
		}
		c.ownedBypassV4[cidr] = want
	}
	v4OwnedKeys := make([]string, 0, len(c.ownedBypassV4))
	for k := range c.ownedBypassV4 {
		v4OwnedKeys = append(v4OwnedKeys, k)
	}
	slices.Sort(v4OwnedKeys)
	for _, cidr := range v4OwnedKeys {
		if _, keep := wantV4[cidr]; keep {
			continue
		}
		cur := c.ownedBypassV4[cidr]
		if err := c.ops.run("route", cur.delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, fmt.Errorf("delete stale IPv4 bypass %s: %w", cidr, err))
			continue
		}
		delete(c.ownedBypassV4, cidr)
	}

	// Add/update IPv6 bypasses in deterministic order.
	v6WantKeys := make([]string, 0, len(wantV6))
	for k := range wantV6 {
		v6WantKeys = append(v6WantKeys, k)
	}
	slices.Sort(v6WantKeys)
	for _, cidr := range v6WantKeys {
		want := wantV6[cidr]
		if cur, ok := c.ownedBypassV6[cidr]; ok {
			if cur == want {
				continue
			}
			if err := c.ops.run("netsh", cur.delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
				errs = append(errs, fmt.Errorf("delete old IPv6 bypass %s: %w", cidr, err))
				continue
			}
			delete(c.ownedBypassV6, cidr)
		}
		if err := c.ops.run("netsh", want.addArgs()...); err != nil {
			if isWindowsRouteExistsErr(err) {
				continue
			}
			errs = append(errs, fmt.Errorf("install IPv6 bypass %s: %w", cidr, err))
			continue
		}
		c.ownedBypassV6[cidr] = want
	}
	v6OwnedKeys := make([]string, 0, len(c.ownedBypassV6))
	for k := range c.ownedBypassV6 {
		v6OwnedKeys = append(v6OwnedKeys, k)
	}
	slices.Sort(v6OwnedKeys)
	for _, cidr := range v6OwnedKeys {
		if _, keep := wantV6[cidr]; keep {
			continue
		}
		cur := c.ownedBypassV6[cidr]
		if err := c.ops.run("netsh", cur.delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, fmt.Errorf("delete stale IPv6 bypass %s: %w", cidr, err))
			continue
		}
		delete(c.ownedBypassV6, cidr)
	}

	if jerr := c.syncBypassJournalLocked(); jerr != nil {
		errs = append(errs, fmt.Errorf("persist Windows bypass journal: %w", jerr))
	}
	return errors.Join(errs...)
}

// DropBypassRoutes withdraws only bypass routes installed by this session while
// keeping Wintun alive as a last-resort traffic sink if Kill Switch routes fail.
func (c *windowsTunController) DropBypassRoutes() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var errs []error
	for cidr, r := range c.ownedBypassV4 {
		if err := c.ops.run("route", r.delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, err)
			continue
		}
		delete(c.ownedBypassV4, cidr)
	}
	for cidr, r := range c.ownedBypassV6 {
		if err := c.ops.run("netsh", r.delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, err)
			continue
		}
		delete(c.ownedBypassV6, cidr)
	}
	if jerr := c.syncBypassJournalLocked(); jerr != nil {
		errs = append(errs, jerr)
	}
	return errors.Join(errs...)
}

func setupWindowsTunNet(cfg TunConfig, ops windowsTunOps) (*windowsTunController, error) {
	normCIDRs := make([]netip.Prefix, 0, len(cfg.BypassCIDRs))
	seenNormCIDR := make(map[netip.Prefix]bool, len(cfg.BypassCIDRs))
	for _, raw := range cfg.BypassCIDRs {
		if norm, ok := normalizeBypassPrefix(raw); ok && !seenNormCIDR[norm] {
			seenNormCIDR[norm] = true
			normCIDRs = append(normCIDRs, norm)
		}
	}

	ctrl := &windowsTunController{
		iface:         cfg.Name,
		routeDefault:  cfg.RouteDefault,
		ops:           ops,
		bypassCIDRs:   normCIDRs,
		ownedBypassV4: make(map[string]windowsBypassV4),
		ownedBypassV6: make(map[string]windowsBypassV6),
		bypassJournal: ops.bypassJournalPath,
	}
	addRollback := func(fn func() error) { ctrl.rollbacks = append(ctrl.rollbacks, fn) }
	fail := func(err error) (*windowsTunController, error) {
		_ = ctrl.Close()
		return nil, err
	}

	// Acquire cross-process LockFileEx guard for the Windows TUN bypass-route
	// journal when configured and clean up any orphaned routes from a prior crash.
	if ctrl.bypassJournal != "" {
		l, lerr := acquireFileLock(ctrl.bypassJournal + ".lock")
		if lerr != nil {
			if errors.Is(lerr, ErrProxyLocked) {
				return nil, fmt.Errorf("%w: another TUN session holds %s", ErrTunConflict, ctrl.bypassJournal)
			}
			return nil, fmt.Errorf("platform: lock Windows bypass journal %s: %w", ctrl.bypassJournal, lerr)
		}
		ctrl.bypassLock = l
		if rerr := recoverWindowsTunBypassRoutesLocked(ctrl.bypassJournal, ops); rerr != nil {
			_ = l.Close()
			ctrl.bypassLock = nil
			ctrl.bypassJournal = ""
			return nil, fmt.Errorf("platform: recover previous Windows TUN bypass routes from %s: %w", ops.bypassJournalPath, rerr)
		}
	}

	// Configure IPv4 address, MTU, and DNS with rollback.
	p4 := netip.MustParsePrefix(strings.TrimSpace(cfg.IPv4CIDR))
	mask := ipv4PrefixMaskString(p4.Bits())
	if err := ops.run("netsh", "interface", "ipv4", "set", "address", "name="+cfg.Name, "source=static", "address="+p4.Addr().String(), "mask="+mask); err != nil {
		return fail(fmt.Errorf("platform: set Wintun IPv4 address: %w", err))
	}
	if err := ops.run("netsh", "interface", "ipv4", "set", "subinterface", cfg.Name, "mtu="+strconv.Itoa(cfg.MTU), "store=active"); err != nil {
		return fail(fmt.Errorf("platform: set Wintun MTU: %w", err))
	}
	if len(cfg.DNSServers) > 0 {
		if err := ops.run("netsh", "interface", "ipv4", "set", "dnsservers", "name="+cfg.Name, "source=static", "address="+cfg.DNSServers[0], "register=none", "validate=no"); err != nil {
			return fail(fmt.Errorf("platform: set Wintun DNS: %w", err))
		}
		for i := 1; i < len(cfg.DNSServers); i++ {
			if err := ops.run("netsh", "interface", "ipv4", "add", "dnsservers", "name="+cfg.Name, "address="+cfg.DNSServers[i], "index="+strconv.Itoa(i+1), "validate=no"); err != nil {
				return fail(fmt.Errorf("platform: add secondary Wintun DNS %s: %w", cfg.DNSServers[i], err))
			}
		}
		addRollback(func() error {
			return ops.run("netsh", "interface", "ipv4", "set", "dnsservers", "name="+cfg.Name, "source=dhcp")
		})
	}

	if cfg.RouteDefault {
		// Guard: NEVER install /1 default routes if the physical default gateway
		// cannot be determined; otherwise bypass routes cannot be installed and
		// transport traffic would loop into TUN.
		defV4, err := ops.queryDefaultRouteV4()
		if err != nil || strings.TrimSpace(defV4.Gateway) == "" {
			if err == nil {
				err = errors.New("no default IPv4 gateway found")
			}
			return fail(fmt.Errorf("platform: determine original Windows default gateway before TUN routing: %w", err))
		}
		gw := defV4.Gateway
		ctrl.egress.IPv4Dev, ctrl.egress.IPv4IfIndex = ops.resolveIPv4Egress(defV4)

		seenV4 := make(map[string]bool, len(cfg.BypassIPs)+len(normCIDRs))
		installBypassV4 := func(r windowsBypassV4) error {
			if seenV4[r.cidr] {
				return nil
			}
			seenV4[r.cidr] = true
			if err := ops.run("route", r.addArgs()...); err != nil {
				if isWindowsRouteExistsErr(err) {
					return nil
				}
				return fmt.Errorf("platform: install Windows bypass route for %s: %w", r.cidr, err)
			}
			ctrl.ownedBypassV4[r.cidr] = r
			return nil
		}
		for _, ip := range cfg.BypassIPs {
			ip = ip.Unmap()
			if !ip.Is4() || ip.IsLoopback() || ip.IsUnspecified() {
				continue
			}
			r := windowsBypassV4{
				cidr:    ip.String() + "/32",
				network: ip.String(),
				mask:    "255.255.255.255",
				gateway: gw,
			}
			if err := installBypassV4(r); err != nil {
				return fail(err)
			}
		}
		for _, p := range normCIDRs {
			if !p.Addr().Is4() {
				continue
			}
			r := windowsBypassV4{
				cidr:    p.String(),
				network: p.Addr().String(),
				mask:    ipv4PrefixMaskString(p.Bits()),
				gateway: gw,
			}
			if err := installBypassV4(r); err != nil {
				return fail(err)
			}
		}
		ctrl.mu.Lock()
		jerr := ctrl.syncBypassJournalLocked()
		ctrl.mu.Unlock()
		if jerr != nil {
			return fail(fmt.Errorf("platform: persist Windows IPv4 bypass journal: %w", jerr))
		}

		for _, split := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
			if err := ops.run("netsh", "interface", "ipv4", "add", "route", split, cfg.Name, "metric=1", "store=active"); err != nil {
				return fail(fmt.Errorf("platform: install Windows TUN route %s: %w", split, err))
			}
			rCopy := split
			addRollback(func() error {
				return ops.run("netsh", "interface", "ipv4", "delete", "route", rCopy, cfg.Name, "store=active")
			})
		}

		// IPv6 bypass prevention: on dual-stack Windows hosts, capture all IPv6
		// traffic into Wintun via ::/1 and 8000::/1 so netstack enforces
		// IPv6Policy (block or tunnel) and IPv6 never silently bypasses TUN.
		v6Route, hasV6Default, v6QueryErr := ops.queryDefaultRouteV6()
		if hasV6Default {
			if idx, convErr := strconv.Atoi(v6Route.InterfaceIdx); convErr == nil && idx > 0 {
				ctrl.egress.IPv6IfIndex = idx
				ctrl.egress.IPv6Dev = ops.resolveIfaceName(idx)
			}
		}
		v6Required := hasV6Default || strings.TrimSpace(cfg.IPv6CIDR) != ""
		if v6QueryErr != nil {
			if v6Required {
				return fail(fmt.Errorf("platform: inspect Windows IPv6 routing state before TUN routing: %w", v6QueryErr))
			}
		} else {
			v6CIDR := strings.TrimSpace(cfg.IPv6CIDR)
			if v6CIDR == "" {
				v6CIDR = DefaultTunIPv6CIDR
			}
			v6Prefix := netip.MustParsePrefix(v6CIDR)
			v6Addr := v6Prefix.Addr().String()

			v6RollbackStart := len(ctrl.rollbacks)
			v6SetupErr := func() error {
				if err := ops.run("netsh", "interface", "ipv6", "add", "address", cfg.Name, v6CIDR, "store=active"); err != nil {
					return fmt.Errorf("platform: set Wintun IPv6 address %s: %w", v6CIDR, err)
				}
				addRollback(func() error {
					return ops.run("netsh", "interface", "ipv6", "delete", "address", cfg.Name, v6Addr, "store=active")
				})
				if err := ops.run("netsh", "interface", "ipv6", "set", "subinterface", cfg.Name, "mtu="+strconv.Itoa(cfg.MTU), "store=active"); err != nil {
					return fmt.Errorf("platform: set Wintun IPv6 MTU: %w", err)
				}
				if hasV6Default && v6Route.InterfaceIdx != "" {
					seenV6 := make(map[string]bool, len(cfg.BypassIPs)+len(normCIDRs))
					installBypassV6 := func(cidr string) error {
						if seenV6[cidr] {
							return nil
						}
						seenV6[cidr] = true
						r := windowsBypassV6{
							cidr:    cidr,
							ifIdx:   v6Route.InterfaceIdx,
							gateway: v6Route.Gateway,
						}
						if err := ops.run("netsh", r.addArgs()...); err != nil {
							if isWindowsRouteExistsErr(err) {
								return nil
							}
							return fmt.Errorf("platform: install Windows IPv6 bypass route %s: %w", r.cidr, err)
						}
						ctrl.ownedBypassV6[r.cidr] = r
						return nil
					}
					for _, ip := range cfg.BypassIPs {
						ip = ip.Unmap()
						if !ip.Is6() || ip.IsLoopback() || ip.IsUnspecified() {
							continue
						}
						if err := installBypassV6(ip.String() + "/128"); err != nil {
							return err
						}
					}
					for _, p := range normCIDRs {
						if !p.Addr().Is6() {
							continue
						}
						if err := installBypassV6(p.String()); err != nil {
							return err
						}
					}
					ctrl.mu.Lock()
					jerr := ctrl.syncBypassJournalLocked()
					ctrl.mu.Unlock()
					if jerr != nil {
						return fmt.Errorf("platform: persist Windows IPv6 bypass journal: %w", jerr)
					}
				}
				for _, split := range []string{"::/1", "8000::/1"} {
					if err := ops.run("netsh", "interface", "ipv6", "add", "route", split, cfg.Name, "metric=1", "store=active"); err != nil {
						return fmt.Errorf("platform: install Windows IPv6 TUN route %s: %w", split, err)
					}
					rCopy := split
					addRollback(func() error {
						return ops.run("netsh", "interface", "ipv6", "delete", "route", rCopy, cfg.Name, "store=active")
					})
				}
				return nil
			}()

			if v6SetupErr != nil {
				if v6Required {
					return fail(v6SetupErr)
				}
				// Host has no active IPv6 default route and IPv6 was not explicitly
				// requested; roll back any partial optional IPv6 changes cleanly.
				for i := len(ctrl.rollbacks) - 1; i >= v6RollbackStart; i-- {
					_ = ctrl.rollbacks[i]()
				}
				ctrl.rollbacks = ctrl.rollbacks[:v6RollbackStart]
			}
		}
	}

	return ctrl, nil
}

type wintunDevice struct {
	api        *wintunAPI
	adapter    uintptr
	session    uintptr
	readEvent  windows.Handle
	closeEvent windows.Handle
	name       string
	mtu        int
	ctrl       *windowsTunController

	closed    atomic.Bool
	ioMu      sync.Mutex
	ioWG      sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

func (d *wintunDevice) beginIO() bool {
	d.ioMu.Lock()
	if d.closed.Load() {
		d.ioMu.Unlock()
		return false
	}
	d.ioWG.Add(1)
	d.ioMu.Unlock()
	return true
}

func (d *wintunDevice) endIO() {
	d.ioWG.Done()
}

func openPlatformTun(cfg TunConfig) (TunDevice, error) {
	if err := CheckWindowsTunPrivileges(); err != nil {
		return nil, err
	}
	dllPath, err := ValidateWintunDLL(cfg.WintunDLLDir, cfg.WintunSHA256)
	if err != nil {
		return nil, err
	}
	api, err := loadWintun(dllPath)
	if err != nil {
		return nil, err
	}

	namePtr, err := windows.UTF16PtrFromString(cfg.Name)
	if err != nil {
		return nil, err
	}
	typePtr, err := windows.UTF16PtrFromString("protoM")
	if err != nil {
		return nil, err
	}
	adapter, _, callErr := api.createAdapter.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(typePtr)),
		0,
	)
	if adapter == 0 {
		return nil, fmt.Errorf("platform: WintunCreateAdapter %q: %w", cfg.Name, callErr)
	}

	session, _, callErr := api.startSession.Call(adapter, wintunRingCapacity)
	if session == 0 {
		_, _, _ = api.closeAdapter.Call(adapter)
		return nil, fmt.Errorf("platform: WintunStartSession %q: %w", cfg.Name, callErr)
	}

	readEvRaw, _, _ := api.getReadWaitEvent.Call(session)
	closeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_, _, _ = api.endSession.Call(session)
		_, _, _ = api.closeAdapter.Call(adapter)
		return nil, err
	}

	ctrl, err := setupWindowsTunNet(cfg, defaultWindowsTunOps())
	if err != nil {
		_ = windows.CloseHandle(closeEv)
		_, _, _ = api.endSession.Call(session)
		_, _, _ = api.closeAdapter.Call(adapter)
		return nil, err
	}

	return &wintunDevice{
		api:        api,
		adapter:    adapter,
		session:    session,
		readEvent:  windows.Handle(readEvRaw),
		closeEvent: closeEv,
		name:       cfg.Name,
		mtu:        cfg.MTU,
		ctrl:       ctrl,
	}, nil
}

var _ PhysicalEgressProvider = (*wintunDevice)(nil)

func (d *wintunDevice) UpdateBypassIPs(ips []netip.Addr) error {
	if d.ctrl == nil {
		return nil
	}
	return d.ctrl.UpdateBypassIPs(ips)
}

func (d *wintunDevice) DropBypassRoutes() error {
	if d.ctrl == nil {
		return nil
	}
	return d.ctrl.DropBypassRoutes()
}

func (d *wintunDevice) PhysicalEgress() PhysicalEgressInfo {
	if d.ctrl == nil {
		return PhysicalEgressInfo{}
	}
	return d.ctrl.PhysicalEgress()
}

func (d *wintunDevice) ReadPacket(buf []byte) (int, error) {
	if !d.beginIO() {
		return 0, os.ErrClosed
	}
	defer d.endIO()

	for {
		if d.closed.Load() {
			return 0, os.ErrClosed
		}
		var pktSize uint32
		pktPtr, _, callErr := d.api.receivePacket.Call(d.session, uintptr(unsafe.Pointer(&pktSize)))
		if pktPtr != 0 {
			srcPtr := *(**byte)(unsafe.Pointer(&pktPtr))
			src := unsafe.Slice(srcPtr, int(pktSize))
			n := copy(buf, src)
			_, _, _ = d.api.releaseRecvPacket.Call(d.session, pktPtr)
			return n, nil
		}
		if !errors.Is(callErr, windows.ERROR_NO_MORE_ITEMS) {
			if d.closed.Load() {
				return 0, os.ErrClosed
			}
			return 0, callErr
		}
		handles := []windows.Handle{d.readEvent, d.closeEvent}
		res, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if err != nil {
			return 0, err
		}
		if res == windows.WAIT_OBJECT_0+1 {
			return 0, os.ErrClosed
		}
	}
}

func (d *wintunDevice) WritePacket(pkt []byte) (int, error) {
	if !d.beginIO() {
		return 0, os.ErrClosed
	}
	defer d.endIO()

	if len(pkt) == 0 {
		return 0, nil
	}
	dstPtr, _, callErr := d.api.allocateSendPacket.Call(d.session, uintptr(uint32(len(pkt))))
	if dstPtr == 0 {
		return 0, callErr
	}
	dstBytes := *(**byte)(unsafe.Pointer(&dstPtr))
	dst := unsafe.Slice(dstBytes, len(pkt))
	copy(dst, pkt)
	_, _, _ = d.api.sendPacket.Call(d.session, dstPtr)
	return len(pkt), nil
}

func (d *wintunDevice) MTU() int     { return d.mtu }
func (d *wintunDevice) Name() string { return d.name }

func (d *wintunDevice) Close() error {
	d.closeOnce.Do(func() {
		// Prevent any new ReadPacket/WritePacket from starting and wake blocked
		// readers, then wait for all in-flight Wintun C-heap/handle calls to
		// finish before tearing down the session, adapter, and closeEvent.
		d.ioMu.Lock()
		d.closed.Store(true)
		_ = windows.SetEvent(d.closeEvent)
		d.ioMu.Unlock()
		d.ioWG.Wait()

		var errs []error
		if d.ctrl != nil {
			if err := d.ctrl.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		_, _, _ = d.api.endSession.Call(d.session)
		_, _, _ = d.api.closeAdapter.Call(d.adapter)
		_ = windows.CloseHandle(d.closeEvent)
		d.closeErr = errors.Join(errs...)
	})
	return d.closeErr
}

func ipv4PrefixMaskString(bits int) string {
	var mask uint32
	if bits > 0 {
		mask = ^uint32(0) << (32 - bits)
	}
	return fmt.Sprintf("%d.%d.%d.%d", byte(mask>>24), byte(mask>>16), byte(mask>>8), byte(mask))
}

func parseRouteMetric(field string) int {
	if m, err := strconv.Atoi(field); err == nil && m >= 0 {
		return m
	}
	return math.MaxInt
}

func parseWindowsDefaultRouteV4(output string) (windowsDefaultRouteV4, error) {
	var best windowsDefaultRouteV4
	bestMetric := math.MaxInt
	found := false
	for _, line := range strings.Split(output, "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		// Stop before the Persistent Routes section so inactive persistent
		// entries cannot shadow the active routing table.
		if strings.HasPrefix(lower, "persistent routes") || strings.HasPrefix(lower, "постоянные маршруты") {
			break
		}
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == "0.0.0.0" && fields[1] == "0.0.0.0" {
			if addr, aerr := netip.ParseAddr(fields[2]); aerr == nil && addr.Is4() {
				localIP := ""
				if lip, lerr := netip.ParseAddr(fields[3]); lerr == nil && lip.Is4() {
					localIP = lip.String()
				}
				metric := math.MaxInt
				if len(fields) >= 5 {
					metric = parseRouteMetric(fields[4])
				}
				if !found || metric < bestMetric {
					best = windowsDefaultRouteV4{
						Gateway: addr.String(),
						LocalIP: localIP,
					}
					bestMetric = metric
					found = true
				}
			}
		}
	}
	if found {
		return best, nil
	}
	return windowsDefaultRouteV4{}, errors.New("no default IPv4 gateway found")
}

func parseWindowsDefaultGatewayV4(output string) (string, error) {
	r, err := parseWindowsDefaultRouteV4(output)
	if err != nil {
		return "", err
	}
	return r.Gateway, nil
}

func parseWindowsDefaultIfIdxV4(output string) (int, bool) {
	bestIdx := 0
	bestMetric := math.MaxInt
	found := false
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		for i, f := range fields {
			if f != "0.0.0.0/0" {
				continue
			}
			if i+1 >= len(fields) {
				continue
			}
			idx, err := strconv.Atoi(fields[i+1])
			if err != nil || idx <= 0 {
				continue
			}
			metric := math.MaxInt
			if i > 0 {
				metric = parseRouteMetric(fields[i-1])
			}
			if !found || metric < bestMetric {
				bestIdx = idx
				bestMetric = metric
				found = true
			}
		}
	}
	return bestIdx, found
}

func parseWindowsDefaultRouteV6(output string) (windowsDefaultRouteV6, bool) {
	var best windowsDefaultRouteV6
	bestMetric := math.MaxInt
	found := false
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		for i, f := range fields {
			if f != "::/0" {
				continue
			}
			// netsh interface ipv6 show route columns:
			// Publish Type Met Prefix Idx Gateway/Interface
			if i+1 >= len(fields) {
				continue
			}
			idx := fields[i+1]
			if _, err := strconv.Atoi(idx); err != nil {
				continue
			}
			metric := math.MaxInt
			if i > 0 {
				metric = parseRouteMetric(fields[i-1])
			}
			gw := ""
			if i+2 < len(fields) {
				if addr, err := netip.ParseAddr(fields[i+2]); err == nil && addr.Is6() && !addr.IsUnspecified() {
					gw = addr.String()
				}
			}
			if !found || metric < bestMetric {
				best = windowsDefaultRouteV6{
					InterfaceIdx: idx,
					Gateway:      gw,
				}
				bestMetric = metric
				found = true
			}
		}
	}
	return best, found
}

func runWinNetCmd(name string, args ...string) error {
	_, err := runWinNetCmdOutput(name, args...)
	return err
}

func runWinNetCmdOutput(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), wintunCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
		}
		return "", fmt.Errorf("%s %s: %s (%w)", name, strings.Join(args, " "), msg, err)
	}
	return string(out), nil
}

type windowsBypassJournalV4 struct {
	CIDR    string `json:"cidr"`
	Network string `json:"network"`
	Mask    string `json:"mask"`
	Gateway string `json:"gateway"`
}

type windowsBypassJournalV6 struct {
	CIDR    string `json:"cidr"`
	IfIdx   string `json:"if_idx"`
	Gateway string `json:"gateway,omitempty"`
}

type windowsBypassJournal struct {
	Version int                      `json:"version"`
	V4      []windowsBypassJournalV4 `json:"v4,omitempty"`
	V6      []windowsBypassJournalV6 `json:"v6,omitempty"`
}

func writeWindowsBypassJournal(journalPath string, v4 []windowsBypassV4, v6 []windowsBypassV6) error {
	if len(v4) == 0 && len(v6) == 0 {
		err := os.Remove(journalPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	sortedV4 := slices.Clone(v4)
	slices.SortFunc(sortedV4, func(a, b windowsBypassV4) int {
		return strings.Compare(a.cidr, b.cidr)
	})
	sortedV6 := slices.Clone(v6)
	slices.SortFunc(sortedV6, func(a, b windowsBypassV6) int {
		return strings.Compare(a.cidr, b.cidr)
	})
	j := windowsBypassJournal{
		Version: 1,
		V4:      make([]windowsBypassJournalV4, 0, len(sortedV4)),
		V6:      make([]windowsBypassJournalV6, 0, len(sortedV6)),
	}
	for _, r := range sortedV4 {
		j.V4 = append(j.V4, windowsBypassJournalV4{
			CIDR:    r.cidr,
			Network: r.network,
			Mask:    r.mask,
			Gateway: r.gateway,
		})
	}
	for _, r := range sortedV6 {
		j.V6 = append(j.V6, windowsBypassJournalV6{
			CIDR:    r.cidr,
			IfIdx:   r.ifIdx,
			Gateway: r.gateway,
		})
	}
	raw, err := json.MarshalIndent(&j, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return atomicWriteWindowsFile(journalPath, raw, 0o600)
}

func (c *windowsTunController) syncBypassJournalLocked() error {
	if c.bypassJournal == "" || c.bypassLock == nil {
		return nil
	}
	v4 := make([]windowsBypassV4, 0, len(c.ownedBypassV4))
	for _, r := range c.ownedBypassV4 {
		v4 = append(v4, r)
	}
	v6 := make([]windowsBypassV6, 0, len(c.ownedBypassV6))
	for _, r := range c.ownedBypassV6 {
		v6 = append(v6, r)
	}
	return writeWindowsBypassJournal(c.bypassJournal, v4, v6)
}

func atomicWriteWindowsFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".protom-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	_ = tmp.Chmod(perm)
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func validateWindowsBypassJournal(j *windowsBypassJournal) error {
	if j.Version != 1 {
		return fmt.Errorf("platform: unsupported Windows bypass journal version %d", j.Version)
	}
	for i, r := range j.V4 {
		pfx, err := netip.ParsePrefix(r.CIDR)
		if err != nil || !pfx.Addr().Is4() || pfx.Bits() == 0 {
			return fmt.Errorf("platform: invalid Windows bypass journal v4[%d] cidr %q", i, r.CIDR)
		}
		if netAddr, err := netip.ParseAddr(r.Network); err != nil || !netAddr.Is4() || netAddr.Zone() != "" {
			return fmt.Errorf("platform: invalid Windows bypass journal v4[%d] network %q", i, r.Network)
		}
		if maskAddr, err := netip.ParseAddr(r.Mask); err != nil || !maskAddr.Is4() || maskAddr.Zone() != "" {
			return fmt.Errorf("platform: invalid Windows bypass journal v4[%d] mask %q", i, r.Mask)
		}
		if gwAddr, err := netip.ParseAddr(r.Gateway); err != nil || !gwAddr.Is4() || gwAddr.Zone() != "" {
			return fmt.Errorf("platform: invalid Windows bypass journal v4[%d] gateway %q", i, r.Gateway)
		}
	}
	for i, r := range j.V6 {
		pfx, err := netip.ParsePrefix(r.CIDR)
		if err != nil || !pfx.Addr().Is6() || pfx.Bits() == 0 {
			return fmt.Errorf("platform: invalid Windows bypass journal v6[%d] cidr %q", i, r.CIDR)
		}
		if r.IfIdx == "" || !reKillSwitchMetric.MatchString(r.IfIdx) {
			return fmt.Errorf("platform: invalid Windows bypass journal v6[%d] if_idx %q", i, r.IfIdx)
		}
		if r.Gateway != "" {
			if gwAddr, err := netip.ParseAddr(r.Gateway); err != nil || !gwAddr.Is6() || gwAddr.Zone() != "" {
				return fmt.Errorf("platform: invalid Windows bypass journal v6[%d] gateway %q", i, r.Gateway)
			}
		}
	}
	return nil
}

// RecoverPlatformTunBypassRoutes removes any orphaned TUN bypass/split-tunnel
// routes recorded in the platform crash-recovery journal when no live TUN holds
// the journal lock.
func RecoverPlatformTunBypassRoutes() error {
	return RecoverWindowsTunBypassRoutes()
}

// RecoverWindowsTunBypassRoutes removes any orphaned Windows TUN bypass and
// split-tunnel exclude routes from the default crash-recovery journal when no
// live TUN session holds the journal lock.
func RecoverWindowsTunBypassRoutes() error {
	return recoverWindowsTunBypassRoutes(DefaultTunBypassJournalPath(), defaultWindowsTunOps())
}

// RecoverWindowsTunBypassRoutesAt recovers orphaned Windows TUN bypass routes
// recorded at journalPath when no live TUN session holds the journal lock.
func RecoverWindowsTunBypassRoutesAt(journalPath string) error {
	return recoverWindowsTunBypassRoutes(journalPath, defaultWindowsTunOps())
}

func recoverWindowsTunBypassRoutes(journalPath string, ops windowsTunOps) error {
	if strings.TrimSpace(journalPath) == "" {
		return nil
	}
	if _, err := os.Stat(journalPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lock, err := acquireFileLock(journalPath + ".lock")
	if errors.Is(err, ErrProxyLocked) {
		return nil // A live TUN session owns these bypass routes.
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	return recoverWindowsTunBypassRoutesLocked(journalPath, ops)
}

func recoverWindowsTunBypassRoutesLocked(journalPath string, ops windowsTunOps) error {
	fi, err := os.Lstat(journalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("platform: refusing non-regular Windows bypass journal %s", journalPath)
	}
	raw, err := os.ReadFile(journalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var j windowsBypassJournal
	if err := json.Unmarshal(raw, &j); err != nil {
		_ = os.Remove(journalPath)
		return err
	}
	if err := validateWindowsBypassJournal(&j); err != nil {
		return err
	}
	var errs []error
	var remV6 []windowsBypassV6
	for i := len(j.V6) - 1; i >= 0; i-- {
		jr := j.V6[i]
		r := windowsBypassV6{
			cidr:    jr.CIDR,
			ifIdx:   jr.IfIdx,
			gateway: jr.Gateway,
		}
		if err := ops.run("netsh", r.delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, err)
			remV6 = append(remV6, r)
		}
	}
	var remV4 []windowsBypassV4
	for i := len(j.V4) - 1; i >= 0; i-- {
		jr := j.V4[i]
		r := windowsBypassV4{
			cidr:    jr.CIDR,
			network: jr.Network,
			mask:    jr.Mask,
			gateway: jr.Gateway,
		}
		if err := ops.run("route", r.delArgs()...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, err)
			remV4 = append(remV4, r)
		}
	}
	if len(remV4) == 0 && len(remV6) == 0 {
		_ = os.Remove(journalPath)
	} else if werr := writeWindowsBypassJournal(journalPath, remV4, remV6); werr != nil {
		errs = append(errs, fmt.Errorf("platform: update Windows bypass journal %s: %w", journalPath, werr))
	}
	return errors.Join(errs...)
}
