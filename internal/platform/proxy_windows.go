//go:build windows

package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	internetOptionRefresh              = 37
	internetOptionSettingsChanged      = 39
	internetOptionPerConnectionOption  = 75
	internetOptionProxySettingsChanged = 95

	internetPerConnFlags         = 1
	internetPerConnProxyServer   = 2
	internetPerConnProxyBypass   = 3
	internetPerConnAutoconfigURL = 4
	internetPerConnFlagsUI       = 10

	proxyTypeDirect       = 0x00000001
	proxyTypeProxy        = 0x00000002
	proxyTypeAutoProxyURL = 0x00000004
	proxyTypeAutoDetect   = 0x00000008

	wininetRasMaxEntryName = 256
	wininetMaxPath         = 260
	wininetExtraKey        = "wininet_connections"
)

var (
	modWininet  = windows.NewLazySystemDLL("wininet.dll")
	modRasapi32 = windows.NewLazySystemDLL("rasapi32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procInternetQueryOptionW = modWininet.NewProc("InternetQueryOptionW")
	procInternetSetOptionW   = modWininet.NewProc("InternetSetOptionW")
	procRasEnumEntriesW      = modRasapi32.NewProc("RasEnumEntriesW")
	procGlobalFree           = modKernel32.NewProc("GlobalFree")
)

// internetPerConnOptionW mirrors Windows INTERNET_PER_CONN_OPTIONW.
// Value is a union of DWORD, LPWSTR, and FILETIME (8 bytes on both 32- and 64-bit).
type internetPerConnOptionW struct {
	dwOption uint32
	value    uint64
}

// internetPerConnOptionListW mirrors Windows INTERNET_PER_CONN_OPTION_LISTW.
type internetPerConnOptionListW struct {
	dwSize        uint32
	pszConnection *uint16
	dwOptionCount uint32
	dwOptionError uint32
	pOptions      *internetPerConnOptionW
}

// rasEntryNameW mirrors Windows RASENTRYNAMEW (version 5+).
type rasEntryNameW struct {
	dwSize          uint32
	szEntryName     [wininetRasMaxEntryName + 1]uint16
	dwFlags         uint32
	szPhonebookPath [wininetMaxPath + 1]uint16
}

type wininetConnSnapshot struct {
	Flags         uint32 `json:"flags"`
	ProxyServer   string `json:"proxy_server,omitempty"`
	ProxyBypass   string `json:"proxy_bypass,omitempty"`
	AutoconfigURL string `json:"autoconfig_url,omitempty"`
}

type windowsProxyDriver struct{}

// DefaultSystemProxyDriver returns the Windows current-user WinINet system
// proxy driver. It never touches WinHTTP global configuration.
func DefaultSystemProxyDriver() SystemProxyDriver {
	return windowsProxyDriver{}
}

func (windowsProxyDriver) Supported() error {
	if err := modWininet.Load(); err != nil {
		return fmt.Errorf("%w: wininet.dll unavailable: %v", ErrUnsupported, err)
	}
	return nil
}

func (windowsProxyDriver) ReadState() (ProxyState, error) {
	if err := modWininet.Load(); err != nil {
		return ProxyState{}, fmt.Errorf("%w: wininet.dll unavailable: %v", ErrUnsupported, err)
	}
	conns := enumWinINetConnections()
	snaps := make(map[string]wininetConnSnapshot, len(conns))
	for _, name := range conns {
		snap, err := queryWinINetConnection(name)
		if err != nil {
			if name == "" {
				return ProxyState{}, fmt.Errorf("platform: query WinINet LAN settings: %w", err)
			}
			continue
		}
		snaps[name] = snap
	}
	lan := snaps[""]
	st := snapshotToProxyState(lan)
	if len(snaps) > 0 {
		if raw, err := json.Marshal(snaps); err == nil {
			st.Extra = map[string]string{wininetExtraKey: string(raw)}
		}
	}
	return st.Normalize(), nil
}

func (windowsProxyDriver) WriteState(state ProxyState) error {
	if err := modWininet.Load(); err != nil {
		return fmt.Errorf("%w: wininet.dll unavailable: %v", ErrUnsupported, err)
	}
	state = state.Normalize()
	conns := enumWinINetConnections()

	// If Extra carries exact per-connection WinINet snapshots (captured prior
	// to protoM's Apply), restore each connection verbatim.
	var savedSnaps map[string]wininetConnSnapshot
	if raw := state.Extra[wininetExtraKey]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &savedSnaps)
	}

	var errs []error
	for _, name := range conns {
		var snap wininetConnSnapshot
		if savedSnaps != nil {
			if prev, ok := savedSnaps[name]; ok {
				snap = prev
			} else {
				snap = proxyStateToSnapshot(state)
			}
		} else {
			snap = proxyStateToSnapshot(state)
		}
		if err := setWinINetConnection(name, snap); err != nil {
			label := name
			if label == "" {
				label = "LAN"
			}
			errs = append(errs, fmt.Errorf("%s: %w", label, err))
		}
	}
	announceWinINetChange()
	return errors.Join(errs...)
}

