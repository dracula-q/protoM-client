//go:build windows

package platform

import (
	"encoding/binary"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	winAFInet                    = 2
	winAFInet6                   = 23
	winTCPTableOwnerPIDAll       = 5
	winUDPTableOwnerPID          = 1
	winErrorInsufficientBuffer   = 122
	winProcessQueryLimitedInfo   = 0x1000
	winTH32CSSnapProcess         = 0x00000002
	winProcCacheTTL              = 2 * time.Second
	winPIDCacheCap               = 1024
	winMaxTableBufBytes          = 16 << 20 // 16 MiB safety bound
)

var (
	modIPHlpAPI               = syscall.NewLazyDLL("iphlpapi.dll")
	procGetExtendedTcpTable   = modIPHlpAPI.NewProc("GetExtendedTcpTable")
	procGetExtendedUdpTable   = modIPHlpAPI.NewProc("GetExtendedUdpTable")

	modKernel32Proc             = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess             = modKernel32Proc.NewProc("OpenProcess")
	procQueryFullProcessImageW  = modKernel32Proc.NewProc("QueryFullProcessImageNameW")
	procGetProcessTimes         = modKernel32Proc.NewProc("GetProcessTimes")
	procCloseHandle             = modKernel32Proc.NewProc("CloseHandle")
)

type cachedWinProc struct {
	info         ProcessInfo
	creationTime uint64 // FILETIME creation timestamp to prevent PID reuse confusion (R4)
	expiry       time.Time
}

var (
	winProcMu    sync.Mutex
	winPIDCache  = make(map[uint32]cachedWinProc)
)

func resolveSocketProcessOS(network string, src, dst netip.AddrPort) (ProcessInfo, bool) {
	var (
		pid uint32
		ok  bool
	)
	switch network {
	case "tcp":
		pid, ok = lookupWindowsTCPPID(src, dst)
	case "udp":
		pid, ok = lookupWindowsUDPPID(src)
	default:
		return ProcessInfo{}, false
	}
	if !ok || pid == 0 {
		return ProcessInfo{}, false
	}
	return resolveWindowsPIDInfo(pid)
}

func lookupWindowsTCPPID(src, dst netip.AddrPort) (uint32, bool) {
	srcAddr := src.Addr().Unmap()
	dstAddr := netip.Addr{}
	dstPort := uint16(0)
	if dst.IsValid() {
		dstAddr = dst.Addr().Unmap()
		dstPort = dst.Port()
	}

	if srcAddr.Is4() {
		if pid, ok := lookupWindowsTCP4PID(srcAddr, src.Port(), dstAddr, dstPort); ok {
			return pid, true
		}
		// Dual-stack IPv4-mapped IPv6 socket fallback.
		s16 := netip.AddrFrom16(srcAddr.As16())
		d16 := dstAddr
		if d16.Is4() {
			d16 = netip.AddrFrom16(d16.As16())
		}
		return lookupWindowsTCP6PID(s16, src.Port(), d16, dstPort)
	}
	if srcAddr.Is6() {
		return lookupWindowsTCP6PID(srcAddr, src.Port(), dstAddr, dstPort)
	}
	return 0, false
}

func fetchWindowsExtendedTable(proc *syscall.LazyProc, af, tableClass uint32) ([]byte, bool) {
	var size uint32
	r1, _, _ := proc.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(af),
		uintptr(tableClass),
		0,
	)
	if r1 != winErrorInsufficientBuffer || size == 0 || size > winMaxTableBufBytes {
		return nil, false
	}
	// Add headroom in case new connections open between sizing and fetch.
	bufSize := size + 4096
	if bufSize > winMaxTableBufBytes {
		bufSize = winMaxTableBufBytes
	}
	for attempt := 0; attempt < 3; attempt++ {
		buf := make([]byte, bufSize)
		sz := uint32(len(buf))
		r1, _, _ = proc.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&sz)),
			0,
			uintptr(af),
			uintptr(tableClass),
			0,
		)
		if r1 == 0 {
			if int(sz) <= len(buf) {
				return buf[:sz], true
			}
			return buf, true
		}
		if r1 != winErrorInsufficientBuffer || sz == 0 || sz > winMaxTableBufBytes {
			return nil, false
		}
		bufSize = sz + 4096
		if bufSize > winMaxTableBufBytes {
			bufSize = winMaxTableBufBytes
		}
	}
	return nil, false
}

