//go:build linux && !android

package platform

import (
	"bufio"
	"encoding/binary"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	netlinkSockDiag   = 4
	sockDiagByFamily  = 20
	nlmsgError        = 2
	nlmsgDone         = 3
	nlmFRequest       = 0x01
	inetDiagNoCookie  = 0xffffffff
	inetDiagAllStates = 0xffffffff
	inetDiagReqV2Len  = 56
	inetDiagMsgLen    = 72
	nlmsgHdrLen       = 16

	linuxProcCacheTTL     = 2 * time.Second
	linuxInodeCacheCap    = 4096
	linuxPIDCacheCap      = 1024
	linuxUserCacheCap     = 256
	linuxNetlinkTimeoutUs = 100_000 // 100ms
)

type cachedLinuxProc struct {
	info      ProcessInfo
	startTime uint64 // /proc/<pid>/stat starttime (field 22) to prevent PID reuse confusion (R4)
	expiry    time.Time
}

var (
	linuxProcMu       sync.Mutex
	linuxInodeCache   = make(map[uint64]cachedLinuxProc)
	linuxPIDCache     = make(map[int]cachedLinuxProc)
	linuxUserCache    = make(map[uint32]string)
	linuxNetlinkSeq   atomic.Uint32
	linuxNetlinkMu    sync.Mutex
	linuxNetlinkFD    = -1
	linuxNetlinkDead  atomic.Bool
)

func resolveSocketProcessOS(network string, src, dst netip.AddrPort) (ProcessInfo, bool) {
	inode, uid, hasUID, ok := lookupSocketInodeLinux(network, src, dst)
	if !ok || inode == 0 {
		return ProcessInfo{}, false
	}
	return resolveInodeProcessLinux(inode, uid, hasUID)
}

func lookupSocketInodeLinux(network string, src, dst netip.AddrPort) (inode uint64, uid uint32, hasUID bool, ok bool) {
	var proto uint8
	switch network {
	case "tcp":
		proto = syscall.IPPROTO_TCP
	case "udp":
		proto = syscall.IPPROTO_UDP
	default:
		return 0, 0, false, false
	}

	if !linuxNetlinkDead.Load() {
		if ino, u, found, fallback := lookupSocketInodeNetlink(proto, src, dst); found {
			return ino, u, true, true
		} else if !fallback {
			// Netlink worked and returned ENOENT for all exact candidates; for UDP
			// also fall back to /proc/net in case the socket is bound differently.
			if proto == syscall.IPPROTO_TCP {
				return 0, 0, false, false
			}
		}
	}

	return lookupSocketInodeProcNet(network, src, dst)
}