// enumWinINetConnections returns "" (LAN settings) plus any RAS/dial-up/VPN
// connectoid names, matching Throne's windows_SystemProxy.cpp approach.
func enumWinINetConnections() []string {
	names := []string{""}
	if err := modRasapi32.Load(); err != nil {
		return names
	}
	var bytesNeeded, count uint32
	r1, _, _ := procRasEnumEntriesW.Call(
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&bytesNeeded)),
		uintptr(unsafe.Pointer(&count)),
	)
	const errorBufferTooSmall = 603
	if r1 != errorBufferTooSmall || bytesNeeded == 0 {
		return names
	}
	entrySize := uint32(unsafe.Sizeof(rasEntryNameW{}))
	n := bytesNeeded/entrySize + 1
	entries := make([]rasEntryNameW, n)
	entries[0].dwSize = entrySize
	bufBytes := uint32(len(entries)) * entrySize
	r1, _, _ = procRasEnumEntriesW.Call(
		0,
		0,
		uintptr(unsafe.Pointer(&entries[0])),
		uintptr(unsafe.Pointer(&bufBytes)),
		uintptr(unsafe.Pointer(&count)),
	)
	if r1 != 0 {
		return names
	}
	for i := uint32(0); i < count && int(i) < len(entries); i++ {
		if s := windows.UTF16ToString(entries[i].szEntryName[:]); s != "" {
			names = append(names, s)
		}
	}
	return names
}

