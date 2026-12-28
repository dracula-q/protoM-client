// Package gui implements the native GPU-accelerated Gio desktop client for
// protoM ("Obsidian, bone, cream" design system).
package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
	"github.com/dracula-q/protoM-client/internal/tunnel"
	"github.com/dracula-q/protoM-client/internal/updater"
	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
)

const (
	defaultModeCacheTTL          = 8 * time.Second
	defaultSubSyncTimeout        = 30 * time.Second
	defaultAutoUpdateDelay       = 5 * time.Second
	defaultAutoUpdateCheckWindow = 6 * time.Hour
	defaultThroughputInterval    = 1 * time.Second
)

// ErrStorageUnavailablePrompt signals to the Profiles import panel that OS
// secure storage is unavailable and explicit user consent is required before
// keeping profiles in memory only (§6.4).
var ErrStorageUnavailablePrompt = errors.New("secure storage unavailable; user confirmation required")

// ModeAvailability reports whether a desktop session mode can be started and
// the exact sanitized reason shown in the state line when unavailable (§4.2, §5.2).
type ModeAvailability struct {
	Available bool
	Reason    string
}

// ProfileSummary holds strictly non-secret metadata and local endpoint defaults
// for rendering profile rows and idle planned telemetry without touching keys.
type ProfileSummary struct {
	ID                     string
	Name                   string
	SubscriptionID         string
	ServerCount            int
	ServerIDs              []string
	ServerNames            []string
	BalanceMode            string
	BalanceActive          int
	Failover               bool
	SOCKS5                 string
	HTTP                   string
	HasAuth                bool
	ExternalListen         bool
	AllowExternal          bool
	RoutingRules           []profiles.RouteRule
	RuleSetIDs             []string
	RuleSetLinks           []profiles.ProfileRuleSetLink
	RoutingLayers          []profiles.RoutingLayer
	CatchAllSource         string
	DefaultRouteAction     string
	DefaultRouteServerID   string
	DefaultRouteServerName string
	AppSplit               profiles.AppSplitConfig
	SecretVer              uint64
	UpdatedAt              time.Time
}

// Backend decouples the Gio UI from OS side effects so both production wiring
// (LiveBackend) and deterministic visual/unit tests share the exact same UI code.
type Backend interface {
	ListProfiles() []ProfileSummary
	ValidateRaw(raw []byte, allowExternal bool) core.ValidationResult
	ImportProfile(name string, raw []byte, allowExternal bool, forceMemory bool) (ProfileSummary, error)
	RenameProfile(id, newName string) (ProfileSummary, error)
	DeleteProfile(id string) error

	InMemoryOnly() bool
	SecureStorageUnavailable() bool
	RetrySecureStorage() error

	RestorePending() bool
	RetryRestore() error

	CheckMode(mode core.Mode) ModeAvailability
	InvalidateModeCache()
	SetOnAsyncUpdate(fn func())

	StartSession(ctx context.Context, profileID string, mode core.Mode) (uint64, error)
	StopSession(ctx context.Context) error
	Snapshot() core.Snapshot
	Subscribe() (<-chan core.Event, func())

	ProbeServer(ctx context.Context, profileID string, serverIndex int) (core.ProbeResult, error)
	DiagnoseServer(ctx context.Context, profileID string, serverIndex int, onStep func(step, total int, label string)) (core.DiagnoseResult, error)

	// Settings, Autostart, Split Tunneling & Kill Switch.
	GetSettings() settings.Settings
	UpdateSettings(fn func(*settings.Settings) error) (settings.Settings, error)
	SetAutostart(enabled bool) error
	SetSplitTunnel(cfg settings.SplitTunnelSettings) error
	DisengageKillSwitch() error

	// Subscriptions.
	ListSubscriptions() []settings.SubscriptionMeta
	AddSubscription(name, rawURL string, autoUpdate bool, intervalHours int) (settings.SubscriptionMeta, subscriptions.SyncResult, error)
	UpdateSubscription(id string) (subscriptions.SyncResult, error)
	UpdateAllSubscriptions() error
	RemoveSubscription(id string, deleteProfiles bool) error

	// Auto-Updater.
	LatestUpdate() *updater.ReleaseInfo
	CheckForUpdate(ctx context.Context) (*updater.ReleaseInfo, error)
	DownloadAndApplyUpdate(ctx context.Context, info *updater.ReleaseInfo, onProgress func(downloaded, total int64)) (string, error)

	// Live throughput sparkline, redacted logs, and diagnostic bundle export.
	TrafficHistory() []logbuf.TrafficSample
	Logs(level, query string) []logbuf.Entry
	ClearLogs()
	ExportDiagnosticBundle(diagText string) (path string, content string, err error)

	Close() error
}

// LiveBackendOptions configures a production LiveBackend.
type LiveBackendOptions struct {
	StateDir                string
	MemoryOnly              bool
	WintunDLLDir            string
	HelperIPCPath           string
	TunName                 string
	TunCIDR                 string
	TunDNS                  string
	IPv6Policy              tunnel.IPv6Policy
	SecretBackend           profiles.SecretBackend
	ProxyDriver             platform.SystemProxyDriver
	OpenTun                 func(platform.TunConfig) (platform.TunDevice, error)
	ResolveHost             func(ctx context.Context, host string) ([]netip.Addr, error)
	KillSwitchHook          core.KillSwitchHook
	SetAutostartFn          func(platform.AutostartOptions, bool) error
	WatchSleepFn            func(ctx context.Context, onResume func())
	SubscriptionFetcher     *subscriptions.Fetcher
	SubscriptionTick        time.Duration
	UpdateChecker           *updater.Checker
	CurrentVersion          string
	ExecutablePath          string
	ModeCacheTTL            time.Duration
	SampleInterval          time.Duration
	AutoUpdateInitialDelay  time.Duration
	AutoUpdateCheckInterval time.Duration
	DisableAutoUpdateCheck  bool
	// Optional test hooks for U4 Save-As diagnostic export.
	SaveFileDialogFn func(ctx context.Context, opts platform.SaveFileDialogOptions) (string, error)
}

type modeCacheEntry struct {
	avail     ModeAvailability
	checkedAt time.Time
	valid     bool
}