func lookupSocketInodeNetlink(proto uint8, src, dst netip.AddrPort) (inode uint64, uid uint32, found bool, needFallback bool) {
	srcAddr := src.Addr().Unmap()
	dstAddr := netip.Addr{}
	dstPort := uint16(0)
	if dst.IsValid() {
		dstAddr = dst.Addr().Unmap()
		dstPort = dst.Port()
	}

	type diagQuery struct {
		family uint8
		sAddr  [16]byte
		sPort  uint16
		dAddr  [16]byte
		dPort  uint16
	}

	var queries []diagQuery
	addV4 := func(sa, da [4]byte, sp, dp uint16) {
		var s16, d16 [16]byte
		copy(s16[:4], sa[:])
		copy(d16[:4], da[:])
		queries = append(queries, diagQuery{family: syscall.AF_INET, sAddr: s16, sPort: sp, dAddr: d16, dPort: dp})
	}
	addV6 := func(sa, da [16]byte, sp, dp uint16) {
		queries = append(queries, diagQuery{family: syscall.AF_INET6, sAddr: sa, sPort: sp, dAddr: da, dPort: dp})
	}

	if srcAddr.Is4() {
		sa4 := srcAddr.As4()
		var da4 [4]byte
		if dstAddr.Is4() {
			da4 = dstAddr.As4()
		}
		if proto == syscall.IPPROTO_TCP {
			addV4(sa4, da4, src.Port(), dstPort)
			// Dual-stack AF_INET6 socket carrying IPv4-mapped addresses.
			sMapped := netip.AddrFrom16([16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, sa4[0], sa4[1], sa4[2], sa4[3]}).As16()
			dMapped := netip.AddrFrom16([16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, da4[0], da4[1], da4[2], da4[3]}).As16()
			addV6(sMapped, dMapped, src.Port(), dstPort)
		} else {
			if dstPort != 0 {
				addV4(sa4, da4, src.Port(), dstPort)
			}
			addV4(sa4, [4]byte{}, src.Port(), 0)
			addV4([4]byte{}, [4]byte{}, src.Port(), 0)
			sMapped := [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, sa4[0], sa4[1], sa4[2], sa4[3]}
			dMapped := [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, da4[0], da4[1], da4[2], da4[3]}
			if dstPort != 0 {
				addV6(sMapped, dMapped, src.Port(), dstPort)
			}
			addV6(sMapped, [16]byte{}, src.Port(), 0)
			addV6([16]byte{}, [16]byte{}, src.Port(), 0)
		}
	} else if srcAddr.Is6() {
		sa6 := srcAddr.As16()
		var da6 [16]byte
		if dstAddr.Is6() {
			da6 = dstAddr.As16()
		}
		if proto == syscall.IPPROTO_TCP {
			addV6(sa6, da6, src.Port(), dstPort)
		} else {
			if dstPort != 0 {
				addV6(sa6, da6, src.Port(), dstPort)
			}
			addV6(sa6, [16]byte{}, src.Port(), 0)
			addV6([16]byte{}, [16]byte{}, src.Port(), 0)
		}
	}

	for _, q := range queries {
		ino, u, status := queryInetDiagExact(q.family, proto, q.sAddr, q.sPort, q.dAddr, q.dPort)
		switch status {
		case diagHit:
			return ino, u, true, false
		case diagUnsupported:
			return 0, 0, false, true
		}
	}
	return 0, 0, false, false
}

type diagStatus int

const (
	diagMiss diagStatus = iota
	diagHit
	diagUnsupported
)

func getNetlinkDiagFDLocked() (int, error) {
	if linuxNetlinkFD >= 0 {
		return linuxNetlinkFD, nil
	}
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, netlinkSockDiag)
	if err != nil {
		return -1, err
	}
	tv := syscall.Timeval{Usec: linuxNetlinkTimeoutUs}
	_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)
	_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_SNDTIMEO, &tv)
	if err := syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		_ = syscall.Close(fd)
		return -1, err
	}
	linuxNetlinkFD = fd
	return fd, nil
}

func resetNetlinkDiagFDLocked() {
	if linuxNetlinkFD >= 0 {
		_ = syscall.Close(linuxNetlinkFD)
		linuxNetlinkFD = -1
	}
}