func queryWinINetConnection(connName string) (wininetConnSnapshot, error) {
	var connPtr *uint16
	if connName != "" {
		var err error
		connPtr, err = windows.UTF16PtrFromString(connName)
		if err != nil {
			return wininetConnSnapshot{}, err
		}
	}

	// Microsoft's rule (also used in Throne): read FLAGS_UI (IE8+) and fall back
	// to FLAGS, while always writing FLAGS.
	flags, err := queryWinINetFlags(connPtr)
	if err != nil {
		return wininetConnSnapshot{}, err
	}

	opts := [3]internetPerConnOptionW{
		{dwOption: internetPerConnProxyServer},
		{dwOption: internetPerConnProxyBypass},
		{dwOption: internetPerConnAutoconfigURL},
	}
	list := internetPerConnOptionListW{
		dwSize:        uint32(unsafe.Sizeof(internetPerConnOptionListW{})),
		pszConnection: connPtr,
		dwOptionCount: uint32(len(opts)),
		pOptions:      &opts[0],
	}
	size := list.dwSize
	r1, _, callErr := procInternetQueryOptionW.Call(
		0,
		internetOptionPerConnectionOption,
		uintptr(unsafe.Pointer(&list)),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 == 0 {
		return wininetConnSnapshot{}, callErr
	}

	readAndFree := func(val *uint64) string {
		if *val == 0 {
			return ""
		}
		p := *(**uint16)(unsafe.Pointer(val))
		s := windows.UTF16PtrToString(p)
		_, _, _ = procGlobalFree.Call(uintptr(unsafe.Pointer(p)))
		*val = 0
		return s
	}

	return wininetConnSnapshot{
		Flags:         flags,
		ProxyServer:   readAndFree(&opts[0].value),
		ProxyBypass:   readAndFree(&opts[1].value),
		AutoconfigURL: readAndFree(&opts[2].value),
	}, nil
}

func queryWinINetFlags(connPtr *uint16) (uint32, error) {
	var lastErr error
	for _, which := range []uint32{internetPerConnFlagsUI, internetPerConnFlags} {
		var opt internetPerConnOptionW
		opt.dwOption = which
		list := internetPerConnOptionListW{
			dwSize:        uint32(unsafe.Sizeof(internetPerConnOptionListW{})),
			pszConnection: connPtr,
			dwOptionCount: 1,
			pOptions:      &opt,
		}
		size := list.dwSize
		r1, _, callErr := procInternetQueryOptionW.Call(
			0,
			internetOptionPerConnectionOption,
			uintptr(unsafe.Pointer(&list)),
			uintptr(unsafe.Pointer(&size)),
		)
		runtime.KeepAlive(connPtr)
		runtime.KeepAlive(&opt)
		runtime.KeepAlive(&list)
		if r1 != 0 {
			return uint32(opt.value), nil
		}
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			lastErr = callErr
		}
	}
	if lastErr != nil {
		return 0, lastErr
	}
	return 0, errors.New("platform: InternetQueryOptionW failed")
}

func setWinINetConnection(connName string, snap wininetConnSnapshot) error {
	var connPtr *uint16
	if connName != "" {
		var err error
		connPtr, err = windows.UTF16PtrFromString(connName)
		if err != nil {
			return err
		}
	}
	serverPtr, err := windows.UTF16PtrFromString(snap.ProxyServer)
	if err != nil {
		return err
	}
	bypassPtr, err := windows.UTF16PtrFromString(snap.ProxyBypass)
	if err != nil {
		return err
	}
	pacPtr, err := windows.UTF16PtrFromString(snap.AutoconfigURL)
	if err != nil {
		return err
	}

	opts := [4]internetPerConnOptionW{
		{dwOption: internetPerConnFlags, value: uint64(snap.Flags)},
		{dwOption: internetPerConnProxyServer, value: uint64(uintptr(unsafe.Pointer(serverPtr)))},
		{dwOption: internetPerConnProxyBypass, value: uint64(uintptr(unsafe.Pointer(bypassPtr)))},
		{dwOption: internetPerConnAutoconfigURL, value: uint64(uintptr(unsafe.Pointer(pacPtr)))},
	}
	list := internetPerConnOptionListW{
		dwSize:        uint32(unsafe.Sizeof(internetPerConnOptionListW{})),
		pszConnection: connPtr,
		dwOptionCount: uint32(len(opts)),
		pOptions:      &opts[0],
	}
	r1, _, callErr := procInternetSetOptionW.Call(
		0,
		internetOptionPerConnectionOption,
		uintptr(unsafe.Pointer(&list)),
		uintptr(list.dwSize),
	)
	runtime.KeepAlive(connPtr)
	runtime.KeepAlive(serverPtr)
	runtime.KeepAlive(bypassPtr)
	runtime.KeepAlive(pacPtr)
	runtime.KeepAlive(&opts)
	runtime.KeepAlive(&list)
	if r1 == 0 {
		return callErr
	}
	return nil
}