// LiveBackend wires the Gio desktop UI to core.Engine, profiles.Store,
// settings.Store, subscriptions.Scheduler, updater.Checker,
// platform.ProxyManager, platform.KillSwitch, and platform.OpenTun + tunnel.Stack.
type LiveBackend struct {
	mu                sync.Mutex
	opts              LiveBackendOptions
	stateDir          string
	store             *profiles.Store
	settingsStore     *settings.Store
	scheduler         *subscriptions.Scheduler
	secureUnavailable bool
	restorePending    bool
	proxyMgr          *platform.ProxyManager
	localKillSwitch   *platform.KillSwitch
	helperMu          sync.Mutex
	helperKS          atomic.Pointer[helperKillSwitchHook]
	engine            *core.Engine
	extraCache        map[string]profileCachedConfig
	addrCache         *serverAddrCache
	starting          bool
	logs              *logbuf.Ring
	throughput        *logbuf.ThroughputHistory

	modeMu         sync.RWMutex
	modeCache      map[core.Mode]modeCacheEntry
	modeRefreshing map[core.Mode]bool
	modeTTL        time.Duration

	updateMu     sync.RWMutex
	latestUpdate *updater.ReleaseInfo

	updateCheckOnce   sync.Once
	updateCheckMu     sync.Mutex
	updateCheckFlight *updateCheckFlight
	updateWake        chan struct{}

	asyncUpdateMu sync.RWMutex
	onAsyncUpdate func()

	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

type updateCheckFlight struct {
	done chan struct{}
	info *updater.ReleaseInfo
	err  error
}

type profileCachedConfig struct {
	BalanceMode    string
	SOCKS5         string
	HTTP           string
	ExternalListen bool
}

// NewLiveBackend initializes the desktop backend, opens settings and profile
// storage, performs safe crash recovery, and starts background monitors
// (async mode-check warmer, sleep/wake recovery, subscription scheduler, and
// optional background update check).
func NewLiveBackend(opts LiveBackendOptions) (*LiveBackend, error) {
	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		if base, err := os.UserConfigDir(); err == nil && strings.TrimSpace(base) != "" {
			stateDir = filepath.Join(base, "protom")
		} else if opts.MemoryOnly {
			stateDir = filepath.Join(os.TempDir(), fmt.Sprintf("protom-gui-%d", os.Getpid()))
		} else {
			return nil, errors.New("cannot determine user config directory; specify -state-dir")
		}
	}
	if opts.TunName == "" {
		opts.TunName = platform.DefaultTunName
	}
	if opts.TunCIDR == "" {
		opts.TunCIDR = platform.DefaultTunIPv4CIDR
	}
	if opts.TunDNS == "" {
		opts.TunDNS = platform.DefaultTunDNSIP
	}
	if opts.IPv6Policy == "" {
		opts.IPv6Policy = tunnel.IPv6Block
	}
	modeTTL := opts.ModeCacheTTL
	if modeTTL <= 0 {
		modeTTL = defaultModeCacheTTL
	}

	settingsStore, err := settings.Open(stateDir, opts.MemoryOnly)
	if err != nil {
		return nil, fmt.Errorf("open settings store: %w", err)
	}

	proxyMgr, err := platform.NewProxyManager(stateDir, opts.ProxyDriver)
	if err != nil {
		return nil, err
	}

	restorePending := false
	if recErr := proxyMgr.RecoverStale(); recErr != nil &&
		!errors.Is(recErr, platform.ErrUnsupported) &&
		!errors.Is(recErr, platform.ErrProxyConflict) &&
		!errors.Is(recErr, platform.ErrProxyLocked) {
		restorePending = true
	}

	// Always recover any stale Linux /etc/resolv.conf backup or orphaned TUN
	// bypass routes on startup before DNS resolution or session startup runs.
	// Both are flock-protected and safe no-ops while a live VPN holds the lock.
	_ = recoverPlatformTunBypassRoutes()
	_ = recoverPlatformResolvConf()

	rootKSDir := defaultRootKillSwitchStateDir()
	ksDir := ""
	if !opts.MemoryOnly {
		if rootKSDir != "" {
			ksDir = rootKSDir
		} else {
			ksDir = stateDir
		}
		if exe, eerr := resolveExePath(opts.ExecutablePath); eerr == nil {
			_ = updater.CleanupOldBackup(exe)
		}
	}
	// Best-effort startup crash recovery for stale Kill Switch routes.
	// Root/elevated processes must never read a Kill Switch journal from a
	// user-controlled stateDir.
	recoverKillSwitchForStateDir(stateDir, opts.MemoryOnly)

	bgCtx, bgCancel := context.WithCancel(context.Background())

	lb := &LiveBackend{
		opts:            opts,
		stateDir:        stateDir,
		settingsStore:   settingsStore,
		proxyMgr:        proxyMgr,
		localKillSwitch: platform.NewKillSwitch(ksDir),
		restorePending:  restorePending,
		engine:          core.NewEngine(),
		extraCache:      make(map[string]profileCachedConfig),
		logs:            logbuf.NewRing(logbuf.DefaultCapacity),
		throughput:      logbuf.NewThroughputHistory(logbuf.RecommendedSampleCapacity),
		modeCache:       make(map[core.Mode]modeCacheEntry),
		modeRefreshing:  make(map[core.Mode]bool),
		modeTTL:         modeTTL,
		bgCtx:           bgCtx,
		bgCancel:        bgCancel,
		updateWake:      make(chan struct{}, 1),
	}
	lb.logs.SetOnChange(lb.notifyAsyncUpdate)
	lb.logs.Addf(logbuf.LevelInfo, "client", "backend initialized (memory_only=%t)", opts.MemoryOnly)

	storeDir := stateDir
	secretBackend := opts.SecretBackend
	if opts.MemoryOnly {
		secretBackend = profiles.NewMemorySecretBackend()
		storeDir = ""
	}

	store, err := profiles.OpenStore(profiles.StoreOptions{
		Dir:               storeDir,
		Backend:           secretBackend,
		MemoryOnly:        opts.MemoryOnly,
		AllowInMemoryOnly: opts.MemoryOnly,
	})
	if err != nil {
		if errors.Is(err, profiles.ErrSecretStoreUnavailable) && !opts.MemoryOnly {
			// Do not silently fall back to memory-only (§6.4); wait for explicit consent.
			lb.secureUnavailable = true
		} else {
			bgCancel()
			return nil, err
		}
	} else {
		lb.store = store
		lb.warmProfileCacheLocked()
		lb.ensureSchedulerLocked()
	}

	// Synchronize any surviving helper Kill Switch state synchronously on startup
	// so Snapshot().KillSwitchActive and DisengageKillSwitch() are accurate
	// immediately even before async mode warming finishes.
	lb.refreshHelperKillSwitch()

	// Warm mode availability cache asynchronously so Gio's first Frame never
	// runs blocking external commands.
	lb.InvalidateModeCache()

	// Start sleep/wake monitor so connections and bypass routes recover
	// immediately after laptop suspend/hibernate.
	watchSleep := opts.WatchSleepFn
	if watchSleep == nil {
		watchSleep = platform.WatchSleepResume
	}
	lb.bgWG.Add(1)
	go func() {
		defer lb.bgWG.Done()
		watchSleep(lb.bgCtx, lb.handlePowerResume)
	}()

	// Optional background update check when AutoUpdateCheck is enabled.
	// Capture the session start before launching the goroutine so a manual
	// check completed during the startup delay is recognized as this session's
	// check and does not trigger a duplicate request.
	if !opts.DisableAutoUpdateCheck && (!opts.MemoryOnly || opts.UpdateChecker != nil) {
		updateSessionStart := time.Now()
		lb.bgWG.Add(1)
		go func() {
			defer lb.bgWG.Done()
			lb.runBackgroundUpdateCheck(updateSessionStart)
		}()
	}

	// Capture engine lifecycle events, Kill Switch transitions, and fatal errors
	// into the redacted log ring buffer.
	evCh, evCancel := lb.engine.Subscribe()
	lb.bgWG.Add(1)
	go func() {
		defer lb.bgWG.Done()
		defer evCancel()
		lb.runEventLogger(evCh)
	}()

	// Sample live TX/RX throughput every 1s while a session is running.
	sampleInterval := opts.SampleInterval
	if sampleInterval <= 0 {
		sampleInterval = defaultThroughputInterval
	}
	lb.bgWG.Add(1)
	go func() {
		defer lb.bgWG.Done()
		lb.runThroughputSampler(sampleInterval)
	}()

	return lb, nil
}

func resolveExePath(override string) (string, error) {
	if s := strings.TrimSpace(override); s != "" {
		return s, nil
	}
	return os.Executable()
}

func (b *LiveBackend) currentVersion() string {
	if v := strings.TrimSpace(b.opts.CurrentVersion); v != "" {
		return v
	}
	return appVersion()
}

func (b *LiveBackend) SetOnAsyncUpdate(fn func()) {
	b.asyncUpdateMu.Lock()
	b.onAsyncUpdate = fn
	b.asyncUpdateMu.Unlock()
}

func (b *LiveBackend) notifyAsyncUpdate() {
	b.asyncUpdateMu.RLock()
	fn := b.onAsyncUpdate
	b.asyncUpdateMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (b *LiveBackend) handlePowerResume() {
	if b.bgCtx.Err() != nil {
		return
	}
	b.logs.Add(logbuf.LevelInfo, "power", "system wake detected; refreshing routes and connections")
	b.engine.OnNetworkOrPowerChange()

	rctx, cancel := context.WithTimeout(b.bgCtx, 5*time.Second)
	if err := b.RefreshNetwork(rctx); err != nil {
		b.logs.AddError("network", "bypass route refresh after wake failed", err)
	}
	cancel()

	b.InvalidateModeCache()
	b.notifyAsyncUpdate()
}

func snapshotTrafficBytes(c core.Counters) (tx, rx int64) {
	tx, rx = c.PayloadTxBytes, c.PayloadRxBytes
	if tx == 0 && rx == 0 {
		tx = c.TransportTxBytes + c.DirectUDPTxBytes
		rx = c.TransportRxBytes + c.DirectUDPRxBytes
	}
	return tx, rx
}

func (b *LiveBackend) runEventLogger(evCh <-chan core.Event) {
	var lastState core.State
	var lastKS bool
	for {
		select {
		case <-b.bgCtx.Done():
			return
		case ev, ok := <-evCh:
			if !ok {
				return
			}
			if ev.State != lastState {
				lvl := logbuf.LevelInfo
				if ev.State == core.StateFailed {
					lvl = logbuf.LevelError
				}
				if ev.Error != "" {
					b.logs.Addf(lvl, "engine", "session %d -> %s (%s)", ev.SessionID, ev.State, ev.Error)
				} else {
					b.logs.Addf(lvl, "engine", "session %d -> %s", ev.SessionID, ev.State)
				}
				lastState = ev.State
			} else if ev.Error != "" {
				b.logs.Addf(logbuf.LevelError, "engine", "session %d error: %s", ev.SessionID, ev.Error)
			}
			if ev.KillSwitchActive != lastKS {
				if ev.KillSwitchActive {
					b.logs.Add(logbuf.LevelWarn, "killswitch", "Kill Switch engaged; outbound traffic blocked")
				} else {
					b.logs.Add(logbuf.LevelInfo, "killswitch", "Kill Switch inactive")
				}
				lastKS = ev.KillSwitchActive
			}
			if ev.Notice != "" {
				b.logs.Add(logbuf.LevelInfo, "engine", ev.Notice)
			}
		}
	}
}

func (b *LiveBackend) runThroughputSampler(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-b.bgCtx.Done():
			return
		case now := <-ticker.C:
			snap := b.engine.Snapshot()
			if snap.State != core.StateRunning {
				continue
			}
			if _, ok := b.throughput.RecordSnapshot(now, snap); ok {
				b.notifyAsyncUpdate()
			}
		}
	}
}

// TrafficHistory returns a chronological copy of live TX/RX throughput samples.
func (b *LiveBackend) TrafficHistory() []logbuf.TrafficSample {
	return b.throughput.Samples()
}

// Logs returns redacted client log entries matching the optional level filter and query.
func (b *LiveBackend) Logs(level, query string) []logbuf.Entry {
	return b.logs.List(level, query)
}

// ClearLogs empties the in-memory redacted log buffer.
func (b *LiveBackend) ClearLogs() {
	b.logs.Clear()
}

// BuildDiagnosticBundle builds a strictly redacted JSON diagnostic bundle in
// memory without creating any files on disk (U4).
func (b *LiveBackend) BuildDiagnosticBundle(diagText string) ([]byte, bool, error) {
	snap := b.engine.Snapshot()
	memOnly := b.opts.MemoryOnly || b.InMemoryOnly()
	meta := logbuf.BundleMeta{
		App:         "protom-gui",
		Version:     b.currentVersion(),
		Mode:        string(snap.Mode),
		MemoryOnly:  memOnly,
		GeneratedAt: time.Now().UTC(),
	}
	data, err := logbuf.BuildBundle(meta, snap, b.logs.List("", ""), diagText)
	if err != nil {
		b.logs.AddError("diag", "export diagnostic bundle failed", err)
		return nil, memOnly, err
	}
	return data, memOnly, nil
}