func queryInetDiagExact(family, proto uint8, srcAddr [16]byte, srcPort uint16, dstAddr [16]byte, dstPort uint16) (uint64, uint32, diagStatus) {
	seq := linuxNetlinkSeq.Add(1)

	var req [nlmsgHdrLen + inetDiagReqV2Len]byte
	// nlmsghdr (native endian)
	binary.NativeEndian.PutUint32(req[0:4], uint32(len(req)))
	binary.NativeEndian.PutUint16(req[4:6], sockDiagByFamily)
	binary.NativeEndian.PutUint16(req[6:8], nlmFRequest)
	binary.NativeEndian.PutUint32(req[8:12], seq)
	binary.NativeEndian.PutUint32(req[12:16], 0)

	// inet_diag_req_v2
	p := req[nlmsgHdrLen:]
	p[0] = family
	p[1] = proto
	p[2] = 0 // idiag_ext
	p[3] = 0 // pad
	binary.NativeEndian.PutUint32(p[4:8], inetDiagAllStates)
	// inet_diag_sockid (starts at p[8])
	binary.BigEndian.PutUint16(p[8:10], srcPort)
	binary.BigEndian.PutUint16(p[10:12], dstPort)
	copy(p[12:28], srcAddr[:])
	copy(p[28:44], dstAddr[:])
	binary.NativeEndian.PutUint32(p[44:48], 0)                // idiag_if
	binary.NativeEndian.PutUint32(p[48:52], inetDiagNoCookie) // idiag_cookie[0]
	binary.NativeEndian.PutUint32(p[52:56], inetDiagNoCookie) // idiag_cookie[1]

	linuxNetlinkMu.Lock()
	defer linuxNetlinkMu.Unlock()

	fd, err := getNetlinkDiagFDLocked()
	if err != nil {
		if err == syscall.EPROTONOSUPPORT || err == syscall.EAFNOSUPPORT || err == syscall.EPERM || err == syscall.EACCES || err == syscall.ENOSYS {
			linuxNetlinkDead.Store(true)
		}
		return 0, 0, diagUnsupported
	}

	if err := syscall.Sendto(fd, req[:], 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		resetNetlinkDiagFDLocked()
		return 0, 0, diagUnsupported
	}

	var buf [4096]byte
	for attempts := 0; attempts < 4; attempts++ {
		n, _, err := syscall.Recvfrom(fd, buf[:], 0)
		if err != nil {
			resetNetlinkDiagFDLocked()
			return 0, 0, diagUnsupported
		}
		if n < nlmsgHdrLen {
			return 0, 0, diagMiss
		}
		offset := 0
		for offset+nlmsgHdrLen <= n {
			msgLen := int(binary.NativeEndian.Uint32(buf[offset : offset+4]))
			msgType := binary.NativeEndian.Uint16(buf[offset+4 : offset+6])
			msgSeq := binary.NativeEndian.Uint32(buf[offset+8 : offset+12])
			if msgLen < nlmsgHdrLen || offset+msgLen > n {
				break
			}
			payload := buf[offset+nlmsgHdrLen : offset+msgLen]
			offset += (msgLen + 3) &^ 3
			if msgSeq != seq {
				continue
			}
			switch msgType {
			case nlmsgError:
				if len(payload) < 4 {
					return 0, 0, diagMiss
				}
				code := int32(binary.NativeEndian.Uint32(payload[0:4]))
				if code == 0 {
					continue
				}
				errno := syscall.Errno(-code)
				if errno == syscall.ENOENT {
					return 0, 0, diagMiss
				}
				if errno == syscall.EOPNOTSUPP || errno == syscall.EPERM || errno == syscall.EACCES || errno == syscall.ENOSYS {
					return 0, 0, diagUnsupported
				}
				return 0, 0, diagMiss
			case nlmsgDone:
				return 0, 0, diagMiss
			case sockDiagByFamily:
				if len(payload) >= inetDiagMsgLen {
					uid := binary.NativeEndian.Uint32(payload[64:68])
					inode := uint64(binary.NativeEndian.Uint32(payload[68:72]))
					if inode != 0 {
						return inode, uid, diagHit
					}
				}
				return 0, 0, diagMiss
			}
		}
	}
	return 0, 0, diagMiss
}