func announceWinINetChange() {
	_, _, _ = procInternetSetOptionW.Call(0, internetOptionSettingsChanged, 0, 0)
	_, _, _ = procInternetSetOptionW.Call(0, internetOptionProxySettingsChanged, 0, 0)
	_, _, _ = procInternetSetOptionW.Call(0, internetOptionRefresh, 0, 0)
}

func snapshotToProxyState(snap wininetConnSnapshot) ProxyState {
	st := ProxyState{
		PACURL:     strings.TrimSpace(snap.AutoconfigURL),
		AutoDetect: snap.Flags&proxyTypeAutoDetect != 0,
		RawServer:  strings.TrimSpace(snap.ProxyServer),
	}
	if snap.ProxyBypass != "" {
		for _, item := range strings.Split(snap.ProxyBypass, ";") {
			item = strings.TrimSpace(item)
			if item != "" {
				st.Bypass = append(st.Bypass, item)
			}
		}
	}
	parseWinINetProxyServer(snap.ProxyServer, &st)

	switch {
	case snap.Flags&proxyTypeProxy != 0:
		st.Enabled = true
		st.Mode = ProxyModeManual
	case snap.Flags&proxyTypeAutoProxyURL != 0 && st.PACURL != "":
		st.Enabled = true
		st.Mode = ProxyModePAC
	case snap.Flags&proxyTypeAutoDetect != 0:
		st.Enabled = true
		st.Mode = ProxyModeAuto
	default:
		st.Enabled = false
		st.Mode = ProxyModeNone
	}
	return st.Normalize()
}

func proxyStateToSnapshot(st ProxyState) wininetConnSnapshot {
	st = st.Normalize()
	var flags uint32 = proxyTypeDirect
	if st.AutoDetect || st.Mode == ProxyModeAuto {
		flags |= proxyTypeAutoDetect
	}
	if st.Mode == ProxyModePAC || (st.PACURL != "" && st.Mode != ProxyModeNone && st.Mode != ProxyModeManual) {
		flags |= proxyTypeAutoProxyURL
	}
	if st.Mode == ProxyModeManual {
		flags |= proxyTypeProxy
	}
	server := st.RawServer
	if server == "" {
		server = formatWinINetProxyServer(st)
	}
	bypass := strings.Join(st.Bypass, ";")
	return wininetConnSnapshot{
		Flags:         flags,
		ProxyServer:   server,
		ProxyBypass:   bypass,
		AutoconfigURL: st.PACURL,
	}
}

func formatWinINetProxyServer(st ProxyState) string {
	if !st.HTTP.IsZero() && st.HTTP == st.HTTPS && st.HTTP == st.FTP && st.SOCKS.IsZero() {
		return st.HTTP.String()
	}
	var parts []string
	if !st.HTTP.IsZero() {
		parts = append(parts, "http="+st.HTTP.String())
	}
	if !st.HTTPS.IsZero() {
		parts = append(parts, "https="+st.HTTPS.String())
	}
	if !st.FTP.IsZero() {
		parts = append(parts, "ftp="+st.FTP.String())
	}
	if !st.SOCKS.IsZero() {
		parts = append(parts, "socks="+st.SOCKS.String())
	}
	return strings.Join(parts, ";")
}

func parseWinINetProxyServer(raw string, st *ProxyState) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if !strings.Contains(raw, "=") {
		if ep, err := ParseProxyEndpoint(strings.TrimPrefix(strings.TrimPrefix(raw, "http://"), "https://")); err == nil {
			st.HTTP = ep
			st.HTTPS = ep
			st.FTP = ep
		}
		return
	}
	for _, entry := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if idx := strings.Index(v, "://"); idx >= 0 {
			v = v[idx+3:]
		}
		host, portStr, err := net.SplitHostPort(v)
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		ep := ProxyEndpoint{Host: host, Port: port}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "http":
			st.HTTP = ep
		case "https":
			st.HTTPS = ep
		case "ftp":
			st.FTP = ep
		case "socks":
			st.SOCKS = ep
		}
	}
}