// ExportDiagnosticBundleInteractive runs the U4 native Save-As export flow:
//   - In memory-only mode: builds redacted JSON strictly in memory without opening
//     a file save dialog or touching disk (returns "", content, nil).
//   - In persistent mode: opens the native Save-As dialog with suggested name
//     protom-diag-YYYYMMDD-HHMMSS.json and remembered last export dir, writes
//     atomically with 0600 permissions (preserving existing target file on error),
//     NEVER creates any temporary copy under stateDir/exports, and NEVER logs
//     file paths or private URIs.
func (b *LiveBackend) ExportDiagnosticBundleInteractive(ctx context.Context, diagText string, opts platform.SaveFileDialogOptions) (string, string, error) {
	data, memOnly, err := b.BuildDiagnosticBundle(diagText)
	if err != nil {
		return "", "", err
	}
	if memOnly {
		b.logs.Add(logbuf.LevelInfo, "diag", "diagnostic bundle generated (memory-only)")
		return "", string(data), nil
	}
	if strings.TrimSpace(opts.DefaultName) == "" {
		opts.DefaultName = fmt.Sprintf("protom-diag-%s.json", time.Now().Local().Format("20060102-150405"))
	}
	if strings.TrimSpace(opts.DefaultExt) == "" {
		opts.DefaultExt = "json"
	}
	if len(opts.Filters) == 0 {
		opts.Filters = platform.DefaultDiagnosticSaveFilters()
	}
	if strings.TrimSpace(opts.InitialDir) == "" {
		opts.InitialDir = strings.TrimSpace(b.settingsStore.Get().Workspace.LastExportDir)
	}
	saveDialogFn := b.opts.SaveFileDialogFn
	if saveDialogFn == nil {
		saveDialogFn = platform.SaveFileDialog
	}
	targetPath, err := saveDialogFn(ctx, opts)
	if err != nil {
		if errors.Is(err, platform.ErrDialogCancelled) {
			return "", "", platform.ErrDialogCancelled
		}
		b.logs.Add(logbuf.LevelWarn, "diag", "diagnostic save dialog unavailable or failed")
		return "", "", err
	}
	if err := platform.WriteFileAtomicSecure(targetPath, data); err != nil {
		b.logs.AddError("diag", "write diagnostic bundle failed", err)
		return "", "", err
	}
	if dir := filepath.Dir(targetPath); dir != "" && dir != "." {
		_, _ = b.settingsStore.Update(func(s *settings.Settings) error {
			s.Workspace.LastExportDir = dir
			return nil
		})
	}
	// Privacy rule (U4): never log filesystem paths or URIs.
	b.logs.Add(logbuf.LevelInfo, "diag", "diagnostic bundle saved")
	return targetPath, string(data), nil
}

// ExportDiagnosticBundle builds a strictly redacted JSON diagnostic bundle.
// When persistent storage is active, it saves the file under <stateDir>/exports
// with 0600 permissions for non-interactive/legacy callers. Interactive desktop
// exports use ExportDiagnosticBundleInteractive (U4).
func (b *LiveBackend) ExportDiagnosticBundle(diagText string) (string, string, error) {
	data, memOnly, err := b.BuildDiagnosticBundle(diagText)
	if err != nil {
		return "", "", err
	}
	if memOnly {
		b.logs.Add(logbuf.LevelInfo, "diag", "diagnostic bundle generated (memory-only)")
		return "", string(data), nil
	}
	exportDir := filepath.Join(b.stateDir, "exports")
	path, err := logbuf.WriteBundleFile(exportDir, data)
	if err != nil {
		b.logs.AddError("diag", "write diagnostic bundle failed", err)
		return "", string(data), err
	}
	b.logs.Add(logbuf.LevelInfo, "diag", "diagnostic bundle saved")
	return path, string(data), nil
}

func (b *LiveBackend) autoUpdateCheckInterval() time.Duration {
	if d := b.opts.AutoUpdateCheckInterval; d > 0 {
		return d
	}
	return defaultAutoUpdateCheckWindow
}

// ensureUpdateChannels initializes the lazily-created wake channel so
// zero-value LiveBackend instances used by small unit tests stay safe.
func (b *LiveBackend) ensureUpdateChannels() {
	b.updateCheckOnce.Do(func() {
		if b.updateWake == nil {
			b.updateWake = make(chan struct{}, 1)
		}
	})
}

func (b *LiveBackend) signalUpdateSchedule() {
	b.ensureUpdateChannels()
	select {
	case b.updateWake <- struct{}{}:
	default:
	}
}