func lookupSocketInodeProcNet(network string, src, dst netip.AddrPort) (inode uint64, uid uint32, hasUID bool, ok bool) {
	srcAddr := src.Addr().Unmap()
	dstAddr := netip.Addr{}
	dstPort := uint16(0)
	if dst.IsValid() {
		dstAddr = dst.Addr().Unmap()
		dstPort = dst.Port()
	}

	var files []struct {
		path string
		isV6 bool
	}
	if srcAddr.Is4() {
		files = append(files,
			struct {
				path string
				isV6 bool
			}{"/proc/net/" + network, false},
			struct {
				path string
				isV6 bool
			}{"/proc/net/" + network + "6", true},
		)
	} else {
		files = append(files, struct {
			path string
			isV6 bool
		}{"/proc/net/" + network + "6", true})
	}

	var fallbackInode uint64
	var fallbackUID uint32
	var hasFallback bool

	for _, f := range files {
		file, err := os.Open(f.path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(file)
		first := true
		for sc.Scan() {
			if first {
				first = false
				continue
			}
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 {
				continue
			}
			lAddr, lPort, okL := parseProcNetAddrPort(fields[1], f.isV6)
			if !okL || lPort != src.Port() {
				continue
			}
			rAddr, rPort, okR := parseProcNetAddrPort(fields[2], f.isV6)
			if !okR {
				continue
			}
			ino, errIno := strconv.ParseUint(fields[9], 10, 64)
			if errIno != nil || ino == 0 {
				continue
			}
			u64, _ := strconv.ParseUint(fields[7], 10, 32)
			u32 := uint32(u64)

			lUnmapped := lAddr.Unmap()
			rUnmapped := rAddr.Unmap()
			localExact := lUnmapped == srcAddr
			localWild := lUnmapped.IsUnspecified()

			if network == "tcp" {
				if localExact && dstPort != 0 && rPort == dstPort && rUnmapped == dstAddr {
					_ = file.Close()
					return ino, u32, true, true
				}
			} else {
				if localExact && dstPort != 0 && rPort == dstPort && rUnmapped == dstAddr {
					_ = file.Close()
					return ino, u32, true, true
				}
				if localExact && rPort == 0 && rUnmapped.IsUnspecified() {
					fallbackInode, fallbackUID, hasFallback = ino, u32, true
				} else if !hasFallback && localWild && rPort == 0 && rUnmapped.IsUnspecified() {
					fallbackInode, fallbackUID, hasFallback = ino, u32, true
				}
			}
		}
		_ = file.Close()
	}

	if hasFallback {
		return fallbackInode, fallbackUID, true, true
	}
	return 0, 0, false, false
}

func parseProcNetAddrPort(hexPair string, isV6 bool) (netip.Addr, uint16, bool) {
	addrHex, portHex, ok := strings.Cut(hexPair, ":")
	if !ok {
		return netip.Addr{}, 0, false
	}
	port64, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return netip.Addr{}, 0, false
	}
	if !isV6 {
		if len(addrHex) != 8 {
			return netip.Addr{}, 0, false
		}
		w, err := strconv.ParseUint(addrHex, 16, 32)
		if err != nil {
			return netip.Addr{}, 0, false
		}
		var b [4]byte
		binary.NativeEndian.PutUint32(b[:], uint32(w))
		return netip.AddrFrom4(b), uint16(port64), true
	}
	if len(addrHex) != 32 {
		return netip.Addr{}, 0, false
	}
	var b [16]byte
	for i := 0; i < 4; i++ {
		w, err := strconv.ParseUint(addrHex[i*8:(i+1)*8], 16, 32)
		if err != nil {
			return netip.Addr{}, 0, false
		}
		binary.NativeEndian.PutUint32(b[i*4:(i+1)*4], uint32(w))
	}
	return netip.AddrFrom16(b), uint16(port64), true
}

func resolveInodeProcessLinux(inode uint64, uid uint32, hasUID bool) (ProcessInfo, bool) {
	now := time.Now()
	var candidatePIDs []int

	linuxProcMu.Lock()
	if ce, ok := linuxInodeCache[inode]; ok && ce.expiry.After(now) {
		linuxProcMu.Unlock()
		return ce.info, true
	}
	if len(linuxPIDCache) > 0 {
		candidatePIDs = make([]int, 0, len(linuxPIDCache)+1)
		for pid, ce := range linuxPIDCache {
			if ce.expiry.After(now) {
				candidatePIDs = append(candidatePIDs, pid)
			}
		}
	}
	linuxProcMu.Unlock()

	target := "socket:[" + strconv.FormatUint(inode, 10) + "]"

	// Fast path: check current process and recently seen active PIDs before scanning /proc.
	selfPID := os.Getpid()
	if pidOwnsSocketTarget(selfPID, target) {
		if info, ok := getCachedOrReadLinuxProc(selfPID, uid, hasUID, now); ok {
			cacheLinuxInode(inode, info, now)
			return info, true
		}
	}
	for _, pid := range candidatePIDs {
		if pid == selfPID {
			continue
		}
		if pidOwnsSocketTarget(pid, target) {
			if info, ok := getCachedOrReadLinuxProc(pid, uid, hasUID, now); ok {
				cacheLinuxInode(inode, info, now)
				return info, true
			}
		}
	}

	// Full /proc scan filtered by socket UID when available.
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return ProcessInfo{}, false
	}
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(de.Name())
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		if hasUID {
			if fi, serr := de.Info(); serr == nil {
				if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
					continue
				}
			}
		}
		if pidOwnsSocketTarget(pid, target) {
			if info, ok := getCachedOrReadLinuxProc(pid, uid, hasUID, now); ok {
				cacheLinuxInode(inode, info, now)
				return info, true
			}
		}
	}
	return ProcessInfo{}, false
}