func lookupWindowsTCP4PID(srcAddr netip.Addr, srcPort uint16, dstAddr netip.Addr, dstPort uint16) (uint32, bool) {
	buf, ok := fetchWindowsExtendedTable(procGetExtendedTcpTable, winAFInet, winTCPTableOwnerPIDAll)
	if !ok || len(buf) < 4 {
		return 0, false
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	const rowSize = 24
	if count <= 0 || 4+count*rowSize > len(buf) {
		count = (len(buf) - 4) / rowSize
	}
	var fallbackPID uint32
	for i := 0; i < count; i++ {
		row := buf[4+i*rowSize : 4+(i+1)*rowSize]
		lAddr := netip.AddrFrom4([4]byte{row[4], row[5], row[6], row[7]})
		lPort := binary.BigEndian.Uint16(row[8:10])
		if lPort != srcPort {
			continue
		}
		rAddr := netip.AddrFrom4([4]byte{row[12], row[13], row[14], row[15]})
		rPort := binary.BigEndian.Uint16(row[16:18])
		pid := binary.LittleEndian.Uint32(row[20:24])
		if pid == 0 {
			continue
		}
		if dstPort != 0 && rPort == dstPort && rAddr == dstAddr {
			if lAddr == srcAddr {
				return pid, true
			}
			if lAddr.IsUnspecified() && fallbackPID == 0 {
				fallbackPID = pid
			}
		}
	}
	if fallbackPID != 0 {
		return fallbackPID, true
	}
	return 0, false
}

func lookupWindowsTCP6PID(srcAddr netip.Addr, srcPort uint16, dstAddr netip.Addr, dstPort uint16) (uint32, bool) {
	buf, ok := fetchWindowsExtendedTable(procGetExtendedTcpTable, winAFInet6, winTCPTableOwnerPIDAll)
	if !ok || len(buf) < 4 {
		return 0, false
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	const rowSize = 56
	if count <= 0 || 4+count*rowSize > len(buf) {
		count = (len(buf) - 4) / rowSize
	}
	var fallbackPID uint32
	for i := 0; i < count; i++ {
		row := buf[4+i*rowSize : 4+(i+1)*rowSize]
		var lBytes, rBytes [16]byte
		copy(lBytes[:], row[0:16])
		lAddr := netip.AddrFrom16(lBytes).Unmap()
		lPort := binary.BigEndian.Uint16(row[20:22])
		if lPort != srcPort {
			continue
		}
		copy(rBytes[:], row[24:40])
		rAddr := netip.AddrFrom16(rBytes).Unmap()
		rPort := binary.BigEndian.Uint16(row[44:46])
		pid := binary.LittleEndian.Uint32(row[52:56])
		if pid == 0 {
			continue
		}
		if dstPort != 0 && rPort == dstPort && rAddr == dstAddr.Unmap() {
			if lAddr == srcAddr.Unmap() {
				return pid, true
			}
			if lAddr.IsUnspecified() && fallbackPID == 0 {
				fallbackPID = pid
			}
		}
	}
	if fallbackPID != 0 {
		return fallbackPID, true
	}
	return 0, false
}

func lookupWindowsUDPPID(src netip.AddrPort) (uint32, bool) {
	srcAddr := src.Addr().Unmap()
	if srcAddr.Is4() {
		if pid, ok := lookupWindowsUDP4PID(srcAddr, src.Port()); ok {
			return pid, true
		}
		return lookupWindowsUDP6PID(netip.AddrFrom16(srcAddr.As16()), src.Port())
	}
	if srcAddr.Is6() {
		return lookupWindowsUDP6PID(srcAddr, src.Port())
	}
	return 0, false
}

func lookupWindowsUDP4PID(srcAddr netip.Addr, srcPort uint16) (uint32, bool) {
	buf, ok := fetchWindowsExtendedTable(procGetExtendedUdpTable, winAFInet, winUDPTableOwnerPID)
	if !ok || len(buf) < 4 {
		return 0, false
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	const rowSize = 12
	if count <= 0 || 4+count*rowSize > len(buf) {
		count = (len(buf) - 4) / rowSize
	}
	var wildPID uint32
	for i := 0; i < count; i++ {
		row := buf[4+i*rowSize : 4+(i+1)*rowSize]
		lAddr := netip.AddrFrom4([4]byte{row[0], row[1], row[2], row[3]})
		lPort := binary.BigEndian.Uint16(row[4:6])
		if lPort != srcPort {
			continue
		}
		pid := binary.LittleEndian.Uint32(row[8:12])
		if pid == 0 {
			continue
		}
		if lAddr == srcAddr {
			return pid, true
		}
		if lAddr.IsUnspecified() && wildPID == 0 {
			wildPID = pid
		}
	}
	if wildPID != 0 {
		return wildPID, true
	}
	return 0, false
}

func lookupWindowsUDP6PID(srcAddr netip.Addr, srcPort uint16) (uint32, bool) {
	buf, ok := fetchWindowsExtendedTable(procGetExtendedUdpTable, winAFInet6, winUDPTableOwnerPID)
	if !ok || len(buf) < 4 {
		return 0, false
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	const rowSize = 28
	if count <= 0 || 4+count*rowSize > len(buf) {
		count = (len(buf) - 4) / rowSize
	}
	var wildPID uint32
	for i := 0; i < count; i++ {
		row := buf[4+i*rowSize : 4+(i+1)*rowSize]
		var lBytes [16]byte
		copy(lBytes[:], row[0:16])
		lAddr := netip.AddrFrom16(lBytes).Unmap()
		lPort := binary.BigEndian.Uint16(row[20:22])
		if lPort != srcPort {
			continue
		}
		pid := binary.LittleEndian.Uint32(row[24:28])
		if pid == 0 {
			continue
		}
		if lAddr == srcAddr.Unmap() {
			return pid, true
		}
		if lAddr.IsUnspecified() && wildPID == 0 {
			wildPID = pid
		}
	}
	if wildPID != 0 {
		return wildPID, true
	}
	return 0, false
}

func clearProcessCacheOS() {
	winProcMu.Lock()
	clear(winPIDCache)
	winProcMu.Unlock()
}

func resolveWindowsPIDInfo(pid uint32) (ProcessInfo, bool) {
	now := time.Now()
	curCT, hasCT := queryWindowsProcessCreationTime(pid)

	winProcMu.Lock()
	if ce, ok := winPIDCache[pid]; ok && ce.expiry.After(now) {
		if hasCT && ce.creationTime != 0 && ce.creationTime == curCT {
			winProcMu.Unlock()
			return ce.info, true
		}
		delete(winPIDCache, pid)
	}
	winProcMu.Unlock()

	path, ct, ok := queryWindowsProcessPathAndTime(pid)
	if !ok || path == "" {
		return ProcessInfo{}, false
	}
	info := ProcessInfo{
		PID:  int(pid),
		Name: filepath.Base(path),
		Path: path,
	}

	winProcMu.Lock()
	if len(winPIDCache) >= winPIDCacheCap {
		for k, v := range winPIDCache {
			if !v.expiry.After(now) {
				delete(winPIDCache, k)
			}
		}
		if len(winPIDCache) >= winPIDCacheCap {
			clear(winPIDCache)
		}
	}
	winPIDCache[pid] = cachedWinProc{info: info, creationTime: ct, expiry: now.Add(winProcCacheTTL)}
	winProcMu.Unlock()
	return info, true
}

func queryWindowsProcessCreationTime(pid uint32) (uint64, bool) {
	h, _, _ := procOpenProcess.Call(uintptr(winProcessQueryLimitedInfo), 0, uintptr(pid))
	if h == 0 {
		return 0, false
	}
	defer procCloseHandle.Call(h)
	return getProcessCreationTimeHandle(h)
}

func getProcessCreationTimeHandle(h uintptr) (uint64, bool) {
	var ct, et, kt, ut syscall.Filetime
	r1, _, _ := procGetProcessTimes.Call(
		h,
		uintptr(unsafe.Pointer(&ct)),
		uintptr(unsafe.Pointer(&et)),
		uintptr(unsafe.Pointer(&kt)),
		uintptr(unsafe.Pointer(&ut)),
	)
	if r1 == 0 {
		return 0, false
	}
	return (uint64(ct.HighDateTime) << 32) | uint64(ct.LowDateTime), true
}

func queryWindowsProcessPath(pid uint32) (string, bool) {
	p, _, ok := queryWindowsProcessPathAndTime(pid)
	return p, ok
}

func queryWindowsProcessPathAndTime(pid uint32) (string, uint64, bool) {
	h, _, _ := procOpenProcess.Call(uintptr(winProcessQueryLimitedInfo), 0, uintptr(pid))
	if h == 0 {
		return "", 0, false
	}
	defer procCloseHandle.Call(h)

	ct, _ := getProcessCreationTimeHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r1, _, _ := procQueryFullProcessImageW.Call(
		h,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 == 0 || size == 0 {
		return "", 0, false
	}
	if int(size) > len(buf) {
		size = uint32(len(buf))
	}
	return syscall.UTF16ToString(buf[:size]), ct, true
}

func listInstalledDesktopAppsOS() []DesktopAppInfo {
	// Key by normalized full Path when available so identical exe names in different
	// directories are NEVER collapsed into one entry (R4).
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
			if app.Name != "" && (existing.Name == "" || strings.EqualFold(existing.Name, strings.TrimSuffix(existing.Executable, filepath.Ext(existing.Executable)))) {
				existing.Name = app.Name
			}
			if existing.Path == "" && normPath != "" {
				existing.Path = normPath
			}
			byKey[mapKey] = existing
			return
		}
		byKey[mapKey] = app
		baseToKeys[baseKey] = append(baseToKeys[baseKey], mapKey)
	}

	// 1. Enumerate running processes via CreateToolhelp32Snapshot / Process32FirstW / Process32NextW.
	snap, err := syscall.CreateToolhelp32Snapshot(winTH32CSSnapProcess, 0)
	if err == nil {
		defer syscall.CloseHandle(snap)
		var pe syscall.ProcessEntry32
		pe.Size = uint32(unsafe.Sizeof(pe))
		if err := syscall.Process32First(snap, &pe); err == nil {
			for {
				if pe.ProcessID > 4 {
					exe := syscall.UTF16ToString(pe.ExeFile[:])
					fullPath, _ := queryWindowsProcessPath(pe.ProcessID)
					if fullPath != "" {
						exe = filepath.Base(fullPath)
					}
					key := strings.ToLower(strings.TrimSpace(exe))
					if key != "" {
						addOrMerge(DesktopAppInfo{
							ID:         key,
							Name:       strings.TrimSuffix(exe, filepath.Ext(exe)),
							Executable: exe,
							Path:       fullPath,
							Running:    true,
						})
					}
				}
				if err := syscall.Process32Next(snap, &pe); err != nil {
					break
				}
			}
		}
	}

	// 2. Scan Start Menu & common program directories for installed desktop apps.
	pf := os.Getenv("ProgramFiles")
	pf86 := os.Getenv("ProgramFiles(x86)")
	localApp := os.Getenv("LOCALAPPDATA")
	appData := os.Getenv("APPDATA")

	type knownWinApp struct {
		name  string
		exe   string
		paths []string
	}
	known := []knownWinApp{
		{name: "Firefox", exe: "firefox.exe", paths: []string{filepath.Join(pf, "Mozilla Firefox", "firefox.exe"), filepath.Join(pf86, "Mozilla Firefox", "firefox.exe")}},
		{name: "Google Chrome", exe: "chrome.exe", paths: []string{filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"), filepath.Join(pf86, "Google", "Chrome", "Application", "chrome.exe"), filepath.Join(localApp, "Google", "Chrome", "Application", "chrome.exe")}},
		{name: "Microsoft Edge", exe: "msedge.exe", paths: []string{filepath.Join(pf86, "Microsoft", "Edge", "Application", "msedge.exe"), filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe")}},
		{name: "Brave", exe: "brave.exe", paths: []string{filepath.Join(pf, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"), filepath.Join(localApp, "BraveSoftware", "Brave-Browser", "Application", "brave.exe")}},
		{name: "Telegram", exe: "Telegram.exe", paths: []string{filepath.Join(appData, "Telegram Desktop", "Telegram.exe")}},
		{name: "Discord", exe: "Discord.exe", paths: []string{filepath.Join(localApp, "Discord", "Update.exe")}},
		{name: "Steam", exe: "steam.exe", paths: []string{filepath.Join(pf86, "Steam", "steam.exe")}},
		{name: "qBittorrent", exe: "qbittorrent.exe", paths: []string{filepath.Join(pf, "qBittorrent", "qbittorrent.exe")}},
	}
	for _, k := range known {
		key := strings.ToLower(k.exe)
		for _, p := range k.paths {
			if p == "" {
				continue
			}
			if _, serr := os.Stat(p); serr == nil {
				addOrMerge(DesktopAppInfo{
					ID:         key,
					Name:       k.name,
					Executable: k.exe,
					Path:       p,
					Running:    false,
				})
				break
			}
		}
	}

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