// runBackgroundUpdateCheck performs the delayed startup check and then keeps
// checking on the normal interval while auto_update_check is enabled. A recent
// persisted LastUpdateCheck from an earlier process does not suppress the first
// check after launch because the in-memory release cache is empty; it only
// spaces out subsequent requests (and a manual check completed in this same
// session). Settings changes wake the loop immediately, including explicit
// disable/enable, and disabled automatic checks never issue requests.
func (b *LiveBackend) runBackgroundUpdateCheck(sessionStart time.Time) {
	delay := b.opts.AutoUpdateInitialDelay
	if delay <= 0 {
		delay = defaultAutoUpdateDelay
	}
	initial := time.NewTimer(delay)
	select {
	case <-b.bgCtx.Done():
		initial.Stop()
		return
	case <-initial.C:
	}

	interval := b.autoUpdateCheckInterval()
	var lastAttempt time.Time
	checkedThisSession := false
	for {
		if b.bgCtx.Err() != nil {
			return
		}
		cfg := b.settingsStore.Get()
		now := time.Now()
		due := false
		nextDue := now.Add(interval)
		if cfg.AutoUpdateCheck {
			// First check of this process always runs when auto-checks are
			// enabled unless a manual check already completed in this session.
			if !checkedThisSession && cfg.LastUpdateCheck.Before(sessionStart) {
				due = true
			} else {
				due = true
				consider := func(ts time.Time) {
					if ts.IsZero() {
						return
					}
					elapsed := now.Sub(ts)
					if elapsed < 0 {
						// Future timestamp from clock skew must not suppress checks.
						return
					}
					if elapsed >= interval {
						return
					}
					due = false
					if at := ts.Add(interval); at.Before(nextDue) {
						nextDue = at
					}
				}
				consider(cfg.LastUpdateCheck)
				consider(lastAttempt)
			}
		}
		if due {
			cctx, cancel := context.WithTimeout(b.bgCtx, updater.DefaultCheckTimeout)
			_, _ = b.CheckForUpdate(cctx)
			cancel()
			lastAttempt = time.Now()
			checkedThisSession = true
			continue
		}
		wait := time.Until(nextDue)
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		b.ensureUpdateChannels()
		select {
		case <-b.bgCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-b.updateWake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
}

func (b *LiveBackend) ensureSchedulerLocked() {
	if b.scheduler != nil || b.store == nil || b.settingsStore == nil {
		return
	}
	if b.bgCtx.Err() != nil {
		return
	}
	sched, err := subscriptions.NewScheduler(subscriptions.SchedulerOptions{
		Settings:     b.settingsStore,
		Profiles:     b.store,
		Fetcher:      b.opts.SubscriptionFetcher,
		TickInterval: b.opts.SubscriptionTick,
		OnSync: func(_ string, res subscriptions.SyncResult, meta settings.SubscriptionMeta, syncErr error) {
			b.mu.Lock()
			b.warmProfileCacheLocked()
			b.mu.Unlock()
			if syncErr != nil {
				b.logs.AddError("subscription", fmt.Sprintf("sync %q failed", meta.Name), syncErr)
			} else {
				b.logs.Addf(logbuf.LevelInfo, "subscription", "synced %q (added=%d updated=%d removed=%d)", meta.Name, res.Added, res.Updated, res.Removed)
			}
			b.notifyAsyncUpdate()
		},
	})
	if err == nil {
		b.scheduler = sched
	}
}

func (b *LiveBackend) warmProfileCacheLocked() {
	if b.store == nil {
		return
	}
	for _, m := range b.store.List() {
		if loaded, err := b.store.Load(m.ID); err == nil {
			b.cacheConfigLocked(m.ID, loaded.Config)
		}
	}
}

func (b *LiveBackend) cacheConfigLocked(id string, cfg *config.Client) {
	if cfg == nil {
		return
	}
	bm := cfg.Balance.Mode
	if bm == "" {
		bm = "site"
	}
	ext := (cfg.SOCKS5 != "" && !core.IsLoopbackListen(cfg.SOCKS5)) ||
		(cfg.HTTP != "" && !core.IsLoopbackListen(cfg.HTTP))
	b.extraCache[id] = profileCachedConfig{
		BalanceMode:    bm,
		SOCKS5:         cfg.SOCKS5,
		HTTP:           cfg.HTTP,
		ExternalListen: ext,
	}
}

func (b *LiveBackend) toSummaryLocked(m profiles.ProfileMeta) ProfileSummary {
	names := make([]string, len(m.ServerNames))
	for i, n := range m.ServerNames {
		names[i] = profiles.SanitizeText(n)
	}
	extra, ok := b.extraCache[m.ID]
	if !ok {
		extra = profileCachedConfig{
			BalanceMode: "site",
			SOCKS5:      profiles.DefaultSOCKS5Listen,
		}
	}
	return ProfileSummary{
		ID:                     m.ID,
		Name:                   profiles.SanitizeText(m.Name),
		SubscriptionID:         m.SubscriptionID,
		ServerCount:            m.ServerCount,
		ServerIDs:              slices.Clone(m.ServerIDs),
		ServerNames:            names,
		BalanceMode:            m.EffectiveBalanceMode(),
		BalanceActive:          m.BalanceActive,
		Failover:               m.FailoverEnabled(),
		SOCKS5:                 extra.SOCKS5,
		HTTP:                   extra.HTTP,
		HasAuth:                m.HasAuth,
		ExternalListen:         extra.ExternalListen,
		AllowExternal:          m.ModeDefaults.AllowExternalListen,
		RoutingRules:           slices.Clone(m.RoutingRules),
		RuleSetIDs:             slices.Clone(m.RuleSetIDs),
		RuleSetLinks:           cloneProfileRuleSetLinksGUI(m.RuleSetLinks),
		RoutingLayers:          cloneRoutingLayersGUI(m.RoutingLayers),
		CatchAllSource:         m.CatchAllSource,
		DefaultRouteAction:     m.DefaultRouteAction,
		DefaultRouteServerID:   m.DefaultRouteServerID,
		DefaultRouteServerName: m.DefaultRouteServerName,
		AppSplit:               m.AppSplit.Clone(),
		SecretVer:              m.SecretVer,
		UpdatedAt:              m.UpdatedAt,
	}
}

func (b *LiveBackend) ListProfiles() []ProfileSummary {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return nil
	}
	metas := b.store.List()
	out := make([]ProfileSummary, len(metas))
	for i, m := range metas {
		out[i] = b.toSummaryLocked(m)
	}
	return out
}

func (b *LiveBackend) ValidateRaw(raw []byte, allowExternal bool) core.ValidationResult {
	return core.Validate(raw, core.ValidateOptions{
		AllowExternalListen: allowExternal,
	})
}

func (b *LiveBackend) ImportProfile(name string, raw []byte, allowExternal bool, forceMemory bool) (ProfileSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.store == nil {
		// Re-probe OS secret store before prompting or opting into memory-only.
		st, err := profiles.OpenStore(profiles.StoreOptions{
			Dir:               b.stateDir,
			Backend:           b.opts.SecretBackend,
			AllowInMemoryOnly: false,
		})
		if err == nil {
			b.store = st
			b.secureUnavailable = false
			b.warmProfileCacheLocked()
			b.ensureSchedulerLocked()
		} else if errors.Is(err, profiles.ErrSecretStoreUnavailable) {
			if !forceMemory {
				b.secureUnavailable = true
				return ProfileSummary{}, ErrStorageUnavailablePrompt
			}
			memStore, merr := profiles.OpenStore(profiles.StoreOptions{
				Dir:               "",
				Backend:           profiles.NewMemorySecretBackend(),
				MemoryOnly:        true,
				AllowInMemoryOnly: true,
			})
			if merr != nil {
				return ProfileSummary{}, merr
			}
			b.store = memStore
			b.secureUnavailable = true
			b.ensureSchedulerLocked()
		} else {
			return ProfileSummary{}, err
		}
	}

	impOpts := profiles.ImportOptions{
		Name:                name,
		AllowExternalListen: allowExternal,
	}
	imp, err := profiles.ImportRaw(raw, impOpts)
	if err != nil {
		return ProfileSummary{}, err
	}
	defer clear(imp.Canonical)

	meta, err := b.store.ImportAndSave(raw, impOpts, profiles.ModeDefaults{
		AllowExternalListen: allowExternal,
	})
	if err != nil {
		if errors.Is(err, profiles.ErrSecretStoreUnavailable) && !b.store.InMemoryOnly() {
			b.secureUnavailable = true
			if !forceMemory {
				return ProfileSummary{}, ErrStorageUnavailablePrompt
			}
			memStore, merr := profiles.OpenStore(profiles.StoreOptions{
				Dir:               "",
				Backend:           profiles.NewMemorySecretBackend(),
				MemoryOnly:        true,
				AllowInMemoryOnly: true,
			})
			if merr != nil {
				return ProfileSummary{}, merr
			}
			meta, err = memStore.ImportAndSave(raw, impOpts, profiles.ModeDefaults{
				AllowExternalListen: allowExternal,
			})
			if err != nil {
				return ProfileSummary{}, err
			}
			b.replaceProfileStoreLocked(memStore)
		} else {
			return ProfileSummary{}, err
		}
	}
	b.cacheConfigLocked(meta.ID, imp.Config)
	return b.toSummaryLocked(meta), nil
}

func (b *LiveBackend) RenameProfile(id, newName string) (ProfileSummary, error) {
	newName = strings.TrimSpace(profiles.SanitizeText(newName))
	if newName == "" {
		return ProfileSummary{}, errors.New("profile name cannot be empty")
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.ErrProfileNotFound
	}
	loaded, err := b.store.Load(id)
	if err != nil {
		return ProfileSummary{}, err
	}
	raw, err := json.Marshal(loaded.Config)
	if err != nil {
		return ProfileSummary{}, err
	}
	defer clear(raw)

	md := loaded.Meta.ModeDefaults
	updated, err := b.store.Update(id, raw, profiles.ImportOptions{
		Name:                newName,
		SubscriptionID:      loaded.Meta.SubscriptionID,
		AllowEmptySOCKS5:    md.AllowEmptySOCKS5,
		AllowExternalListen: md.AllowExternalListen,
	}, &md)
	if err != nil {
		return ProfileSummary{}, err
	}
	b.cacheConfigLocked(updated.ID, loaded.Config)
	return b.toSummaryLocked(updated), nil
}

// replaceProfileStoreLocked installs store as the backend's active profile
// store and rebinds the subscription scheduler to it. The previous scheduler
// (if any) is closed asynchronously so callers holding b.mu never block on an
// in-flight subscription fetch.
func (b *LiveBackend) replaceProfileStoreLocked(store *profiles.Store) {
	oldSched := b.scheduler
	b.scheduler = nil
	b.store = store
	b.ensureSchedulerLocked()
	if oldSched != nil {
		go func() { _ = oldSched.Close() }()
	}
}

func (b *LiveBackend) DeleteProfile(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return profiles.ErrProfileNotFound
	}
	if err := b.store.Delete(id); err != nil {
		return err
	}
	delete(b.extraCache, id)
	return nil
}

func (b *LiveBackend) InMemoryOnly() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.store != nil && b.store.InMemoryOnly()
}

func (b *LiveBackend) SecureStorageUnavailable() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.secureUnavailable || (b.store != nil && b.store.InMemoryOnly())
}

func (b *LiveBackend) RetrySecureStorage() error {
	b.mu.Lock()
	st, err := profiles.OpenStore(profiles.StoreOptions{
		Dir:               b.stateDir,
		Backend:           b.opts.SecretBackend,
		AllowInMemoryOnly: false,
	})
	if err != nil {
		b.secureUnavailable = true
		b.mu.Unlock()
		return err
	}
	// Migrate any volatile in-memory profiles into persistent secure storage,
	// preserving profile IDs and metadata. On error, leave b.store intact.
	if b.store != nil && b.store.InMemoryOnly() {
		if err := st.MigrateFrom(b.store); err != nil {
			b.secureUnavailable = true
			b.mu.Unlock()
			return err
		}
	}
	oldSched := b.scheduler
	b.scheduler = nil
	b.store = st
	b.secureUnavailable = false
	b.warmProfileCacheLocked()
	b.ensureSchedulerLocked()
	b.mu.Unlock()

	if oldSched != nil {
		_ = oldSched.Close()
	}
	return nil
}

func (b *LiveBackend) RestorePending() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.restorePending
}

func (b *LiveBackend) RetryRestore() error {
	b.mu.Lock()
	pm := b.proxyMgr
	b.mu.Unlock()

	err := pm.RecoverStale()
	if errors.Is(err, platform.ErrProxyConflict) || errors.Is(err, platform.ErrUnsupported) || errors.Is(err, platform.ErrProxyLocked) {
		err = nil
	}
	b.mu.Lock()
	b.restorePending = err != nil
	b.mu.Unlock()
	return err
}

func (b *LiveBackend) probeModeSync(mode core.Mode) ModeAvailability {
	switch mode {
	case core.ModeLocal:
		return ModeAvailability{Available: true}
	case core.ModeSystemProxy:
		if err := b.proxyMgr.Supported(); err != nil {
			return ModeAvailability{
				Available: false,
				Reason:    "system proxy unsupported here, use Local",
			}
		}
		return ModeAvailability{Available: true}
	case core.ModeTUN:
		return checkPlatformTunAvailability(b.opts.WintunDLLDir, b.opts.HelperIPCPath)
	default:
		return ModeAvailability{Available: false, Reason: "unsupported mode"}
	}
}

func (b *LiveBackend) startModeRefreshLocked(mode core.Mode) {
	if b.modeRefreshing[mode] || b.bgCtx.Err() != nil {
		return
	}
	b.modeRefreshing[mode] = true
	b.bgWG.Add(1)
	go func() {
		defer b.bgWG.Done()
		avail := b.probeModeSync(mode)
		if mode == core.ModeTUN && b.refreshHelperKillSwitch() {
			b.notifyAsyncUpdate()
		}

		b.modeMu.Lock()
		prev := b.modeCache[mode]
		b.modeCache[mode] = modeCacheEntry{
			avail:     avail,
			checkedAt: time.Now(),
			valid:     true,
		}
		delete(b.modeRefreshing, mode)
		changed := !prev.valid || prev.avail != avail
		b.modeMu.Unlock()

		if changed && b.bgCtx.Err() == nil {
			b.notifyAsyncUpdate()
		}
	}()
}