func pidOwnsSocketTarget(pid int, target string) bool {
	fdDir := "/proc/" + strconv.Itoa(pid) + "/fd"
	fds, err := os.ReadDir(fdDir)
	if err != nil {
		return false
	}
	for _, fd := range fds {
		link, err := os.Readlink(fdDir + "/" + fd.Name())
		if err == nil && link == target {
			return true
		}
	}
	return false
}

func clearProcessCacheOS() {
	linuxProcMu.Lock()
	clear(linuxInodeCache)
	clear(linuxPIDCache)
	linuxProcMu.Unlock()
}

// readLinuxProcStartTime reads field 22 (starttime in clock ticks) from /proc/<pid>/stat.
// Combining (PID, startTime) uniquely identifies a process instance across PID reuse (R4).
func readLinuxProcStartTime(pid int) (uint64, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	// Field 2 (comm) is enclosed in parentheses and may contain spaces/parentheses,
	// so split after the LAST ')' per proc(5).
	closeIdx := strings.LastIndexByte(string(data), ')')
	if closeIdx < 0 || closeIdx+2 >= len(data) {
		return 0, false
	}
	rest := strings.Fields(string(data[closeIdx+2:]))
	// Field 3 (state) is rest[0]; field 22 (starttime) is rest[19].
	if len(rest) <= 19 {
		return 0, false
	}
	st, err := strconv.ParseUint(rest[19], 10, 64)
	if err != nil {
		return 0, false
	}
	return st, true
}

func getCachedOrReadLinuxProc(pid int, uid uint32, hasUID bool, now time.Time) (ProcessInfo, bool) {
	curStart, hasStart := readLinuxProcStartTime(pid)

	linuxProcMu.Lock()
	if ce, ok := linuxPIDCache[pid]; ok && ce.expiry.After(now) {
		if hasStart && ce.startTime != 0 && ce.startTime == curStart {
			linuxProcMu.Unlock()
			return ce.info, true
		}
		// PID was recycled or startTime unavailable -> invalidate stale cache entry!
		delete(linuxPIDCache, pid)
	}
	linuxProcMu.Unlock()

	info, ok := readLinuxProcessInfo(pid, uid, hasUID)
	if !ok {
		return ProcessInfo{}, false
	}

	// Re-verify startTime after reading /proc/<pid>/exe to eliminate TOCTOU on rapid PID reuse.
	if hasStart {
		if afterStart, okAfter := readLinuxProcStartTime(pid); !okAfter || afterStart != curStart {
			return ProcessInfo{}, false
		}
	}

	linuxProcMu.Lock()
	if len(linuxPIDCache) >= linuxPIDCacheCap {
		for k, v := range linuxPIDCache {
			if !v.expiry.After(now) {
				delete(linuxPIDCache, k)
			}
		}
		if len(linuxPIDCache) >= linuxPIDCacheCap {
			clear(linuxPIDCache)
		}
	}
	linuxPIDCache[pid] = cachedLinuxProc{info: info, startTime: curStart, expiry: now.Add(linuxProcCacheTTL)}
	linuxProcMu.Unlock()
	return info, true
}