// CheckMode returns cached mode availability without ever blocking the Gio
// render thread on external OS commands or IPC probes. Expired or cold entries
// trigger an async background refresh that invokes OnAsyncUpdate when fresh
// availability arrives.
func (b *LiveBackend) CheckMode(mode core.Mode) ModeAvailability {
	switch mode {
	case core.ModeLocal:
		return ModeAvailability{Available: true}
	case core.ModeSystemProxy, core.ModeTUN:
	default:
		return ModeAvailability{Available: false, Reason: "unsupported mode"}
	}

	b.modeMu.Lock()
	entry := b.modeCache[mode]
	stale := !entry.valid || time.Since(entry.checkedAt) >= b.modeTTL
	if stale {
		b.startModeRefreshLocked(mode)
	}
	avail := entry.avail
	valid := entry.valid
	b.modeMu.Unlock()

	if !valid {
		return ModeAvailability{Available: true}
	}
	return avail
}

// InvalidateModeCache marks cached mode checks stale and schedules immediate
// asynchronous refreshes for System Proxy and TUN availability.
func (b *LiveBackend) InvalidateModeCache() {
	b.modeMu.Lock()
	for _, m := range []core.Mode{core.ModeSystemProxy, core.ModeTUN} {
		e := b.modeCache[m]
		e.checkedAt = time.Time{}
		b.modeCache[m] = e
		b.startModeRefreshLocked(m)
	}
	b.modeMu.Unlock()
}

// GetSettings returns a snapshot of the persisted application settings.
func (b *LiveBackend) GetSettings() settings.Settings {
	return b.settingsStore.Get()
}

// UpdateSettings atomically mutates and persists application settings.
func (b *LiveBackend) UpdateSettings(fn func(*settings.Settings) error) (settings.Settings, error) {
	updated, err := b.settingsStore.Update(fn)
	if err != nil {
		return updated, err
	}
	b.notifyAsyncUpdate()
	b.signalUpdateSchedule()
	return updated, nil
}

// SetAutostart updates the OS login autostart entry and persists the flag in settings.
func (b *LiveBackend) SetAutostart(enabled bool) error {
	setFn := b.opts.SetAutostartFn
	if setFn == nil {
		setFn = platform.SetAutostart
	}
	exePath, _ := resolveExePath(b.opts.ExecutablePath)
	err := setFn(platform.AutostartOptions{
		AppID:    "protom",
		Name:     "protoM",
		ExecPath: exePath,
		Args:     []string{"-minimized"},
		Comment:  "protoM VPN client",
	}, enabled)
	if err != nil {
		return err
	}
	_, uerr := b.settingsStore.Update(func(s *settings.Settings) error {
		s.Autostart = enabled
		return nil
	})
	if uerr != nil {
		return uerr
	}
	b.notifyAsyncUpdate()
	return nil
}

func settingsToCoreSplitTunnel(s settings.SplitTunnelSettings) core.SplitTunnelConfig {
	mode := strings.ToLower(strings.TrimSpace(s.Mode))
	switch mode {
	case "", settings.SplitTunnelDisabled, settings.SplitTunnelOff:
		mode = string(core.SplitTunnelDisabled)
	case settings.SplitTunnelExclude, settings.SplitTunnelBypass:
		mode = string(core.SplitTunnelExclude)
	case settings.SplitTunnelInclude, settings.SplitTunnelOnly:
		mode = string(core.SplitTunnelInclude)
	}
	return core.SplitTunnelConfig{
		Mode:    core.SplitTunnelMode(mode),
		Domains: slices.Clone(s.Domains),
		CIDRs:   slices.Clone(s.CIDRs),
		Apps:    slices.Clone(s.Apps),
	}
}

// SetSplitTunnel validates and persists split-tunnel rules.
func (b *LiveBackend) SetSplitTunnel(cfg settings.SplitTunnelSettings) error {
	coreCfg := settingsToCoreSplitTunnel(cfg)
	if err := core.ValidateSplitTunnel(coreCfg); err != nil {
		return err
	}
	_, err := b.settingsStore.Update(func(s *settings.Settings) error {
		s.SplitTunnel = settings.SplitTunnelSettings{
			Mode:    string(coreCfg.NormalizedMode()),
			Domains: slices.Clone(cfg.Domains),
			CIDRs:   slices.Clone(cfg.CIDRs),
			Apps:    slices.Clone(cfg.Apps),
		}
		return nil
	})
	if err != nil {
		b.logs.AddError("split-tunnel", "save split tunneling failed", err)
		return err
	}
	b.logs.Addf(logbuf.LevelInfo, "split-tunnel", "updated mode=%s domains=%d cidrs=%d", coreCfg.NormalizedMode(), len(cfg.Domains), len(cfg.CIDRs))
	b.notifyAsyncUpdate()
	return nil
}

var (
	defaultRootKillSwitchStateDir = platform.DefaultRootKillSwitchStateDir
	recoverKillSwitchFn           = platform.RecoverIncompleteKillSwitch
)

func recoverKillSwitchForStateDir(stateDir string, memoryOnly bool) {
	if rootKSDir := defaultRootKillSwitchStateDir(); rootKSDir != "" {
		_ = recoverKillSwitchFn(rootKSDir)
		return
	}
	if !memoryOnly && stateDir != "" {
		_ = recoverKillSwitchFn(stateDir)
	}
}

func (b *LiveBackend) recoverAfterHelperGone() {
	recoverKillSwitchForStateDir(b.stateDir, b.opts.MemoryOnly)
	_ = recoverPlatformTunBypassRoutes()
	_ = recoverPlatformResolvConf()
}

// A helper can outlive a crashed GUI. Poll it off the render thread, including
// when the current settings no longer request a Kill Switch. Do not lose a
// known block on a transient IPC failure, but clear wedged state and run
// crash recovery if the helper socket itself is gone.
func (b *LiveBackend) refreshHelperKillSwitch() bool {
	if b.opts.OpenTun != nil || b.opts.KillSwitchHook != nil {
		return false
	}
	b.helperMu.Lock()
	defer b.helperMu.Unlock()
	ep, err := resolveHelperEndpoint(b.opts.HelperIPCPath)
	if err != nil || !isHelperAvailable(ep) {
		if b.helperKS.Load() != nil {
			b.helperKS.Store(nil)
			b.recoverAfterHelperGone()
			return true
		}
		return false
	}
	active, err := callHelperKillSwitchStatus(ep)
	if err != nil {
		if !isHelperAvailable(ep) && b.helperKS.Load() != nil {
			b.helperKS.Store(nil)
			b.recoverAfterHelperGone()
			return true
		}
		return false
	}
	old := b.helperKS.Load()
	if active {
		b.helperKS.Store(newHelperKillSwitchHook(ep))
	} else {
		b.helperKS.Store(nil)
	}
	return (old != nil) != active
}

// DisengageKillSwitch also handles a block inherited from a previous session.
func (b *LiveBackend) DisengageKillSwitch() error {
	// Ensure we did not miss a live helper Kill Switch before checking helperKS.
	if b.helperKS.Load() == nil {
		b.refreshHelperKillSwitch()
	}
	b.helperMu.Lock()
	err := b.engine.DisengageKillSwitch()
	if remote := b.helperKS.Load(); err == nil && remote != nil {
		if derr := remote.Disengage(); derr != nil {
			ep, rerr := resolveHelperEndpoint(b.opts.HelperIPCPath)
			if rerr != nil || !isHelperAvailable(ep) {
				b.helperKS.Store(nil)
				b.recoverAfterHelperGone()
			} else {
				err = derr
			}
		} else {
			b.helperKS.Store(nil)
		}
	}
	b.helperMu.Unlock()
	if err == nil && b.localKillSwitch.Active() {
		err = b.localKillSwitch.Disengage()
	}
	if err != nil {
		b.logs.AddError("killswitch", "disengage failed", err)
	} else {
		b.logs.Add(logbuf.LevelInfo, "killswitch", "Kill Switch disengaged by user")
	}
	b.notifyAsyncUpdate()
	return err
}

func newSubscriptionID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("sub-%d", time.Now().UTC().UnixNano())
	}
	return "sub-" + hex.EncodeToString(raw[:])
}

// ListSubscriptions returns all configured profile subscriptions.
func (b *LiveBackend) ListSubscriptions() []settings.SubscriptionMeta {
	return slices.Clone(b.settingsStore.Get().Subscriptions)
}

// AddSubscription validates rawURL, fetches and imports its profiles, and
// persists the subscription metadata in settings.Store.
func (b *LiveBackend) AddSubscription(name, rawURL string, autoUpdate bool, intervalHours int) (settings.SubscriptionMeta, subscriptions.SyncResult, error) {
	if _, err := subscriptions.ValidateURL(rawURL); err != nil {
		return settings.SubscriptionMeta{}, subscriptions.SyncResult{}, err
	}

	b.mu.Lock()
	if b.store == nil {
		st, err := profiles.OpenStore(profiles.StoreOptions{
			Dir:               b.stateDir,
			Backend:           b.opts.SecretBackend,
			AllowInMemoryOnly: false,
		})
		if err != nil {
			if errors.Is(err, profiles.ErrSecretStoreUnavailable) {
				b.secureUnavailable = true
				b.mu.Unlock()
				return settings.SubscriptionMeta{}, subscriptions.SyncResult{}, ErrStorageUnavailablePrompt
			}
			b.mu.Unlock()
			return settings.SubscriptionMeta{}, subscriptions.SyncResult{}, err
		}
		b.store = st
		b.secureUnavailable = false
		b.warmProfileCacheLocked()
		b.ensureSchedulerLocked()
	}
	store := b.store
	fetcher := b.opts.SubscriptionFetcher
	b.mu.Unlock()

	if intervalHours <= 0 {
		intervalHours = subscriptions.DefaultIntervalHours
	}
	meta := settings.SubscriptionMeta{
		ID:            newSubscriptionID(),
		Name:          strings.TrimSpace(name),
		URL:           strings.TrimSpace(rawURL),
		AutoUpdate:    autoUpdate,
		IntervalHours: intervalHours,
	}

	sctx, cancel := context.WithTimeout(b.bgCtx, defaultSubSyncTimeout)
	defer cancel()

	res, updated, err := subscriptions.SyncSubscription(sctx, store, meta, fetcher)
	if err != nil {
		b.logs.AddError("subscription", "add subscription sync failed", err)
		return settings.SubscriptionMeta{}, subscriptions.SyncResult{}, err
	}
	if updated.LastUpdated.IsZero() {
		updated.LastUpdated = time.Now().UTC()
	}

	if _, uerr := b.settingsStore.Update(func(s *settings.Settings) error {
		s.Subscriptions = append(s.Subscriptions, updated)
		return nil
	}); uerr != nil {
		return settings.SubscriptionMeta{}, res, uerr
	}

	b.mu.Lock()
	b.warmProfileCacheLocked()
	b.ensureSchedulerLocked()
	b.mu.Unlock()
	b.logs.Addf(logbuf.LevelInfo, "subscription", "added %q (profiles=%d)", updated.Name, res.Total)
	b.notifyAsyncUpdate()
	return updated, res, nil
}