func cacheLinuxInode(inode uint64, info ProcessInfo, now time.Time) {
	linuxProcMu.Lock()
	if len(linuxInodeCache) >= linuxInodeCacheCap {
		for k, v := range linuxInodeCache {
			if !v.expiry.After(now) {
				delete(linuxInodeCache, k)
			}
		}
		if len(linuxInodeCache) >= linuxInodeCacheCap {
			clear(linuxInodeCache)
		}
	}
	linuxInodeCache[inode] = cachedLinuxProc{info: info, expiry: now.Add(linuxProcCacheTTL)}
	linuxProcMu.Unlock()
}

func readLinuxProcessInfo(pid int, uid uint32, hasUID bool) (ProcessInfo, bool) {
	procDir := "/proc/" + strconv.Itoa(pid)
	exePath, err := os.Readlink(procDir + "/exe")
	if err == nil {
		exePath = strings.TrimSuffix(exePath, " (deleted)")
	} else {
		exePath = ""
	}
	name := ""
	if exePath != "" {
		name = filepath.Base(exePath)
	}
	if name == "" {
		if commBytes, cerr := os.ReadFile(procDir + "/comm"); cerr == nil {
			name = strings.TrimSpace(string(commBytes))
		}
	}
	if name == "" && exePath == "" {
		return ProcessInfo{}, false
	}

	userName := ""
	if !hasUID {
		if fi, serr := os.Stat(procDir); serr == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				uid = st.Uid
				hasUID = true
			}
		}
	}
	if hasUID {
		userName = lookupLinuxUserName(uid)
	}

	return ProcessInfo{
		PID:  pid,
		Name: name,
		Path: exePath,
		User: userName,
	}, true
}

func lookupLinuxUserName(uid uint32) string {
	linuxProcMu.Lock()
	if name, ok := linuxUserCache[uid]; ok {
		linuxProcMu.Unlock()
		return name
	}
	linuxProcMu.Unlock()

	uidStr := strconv.FormatUint(uint64(uid), 10)
	name := uidStr
	if u, err := user.LookupId(uidStr); err == nil && u.Username != "" {
		name = u.Username
	}

	linuxProcMu.Lock()
	if len(linuxUserCache) >= linuxUserCacheCap {
		clear(linuxUserCache)
	}
	linuxUserCache[uid] = name
	linuxProcMu.Unlock()
	return name
}

func listInstalledDesktopAppsOS() []DesktopAppInfo {
	// Key by normalized full Path when available so two binaries with the same
	// basename at different paths are NEVER conflated (R4).
	byKey := make(map[string]DesktopAppInfo)
	baseToKeys := make(map[string][]string)

	addOrMerge := func(app DesktopAppInfo) {
		baseKey := strings.ToLower(strings.TrimSpace(app.Executable))
		if baseKey == "" {
			return
		}
		normPath := strings.TrimSpace(app.Path)
		mapKey := baseKey
		if normPath != "" {
			mapKey = strings.ToLower(filepath.Clean(normPath))
		}
		if existing, ok := byKey[mapKey]; ok {
			existing.Running = existing.Running || app.Running
			if app.Name != "" && (existing.Name == "" || existing.Name == existing.Executable) {
				existing.Name = app.Name
			}
			if existing.Path == "" && normPath != "" {
				existing.Path = normPath
			}
			byKey[mapKey] = existing
			return
		}
		// If merging a .desktop entry without absolute path and exactly one running entry matches basename, enrich it.
		if normPath == "" && len(baseToKeys[baseKey]) == 1 {
			k := baseToKeys[baseKey][0]
			existing := byKey[k]
			if app.Name != "" && (existing.Name == "" || existing.Name == existing.Executable) {
				existing.Name = app.Name
			}
			byKey[k] = existing
			return
		}
		byKey[mapKey] = app
		baseToKeys[baseKey] = append(baseToKeys[baseKey], mapKey)
	}

	// 1. Enumerate running user-readable processes from /proc.
	if entries, err := os.ReadDir("/proc"); err == nil {
		for _, de := range entries {
			if !de.IsDir() {
				continue
			}
			pid, err := strconv.Atoi(de.Name())
			if err != nil || pid <= 0 {
				continue
			}
			procDir := "/proc/" + de.Name()
			exePath, err := os.Readlink(procDir + "/exe")
			if err != nil || exePath == "" {
				continue // skip kernel threads & unreadable root daemons
			}
			exePath = strings.TrimSuffix(exePath, " (deleted)")
			exeBase := filepath.Base(exePath)
			key := strings.ToLower(strings.TrimSpace(exeBase))
			if key == "" {
				continue
			}
			addOrMerge(DesktopAppInfo{
				ID:         key,
				Name:       exeBase,
				Executable: exeBase,
				Path:       exePath,
				Running:    true,
			})
		}
	}

	// 2. Merge installed .desktop application entries.
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "share", "applications"),
			filepath.Join(home, ".local", "share", "flatpak", "exports", "share", "applications"),
		)
	}
	dirs = append(dirs,
		"/usr/local/share/applications",
		"/usr/share/applications",
		"/var/lib/flatpak/exports/share/applications",
	)

	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".desktop") {
				continue
			}
			app, ok := parseLinuxDesktopFile(filepath.Join(dir, f.Name()))
			if !ok {
				continue
			}
			addOrMerge(app)
		}
	}

	// Assign unambiguous full-path IDs whenever multiple entries share a basename (R4).
	out := make([]DesktopAppInfo, 0, len(byKey))
	for _, app := range byKey {
		baseKey := strings.ToLower(strings.TrimSpace(app.Executable))
		if len(baseToKeys[baseKey]) > 1 && app.Path != "" {
			app.ID = app.Path
		}
		out = append(out, app)
	}
	return out
}