// UpdateSubscription immediately syncs the subscription identified by id.
func (b *LiveBackend) UpdateSubscription(id string) (subscriptions.SyncResult, error) {
	b.mu.Lock()
	b.ensureSchedulerLocked()
	sched := b.scheduler
	b.mu.Unlock()

	if sched == nil {
		return subscriptions.SyncResult{}, ErrStorageUnavailablePrompt
	}
	sctx, cancel := context.WithTimeout(b.bgCtx, defaultSubSyncTimeout)
	defer cancel()

	res, _, err := sched.TriggerNow(sctx, strings.TrimSpace(id))
	b.mu.Lock()
	b.warmProfileCacheLocked()
	b.mu.Unlock()
	b.notifyAsyncUpdate()
	return res, err
}

// UpdateAllSubscriptions immediately syncs all configured subscriptions.
func (b *LiveBackend) UpdateAllSubscriptions() error {
	b.mu.Lock()
	b.ensureSchedulerLocked()
	sched := b.scheduler
	b.mu.Unlock()

	if sched == nil {
		if len(b.settingsStore.Get().Subscriptions) == 0 {
			return nil
		}
		return ErrStorageUnavailablePrompt
	}
	sctx, cancel := context.WithTimeout(b.bgCtx, defaultSubSyncTimeout)
	defer cancel()

	_, _, err := sched.TriggerNow(sctx, "")
	b.mu.Lock()
	b.warmProfileCacheLocked()
	b.mu.Unlock()
	b.notifyAsyncUpdate()
	return err
}

// RemoveSubscription deletes a subscription from settings and optionally deletes
// all profiles imported from that subscription.
func (b *LiveBackend) RemoveSubscription(id string, deleteProfiles bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return subscriptions.ErrSubscriptionNotFound
	}

	b.mu.Lock()
	sched := b.scheduler
	b.mu.Unlock()

	var removeErr error
	if sched != nil {
		removeErr = sched.RemoveSubscription(id, deleteProfiles, func(profileID string) {
			b.mu.Lock()
			delete(b.extraCache, profileID)
			b.mu.Unlock()
		})
	} else {
		found := false
		_, err := b.settingsStore.Update(func(s *settings.Settings) error {
			next := make([]settings.SubscriptionMeta, 0, len(s.Subscriptions))
			for _, sub := range s.Subscriptions {
				if sub.ID == id {
					found = true
					continue
				}
				next = append(next, sub)
			}
			if !found {
				return fmt.Errorf("%w: %q", subscriptions.ErrSubscriptionNotFound, id)
			}
			s.Subscriptions = next
			return nil
		})
		if err != nil {
			return err
		}
		if deleteProfiles {
			var delErrs []error
			b.mu.Lock()
			if b.store != nil {
				for _, m := range b.store.List() {
					if m.SubscriptionID == id {
						if derr := b.store.Delete(m.ID); derr != nil && !errors.Is(derr, profiles.ErrProfileNotFound) {
							delErrs = append(delErrs, fmt.Errorf("delete profile %s: %w", m.ID, derr))
						} else {
							delete(b.extraCache, m.ID)
						}
					}
				}
			}
			b.mu.Unlock()
			removeErr = errors.Join(delErrs...)
		}
	}

	b.mu.Lock()
	b.warmProfileCacheLocked()
	b.mu.Unlock()
	b.notifyAsyncUpdate()
	return removeErr
}

func (b *LiveBackend) updateChecker() *updater.Checker {
	if b.opts.UpdateChecker != nil {
		return b.opts.UpdateChecker
	}
	cfg := b.settingsStore.Get()
	c := updater.NewChecker(cfg.UpdateRepo, cfg.UpdateEndpoint, nil)
	c.AssetKind = "gui"
	return c
}

// LatestUpdate returns the most recent cached release info from background or
// manual update checks without blocking.
func (b *LiveBackend) LatestUpdate() *updater.ReleaseInfo {
	b.updateMu.RLock()
	defer b.updateMu.RUnlock()
	if b.latestUpdate == nil {
		return nil
	}
	cp := *b.latestUpdate
	return &cp
}

// CheckForUpdate queries the configured release manifest for a newer version.
func (b *LiveBackend) CheckForUpdate(ctx context.Context) (*updater.ReleaseInfo, error) {
	if ctx == nil {
		ctx = b.bgCtx
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Coalesce concurrent checks: a manual click and the background scheduler
	// share one in-flight request instead of issuing duplicate network calls.
	b.updateCheckMu.Lock()
	if flight := b.updateCheckFlight; flight != nil {
		b.updateCheckMu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				return nil, flight.err
			}
			if flight.info == nil {
				return nil, nil
			}
			cp := *flight.info
			return &cp, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	flight := &updateCheckFlight{done: make(chan struct{})}
	b.updateCheckFlight = flight
	b.updateCheckMu.Unlock()

	info, err := b.performCheckForUpdate(ctx)
	flight.info, flight.err = info, err
	b.updateCheckMu.Lock()
	if b.updateCheckFlight == flight {
		b.updateCheckFlight = nil
	}
	b.updateCheckMu.Unlock()
	close(flight.done)
	return info, err
}

func (b *LiveBackend) performCheckForUpdate(ctx context.Context) (*updater.ReleaseInfo, error) {
	checker := b.updateChecker()
	info, err := checker.Check(ctx, b.currentVersion())
	if err != nil {
		return nil, err
	}

	_, _ = b.settingsStore.Update(func(s *settings.Settings) error {
		s.LastUpdateCheck = time.Now().UTC()
		return nil
	})

	b.updateMu.Lock()
	if info != nil && info.UpdateAvailable {
		cp := *info
		b.latestUpdate = &cp
	} else {
		b.latestUpdate = nil
	}
	b.updateMu.Unlock()

	b.signalUpdateSchedule()
	b.notifyAsyncUpdate()
	return info, nil
}

// DownloadAndApplyUpdate downloads, verifies SHA-256 checksums, and atomically
// stages/applies the update binary over the current desktop executable.
func (b *LiveBackend) DownloadAndApplyUpdate(ctx context.Context, info *updater.ReleaseInfo, onProgress func(downloaded, total int64)) (string, error) {
	if info == nil {
		return "", errors.New("updater: release info is required")
	}
	if ctx == nil {
		ctx = b.bgCtx
	}
	destDir := filepath.Join(b.stateDir, "updates")
	if b.opts.MemoryOnly {
		tmpDir, err := os.MkdirTemp("", "protom-upd-*")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmpDir)
		destDir = tmpDir
	}

	checker := b.updateChecker()
	stagedPath, err := checker.DownloadAndVerify(ctx, info, destDir, onProgress)
	if err != nil {
		return "", err
	}
	exePath, err := resolveExePath(b.opts.ExecutablePath)
	if err != nil {
		return "", err
	}
	if err := updater.ApplyDesktopBinary(stagedPath, exePath); err != nil {
		return "", err
	}
	return exePath, nil
}

type guiProxyHook struct {
	b *LiveBackend
}

func (h *guiProxyHook) Apply(_ context.Context, httpAddr, socksAddr string) error {
	st, err := platform.ManualProxyState(httpAddr, socksAddr, platform.DefaultProxyBypass)
	if err != nil {
		return err
	}
	return h.b.proxyMgr.Apply(st)
}

func (h *guiProxyHook) Restore(_ context.Context) error {
	err := h.b.proxyMgr.Restore()
	if errors.Is(err, platform.ErrProxyConflict) {
		err = nil
	}
	h.b.mu.Lock()
	if err != nil {
		h.b.restorePending = true
	} else {
		h.b.restorePending = false
	}
	h.b.mu.Unlock()
	return err
}

type guiTunHook struct {
	opts      LiveBackendOptions
	addrCache *serverAddrCache
	ksHook    core.KillSwitchHook
	mtu       int
}

type guiManagedTunSession struct {
	core.TunSession
	cancelWatch context.CancelFunc
	watchDone   chan struct{}
	addrCache   *serverAddrCache
	closeOnce   sync.Once
	closeErr    error
}

func (s *guiManagedTunSession) Close() error {
	s.closeOnce.Do(func() {
		if s.cancelWatch != nil {
			s.cancelWatch()
		}
		if s.watchDone != nil {
			<-s.watchDone
		}
		if s.addrCache != nil {
			s.addrCache.SetBypassDetailsUpdater(nil)
			s.addrCache.SetBypassUpdater(nil)
			s.addrCache.SetTunActive(false)
		}
		s.closeErr = s.TunSession.Close()
	})
	return s.closeErr
}