func parseLinuxDesktopFile(path string) (DesktopAppInfo, bool) {
	f, err := os.Open(path)
	if err != nil {
		return DesktopAppInfo{}, false
	}
	defer f.Close()

	var (
		inEntry   bool
		entryType string
		name      string
		execLine  string
		tryExec   string
		noDisplay bool
		hidden    bool
	)

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if inEntry {
				break
			}
			inEntry = line == "[Desktop Entry]"
			continue
		}
		if !inEntry {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "Type":
			entryType = v
		case "Name":
			if name == "" {
				name = v
			}
		case "Exec":
			if execLine == "" {
				execLine = v
			}
		case "TryExec":
			if tryExec == "" {
				tryExec = v
			}
		case "NoDisplay":
			noDisplay = strings.EqualFold(v, "true")
		case "Hidden":
			hidden = strings.EqualFold(v, "true")
		}
	}

	if entryType != "Application" || noDisplay || hidden || name == "" {
		return DesktopAppInfo{}, false
	}

	exeToken := extractDesktopExecBinary(tryExec)
	if exeToken == "" {
		exeToken = extractDesktopExecBinary(execLine)
	}
	if exeToken == "" {
		return DesktopAppInfo{}, false
	}
	exeBase := filepath.Base(exeToken)
	if exeBase == "" || exeBase == "." || exeBase == "/" {
		return DesktopAppInfo{}, false
	}
	exePath := ""
	if filepath.IsAbs(exeToken) {
		exePath = exeToken
	}

	return DesktopAppInfo{
		ID:         strings.ToLower(exeBase),
		Name:       name,
		Executable: exeBase,
		Path:       exePath,
		Running:    false,
	}, true
}

func extractDesktopExecBinary(raw string) string {
	fields := splitDesktopExecFields(raw)
	i := 0
	for i < len(fields) {
		tok := fields[i]
		if tok == "" {
			i++
			continue
		}
		base := filepath.Base(tok)
		if base == "env" {
			i++
			for i < len(fields) && (strings.HasPrefix(fields[i], "-") || strings.Contains(fields[i], "=")) {
				i++
			}
			continue
		}
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "/") {
			i++
			continue
		}
		if strings.HasPrefix(tok, "%") {
			i++
			continue
		}
		return tok
	}
	return ""
}

func splitDesktopExecFields(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			continue
		}
		if r == ' ' || r == '\t' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