type guiCountingTun struct {
	platform.TunDevice
	onPayload func(tx, rx int64)
}

func (d *guiCountingTun) ReadPacket(buf []byte) (int, error) {
	n, err := d.TunDevice.ReadPacket(buf)
	if n > 0 && d.onPayload != nil {
		d.onPayload(int64(n), 0)
	}
	return n, err
}

func (d *guiCountingTun) WritePacket(pkt []byte) (int, error) {
	n, err := d.TunDevice.WritePacket(pkt)
	if n > 0 && d.onPayload != nil {
		d.onPayload(0, int64(n))
	}
	return n, err
}

type guiObservingDialer struct {
	bal   *balance.Balancer
	onErr func(error)
}

func (d *guiObservingDialer) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	st, err := d.bal.Open(a, first)
	if err != nil && d.onErr != nil {
		d.onErr(err)
	}
	return st, err
}

func (d *guiObservingDialer) DialUDP(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
	dg, err := d.bal.DialUDP(recv)
	if err != nil && d.onErr != nil {
		d.onErr(err)
	}
	return dg, err
}

func (h *guiTunHook) Start(ctx context.Context, req core.TunStartRequest) (core.TunSession, error) {
	if err := tunnel.ValidateTunnelPolicyWithOptions(req.Config, req.Servers, tunnel.TunnelPolicyOptions{
		Router:            req.Router,
		SplitTunnel:       req.SplitTunnel,
		DisableDNSHijack:  !req.HijackDNS,
		AppSplitSupported: platform.PerAppSplitSupport().Supported,
	}); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg := platform.DefaultTunConfig()
	if h.opts.TunName != "" {
		cfg.Name = h.opts.TunName
	}
	if h.opts.TunCIDR != "" {
		cfg.IPv4CIDR = h.opts.TunCIDR
	}
	if h.mtu > 0 {
		cfg.MTU = h.mtu
	}
	dnsAddr, err := netip.ParseAddr(strings.TrimSpace(h.opts.TunDNS))
	if err != nil {
		return nil, err
	}
	cfg.DNSServers = []string{dnsAddr.String()}
	if h.addrCache != nil {
		cfg.BypassIPs = h.addrCache.BypassIPs()
		cfg.BypassEndpoints = h.addrCache.BypassEndpoints()
	}
	bypassCIDRs, err := req.SplitTunnel.ExcludePrefixes()
	if err != nil {
		return nil, err
	}
	cfg.BypassCIDRs = bypassCIDRs
	cfg.AllowDirectBypass = req.SplitTunnel.Mode == core.SplitTunnelInclude ||
		(req.SplitTunnel.Mode == core.SplitTunnelExclude && len(req.SplitTunnel.Domains) > 0) ||
		routerNeedsDirectBypass(req.Router)
	if dllPath, rerr := platform.ResolveWintunDLLPath(h.opts.WintunDLLDir); rerr == nil {
		cfg.WintunDLLDir = dllPath
	} else {
		cfg.WintunDLLDir = strings.TrimSpace(h.opts.WintunDLLDir)
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	useHelper := false
	helperEP := ""
	switch {
	case h.opts.OpenTun != nil:
	case strings.TrimSpace(h.opts.HelperIPCPath) != "":
		useHelper = true
		helperEP = strings.TrimSpace(h.opts.HelperIPCPath)
	default:
		if defaultEP, derr := desktopshared.ResolveHelperEndpoint(""); derr == nil && isHelperAvailable(defaultEP) {
			useHelper = true
			helperEP = defaultEP
		}
	}
	if !useHelper {
		if err := platform.PreflightTun(cfg); err != nil {
			return nil, err
		}
	}
	var dev platform.TunDevice
	var hostIPs map[string][]string
	if h.addrCache != nil {
		hostIPs = h.addrCache.FreshHostIPMap()
	}
	helperOpts := helperTunOptions{KillSwitch: req.KillSwitch, HostIPs: hostIPs}
	switch {
	case h.opts.OpenTun != nil:
		dev, err = h.opts.OpenTun(cfg)
	case useHelper:
		dev, err = openTunViaHelperWithOptions(ctx, helperEP, cfg, helperOpts)
	default:
		dev, err = desktopshared.OpenStandaloneTun(cfg)
	}
	if err != nil {
		return nil, err
	}
	if h.addrCache != nil {
		h.addrCache.SetTunActive(true)
		var tunUpd func([]netip.Addr, []platform.BypassEndpoint, map[string][]string) error
		isHelperDev := false
		if updEp, ok := dev.(interface {
			UpdateBypassEndpoints([]netip.Addr, []platform.BypassEndpoint, map[string][]string) error
		}); ok {
			isHelperDev = true
			tunUpd = updEp.UpdateBypassEndpoints
		} else if updEp2, ok := dev.(interface {
			UpdateBypassEndpoints([]netip.Addr, []platform.BypassEndpoint) error
		}); ok {
			tunUpd = func(ips []netip.Addr, endpoints []platform.BypassEndpoint, _ map[string][]string) error {
				return updEp2.UpdateBypassEndpoints(ips, endpoints)
			}
		} else if upd, ok := dev.(bypassRouteUpdater); ok {
			tunUpd = func(ips []netip.Addr, _ []platform.BypassEndpoint, _ map[string][]string) error {
				return upd.UpdateBypassIPs(ips)
			}
		}
		var ksUpd func([]netip.Addr) error
		if !isHelperDev {
			if upd, ok := h.ksHook.(bypassRouteUpdater); ok {
				ksUpd = upd.UpdateBypassIPs
			}
		}
		if tunUpd != nil || ksUpd != nil {
			h.addrCache.SetBypassDetailsUpdater(func(ips []netip.Addr, endpoints []platform.BypassEndpoint, freshHostIPs map[string][]string) error {
				var firstErr error
				if tunUpd != nil {
					if err := tunUpd(ips, endpoints, freshHostIPs); err != nil {
						firstErr = err
					}
				}
				if ksUpd != nil {
					if err := ksUpd(ips); err != nil && firstErr == nil {
						firstErr = err
					}
				}
				return firstErr
			})
		}
	}
	directTCP, directUDP := desktopshared.ResolveDirectDialers(dev, req.DirectDial, req.DirectUDP)
	st, err := tunnel.New(
		&guiCountingTun{TunDevice: dev, onPayload: req.OnPayload},
		&guiObservingDialer{bal: req.Balancer, onErr: req.OnServerErr},
		tunnel.Config{
			MTU:                 dev.MTU(),
			BlockQUIC:           req.Config.QUICBlocked(),
			IPv6Policy:          h.opts.IPv6Policy,
			DNSAddr:             dnsAddr,
			UpstreamDNS:         "1.1.1.1:53",
			HijackDNS:           req.HijackDNS,
			SniffDomain:         true,
			SplitMatcher:        req.SplitMatcher,
			Router:              req.Router,
			Connections:         req.Connections,
			ProcessResolver:     req.ProcessResolver,
			OpenServer:          req.OpenServer,
			OpenBalanced:        req.OpenBalanced,
			DialUDPServer:       req.DialUDPServer,
			DialUDPBalanced:     req.DialUDPBalanced,
			ResolveStreamServer: req.ResolveStreamServer,
			LastUDPServer:       req.LastUDPServer,
			OnRouteError:        req.OnServerErr,
			DirectDial:          directTCP,
			DirectUDP:           directUDP,
			OnFatal:             req.OnFatal,
		},
	)
	if err != nil {
		if h.addrCache != nil {
			h.addrCache.SetBypassDetailsUpdater(nil)
			h.addrCache.SetBypassUpdater(nil)
			h.addrCache.SetTunActive(false)
		}
		_ = dev.Close()
		return nil, err
	}
	watchCtx, watchCancel := context.WithCancel(context.Background())
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		if h.addrCache == nil {
			return
		}
		watchNetworkChanges(watchCtx, dev.Name(), 3*time.Second, func(rctx context.Context) {
			_ = h.addrCache.Refresh(rctx)
		})
	}()
	return &guiManagedTunSession{
		TunSession:  st,
		cancelWatch: watchCancel,
		watchDone:   watchDone,
		addrCache:   h.addrCache,
	}, nil
}

func (b *LiveBackend) RefreshNetwork(ctx context.Context) error {
	b.mu.Lock()
	cache := b.addrCache
	b.mu.Unlock()
	if cache == nil {
		return nil
	}
	return cache.Refresh(ctx)
}

func (b *LiveBackend) selectKillSwitchHook(opts LiveBackendOptions) core.KillSwitchHook {
	if opts.KillSwitchHook != nil {
		return opts.KillSwitchHook
	}
	if opts.OpenTun == nil {
		if ep := strings.TrimSpace(opts.HelperIPCPath); ep != "" {
			return newHelperKillSwitchHook(ep)
		}
		if defaultEP, derr := desktopshared.ResolveHelperEndpoint(""); derr == nil && isHelperAvailable(defaultEP) {
			return newHelperKillSwitchHook(defaultEP)
		}
	}
	return b.localKillSwitch
}

func (b *LiveBackend) StartSession(ctx context.Context, profileID string, mode core.Mode) (uint64, error) {
	b.mu.Lock()
	if b.starting {
		b.mu.Unlock()
		return 0, core.ErrBusy
	}
	if snap := b.engine.Snapshot(); snap.State == core.StateStarting || snap.State == core.StateRunning || snap.State == core.StateStopping {
		b.mu.Unlock()
		return 0, core.ErrBusy
	}
	b.starting = true
	st := b.store
	opts := b.opts
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.starting = false
		b.mu.Unlock()
	}()

	if st == nil {
		return 0, profiles.ErrProfileNotFound
	}
	loaded, err := st.Load(profileID)
	if err != nil {
		b.logs.AddError("session", "load profile failed", err)
		return 0, err
	}

	b.mu.Lock()
	b.cacheConfigLocked(loaded.Meta.ID, loaded.Config)
	b.mu.Unlock()

	curSettings := b.settingsStore.Get()
	splitCfg := settingsToCoreSplitTunnel(curSettings.SplitTunnel)
	if mode != core.ModeTUN {
		b.refreshHelperKillSwitch()
		if b.helperKS.Load() != nil {
			err := errors.New("Kill Switch is active from a previous TUN session; reconnect in TUN mode or disengage Kill Switch first")
			b.logs.AddError("session", "start failed", err)
			return 0, err
		}
	}
	if mode == core.ModeTUN && opts.OpenTun == nil {
		ep, err := desktopshared.EnsureTunHelper(ctx, opts.HelperIPCPath)
		if err != nil {
			herr := fmt.Errorf("prepare TUN helper: %w", err)
			if errors.Is(err, desktopshared.ErrElevationCancelled) {
				b.logs.Add(logbuf.LevelInfo, "session", "TUN elevation prompt cancelled by user")
			} else {
				b.logs.AddError("session", "start failed", herr)
			}
			b.InvalidateModeCache()
			return 0, herr
		}
		opts.HelperIPCPath = ep
	}
	var ksHook core.KillSwitchHook
	if curSettings.KillSwitch {
		ksHook = b.selectKillSwitchHook(opts)
	}

	var hooks core.SocketHooks
	var tunHook core.TunHook
	var addrCache *serverAddrCache
	if mode == core.ModeTUN {
		addrCache = newServerAddrCache(loaded.Servers, opts.ResolveHost)
		addrCache.SetFallbackLookup(desktopshared.BuildFallbackHostLookup(b.stateDir, opts.MemoryOnly, opts.HelperIPCPath))
		if _, err := addrCache.PrimeAndValidate(ctx); err != nil {
			b.logs.AddError("session", "start failed", err)
			return 0, err
		}
		if !opts.MemoryOnly && b.stateDir != "" {
			if fresh := addrCache.FreshHostIPMap(); len(fresh) > 0 {
				_ = desktopshared.SavePersistedHostCache(b.stateDir, fresh, desktopshared.DefaultHostCacheTTL, time.Now().UTC())
			}
		}
		hooks.ResolveIP = addrCache.Resolve
		hooks.ResolveIPs = addrCache.ResolveAll
		hooks.OnServerUDPPorts = addrCache.RecordServerUDPPorts
		tunHook = &guiTunHook{opts: opts, addrCache: addrCache, ksHook: ksHook, mtu: curSettings.EffectiveDesktopTunMTU()}
	}

	b.mu.Lock()
	prevAddrCache := b.addrCache
	b.addrCache = addrCache
	b.mu.Unlock()

	b.logs.Addf(logbuf.LevelInfo, "session", "starting %s session for profile %q (kill_switch=%t)", mode, loaded.Meta.Name, curSettings.KillSwitch)

	routingCfg := b.buildCoreRoutingConfig(loaded.Meta, splitCfg)

	sid, err := b.engine.Start(ctx, core.StartRequest{
		Mode:                mode,
		ProfileID:           loaded.Meta.ID,
		ProfileName:         loaded.Meta.Name,
		Config:              loaded.Config,
		SkipLocalListeners:  mode == core.ModeTUN,
		AllowExternalListen: loaded.Meta.ModeDefaults.AllowExternalListen,
		Hooks:               hooks,
		SystemProxy:         &guiProxyHook{b: b},
		TunHook:             tunHook,
		SplitTunnel:         splitCfg,
		Routing:             routingCfg,
		ProcessResolver:     resolveDesktopSocketProcess,
		KillSwitch:          curSettings.KillSwitch,
		KillSwitchHook:      ksHook,
	})
	if err != nil {
		b.mu.Lock()
		if b.addrCache == addrCache {
			b.addrCache = prevAddrCache
		}
		b.mu.Unlock()
		b.logs.AddError("session", "start failed", err)
		return 0, err
	}
	b.throughput.Reset()
	if mode == core.ModeTUN {
		// tun.up has already installed the new routes and released the old block.
		b.helperMu.Lock()
		b.helperKS.Store(nil)
		b.helperMu.Unlock()
	}
	b.throughput.Record(time.Now().UTC(), 0, 0)
	b.notifyAsyncUpdate()
	return sid, nil
}

func (b *LiveBackend) stopEngineSession(ctx context.Context) error {
	err := b.engine.Stop(ctx)
	b.mu.Lock()
	b.addrCache = nil

	var re *core.RestoreError
	if errors.As(err, &re) && re.RecoveryPending {
		b.restorePending = true
	}
	b.mu.Unlock()
	return err
}

func (b *LiveBackend) StopSession(ctx context.Context) error {
	// Never disengage an inherited surviving helper Kill Switch when StopSession
	// is called on an idle backend (e.g. windowHost.quit / restart on window
	// close). Explicit release goes through DisengageKillSwitch().
	err := b.stopEngineSession(ctx)
	if err != nil {
		b.logs.AddError("session", "stop completed with warning", err)
	} else {
		b.logs.Add(logbuf.LevelInfo, "session", "session stopped")
	}
	return err
}

func (b *LiveBackend) Snapshot() core.Snapshot {
	snap := b.engine.Snapshot()
	snap.KillSwitchActive = snap.KillSwitchActive || b.helperKS.Load() != nil
	return snap
}

func (b *LiveBackend) Subscribe() (<-chan core.Event, func()) {
	return b.engine.Subscribe()
}

func (b *LiveBackend) ProbeServer(ctx context.Context, profileID string, serverIndex int) (core.ProbeResult, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return core.ProbeResult{}, profiles.ErrProfileNotFound
	}
	loaded, err := st.Load(profileID)
	if err != nil {
		return core.ProbeResult{}, err
	}
	res, err := b.engine.Probe(ctx, loaded.Config, serverIndex, core.SocketHooks{})
	if err != nil {
		b.logs.AddError("probe", fmt.Sprintf("server #%d probe failed", serverIndex+1), err)
	} else if res.Reachable {
		b.logs.Addf(logbuf.LevelInfo, "probe", "server %q reachable (%d ms)", res.ServerName, res.LatencyMs)
	} else {
		b.logs.Addf(logbuf.LevelWarn, "probe", "server %q unreachable: %s", res.ServerName, res.Error)
	}
	return res, err
}

func (b *LiveBackend) DiagnoseServer(ctx context.Context, profileID string, serverIndex int, onStep func(step, total int, label string)) (core.DiagnoseResult, error) {
	return b.DiagnoseServerStream(ctx, profileID, serverIndex, onStep, nil)
}

// DiagnoseServerStream is DiagnoseServer with an additional callback receiving
// each sanitized report line for the readable desktop stage journal.
func (b *LiveBackend) DiagnoseServerStream(ctx context.Context, profileID string, serverIndex int, onStep func(step, total int, label string), onLine func(line string)) (core.DiagnoseResult, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return core.DiagnoseResult{}, profiles.ErrProfileNotFound
	}
	loaded, err := st.Load(profileID)
	if err != nil {
		return core.DiagnoseResult{}, err
	}
	b.logs.Addf(logbuf.LevelInfo, "diag", "starting full diagnose for profile %q server #%d", loaded.Meta.Name, serverIndex+1)
	if onStep != nil {
		onStep(1, 4, "handshake")
	}
	stepFn := makeDiagnoseProgress(onStep)
	progress := func(line string) {
		if onLine != nil && !strings.HasPrefix(strings.TrimSpace(line), "==") {
			onLine(line)
		}
		stepFn(line)
	}
	res, err := b.engine.Diagnose(ctx, loaded.Config, serverIndex, core.SocketHooks{}, progress)
	if onStep != nil && ctx.Err() == nil {
		onStep(4, 4, "complete")
	}
	if err != nil {
		b.logs.AddError("diag", "full diagnose failed", err)
	} else if res.Connected {
		b.logs.Addf(logbuf.LevelInfo, "diag", "full diagnose complete for %q (handshake=%d ms throughput=%.2f MiB/s)", res.ServerName, res.HandshakeMs, res.Throughput)
	} else {
		b.logs.Addf(logbuf.LevelWarn, "diag", "full diagnose did not connect to %q: %s", res.ServerName, res.Error)
	}
	return res, err
}

// makeDiagnoseProgress maps full-diagnose report lines to monotonic UI steps.
// Only the report's own line prefixes advance progress, so server names and
// error text cannot move the indicator.
func makeDiagnoseProgress(onStep func(step, total int, label string)) func(string) {
	stepIdx := 1
	advance := func(step int, label string) {
		if onStep == nil || step <= stepIdx {
			return
		}
		stepIdx = step
		onStep(step, 4, label)
	}
	return func(line string) {
		switch {
		case strings.HasPrefix(line, "connect: ok"):
			advance(2, "handshake")
		case strings.HasPrefix(line, "download ") || strings.HasPrefix(line, "upload "):
			advance(3, "transfer")
		case strings.HasPrefix(line, "udp:"):
			advance(4, "udp")
		}
	}
}

func (b *LiveBackend) Close() error {
	b.closeOnce.Do(func() {
		b.bgCancel()

		b.mu.Lock()
		sched := b.scheduler
		b.scheduler = nil
		b.mu.Unlock()
		if sched != nil {
			_ = sched.Close()
		}

		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Stop any engine session owned by this process without disengaging a
		// surviving helper Kill Switch block from a previous crashed session.
		b.closeErr = b.stopEngineSession(sctx)

		b.bgWG.Wait()
	})
	return b.closeErr
}
