// Package mobile provides a narrow, gobind-safe Go facade over protoM's core
// engine, profile store, and userspace TUN stack for Android (via gomobile bind).
//
// Exported signatures strictly use gobind-supported primitive types (string,
// int32, int64, bool, []byte, error) and simple interfaces so Kotlin owns Android
// VpnService/Keystore lifecycle while Go owns packet processing and protocol state.
package mobile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
	"github.com/dracula-q/protoM-client/internal/tunnel"
	"github.com/dracula-q/protoM-client/internal/updater"
)

const (
	// VersionString is the client library version reported in diagnostics/snapshots.
	VersionString = "1.0.0"

	// SchemaVersion is the JSON schema version for mobile events and snapshots.
	SchemaVersion = 1

	defaultAndroidMTU         = 1500
	defaultAndroidDNS         = "198.18.0.2"
	defaultUpstreamDNS        = "1.1.1.1:53"
	defaultNetworkMinInterval = 1500 * time.Millisecond
	defaultPowerMinInterval   = 1000 * time.Millisecond
	defaultStopTimeout        = 8 * time.Second
	defaultProbeTimeout       = 10 * time.Second
	defaultDiagnoseTimeout    = 45 * time.Second
	defaultSubSyncTimeout     = 30 * time.Second
	defaultSubSyncAllTimeout  = 60 * time.Second
	defaultUpdateCheckTimeout = 20 * time.Second
	defaultUpdateDLTimeout    = 10 * time.Minute
	defaultThroughputInterval = 1 * time.Second
)

// Version returns the protoM mobile library version string.
func Version() string {
	return VersionString
}

// PlatformBridge supplies Android VpnService socket protection and physical
// network DNS resolution callbacks to Go.
type PlatformBridge interface {
	// ProtectFD calls VpnService.protect(fd) BEFORE TCP connect or UDP send.
	// Returning false rejects and immediately closes the outbound socket.
	ProtectFD(fd int32) bool

	// BlockTraffic must install the blocking VPN synchronously before TUN teardown.
	BlockTraffic() bool

	// ResolveHost resolves a server/entry hostname over the active underlying
	// physical network, returning a single IP or comma-separated IP literals.
	// Returning an empty string or error cleanly falls back to default resolution.
	ResolveHost(host string) (string, error)
}

// SecretBridge bridges per-profile 32-byte encryption keys into Android Keystore.
type SecretBridge interface {
	Get(ref string) ([]byte, error)
	Set(ref string, data []byte) error
	Delete(ref string) error
	Persistent() bool
}

// EventListener receives versioned JSON lifecycle/health events on state changes.
// Schema: {"version":1,"session":42,"state":"running","server":"unknown","error":""}
type EventListener interface {
	OnEvent(eventJSON string)
}

// ProgressListener optionally receives sanitized progress lines during Diagnose.
type ProgressListener interface {
	OnProgress(step int32, total int32, label string)
}

type secretBridgeAdapter struct {
	bridge SecretBridge
}

func (a *secretBridgeAdapter) Get(ref string) ([]byte, error) {
	b, err := a.bridge.Get(ref)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, profiles.ErrSecretNotFound
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}

func (a *secretBridgeAdapter) Set(ref string, secret []byte) error {
	cp := make([]byte, len(secret))
	copy(cp, secret)
	defer clear(cp)
	return a.bridge.Set(ref, cp)
}

func (a *secretBridgeAdapter) Delete(ref string) error {
	return a.bridge.Delete(ref)
}

func (a *secretBridgeAdapter) Name() string {
	if a.bridge.Persistent() {
		return "keystore"
	}
	return "memory"
}

func (a *secretBridgeAdapter) Persistent() bool {
	return a.bridge.Persistent()
}

// mobileKillSwitchHook tracks fail-closed kill-switch state on mobile and
// satisfies core.KillSwitchHook so Engine engages it on unexpected failure
// and disengages it on intentional Stop / DisengageKillSwitch / reconnect.
type mobileKillSwitchHook struct {
	bridge    PlatformBridge
	mu        sync.RWMutex
	active    bool
	bypassIPs []netip.Addr
}

func (h *mobileKillSwitchHook) Engage(bypassIPs []netip.Addr) error {
	if h.bridge == nil || !h.bridge.BlockTraffic() {
		_ = h.Disengage()
		return errors.New("mobile: failed to establish blocking VPN interface")
	}
	h.mu.Lock()
	h.active = true
	h.bypassIPs = slices.Clone(bypassIPs)
	h.mu.Unlock()
	return nil
}

func (h *mobileKillSwitchHook) Disengage() error {
	h.mu.Lock()
	h.active = false
	h.bypassIPs = nil
	h.mu.Unlock()
	return nil
}

func (h *mobileKillSwitchHook) Active() bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.active
}

func (h *mobileKillSwitchHook) BypassIPs() []netip.Addr {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.Clone(h.bypassIPs)
}

// Controller is the single gobind-exported entry point owning protoM's profile
// store, settings store, subscription scheduler, core.Engine, active Android
// TUN session, and network/power-change handling.
type Controller struct {
	dataDir    string
	bridge     PlatformBridge
	listener   EventListener
	engine     *core.Engine
	ksHook     *mobileKillSwitchHook
	httpClient *http.Client
	logs       *logbuf.Ring
	throughput *logbuf.ThroughputHistory

	storeMu       sync.RWMutex
	store         *profiles.Store
	settingsStore *settings.Store
	scheduler     *subscriptions.Scheduler

	mu               sync.Mutex
	closed           bool
	activeSessionID  uint64
	nativeAppScope   bool
	nativeFilter     androidPackageFilter
	endedSessionID   uint64
	activeTracker    *socketTracker
	activeMTU        int32
	activeDNS        string
	activeIPv6       string
	lastNetChange    time.Time
	netMinInterval   time.Duration
	netChangeCount   int64
	lastPowerResume  time.Time
	powerMinInterval time.Duration
	powerResumeCount int64
	lastSnap         mobileSnapshot

	diagMu     sync.Mutex
	diagCancel context.CancelFunc
	diagGen    uint64

	unsubEvents    func()
	quitCh         chan struct{}
	eventDone      chan struct{}
	samplerDone    chan struct{}
	sampleInterval time.Duration
	closeOnce      sync.Once
}

// NewController initializes a Controller backed by dataDir and the supplied
// SecretBridge, PlatformBridge, and EventListener. If secrets is nil or not
// persistent, the controller explicitly starts in volatile memory-only mode
// (never writing plaintext secrets or settings to disk) and surfaces that state
// in SnapshotJSON.
func NewController(dataDir string, secrets SecretBridge, bridge PlatformBridge, listener EventListener) (*Controller, error) {
	store, err := openProfileStore(dataDir, secrets)
	if err != nil {
		return nil, errors.New(profiles.RedactError(err))
	}

	settingsStore, err := settings.Open(dataDir, store.InMemoryOnly())
	if err != nil {
		return nil, errors.New(profiles.RedactError(err))
	}

	eng := core.NewEngine()
	evCh, unsub := eng.Subscribe()

	c := &Controller{
		dataDir:          dataDir,
		bridge:           bridge,
		listener:         listener,
		engine:           eng,
		ksHook:           &mobileKillSwitchHook{bridge: bridge},
		logs:             logbuf.NewRing(logbuf.DefaultCapacity),
		throughput:       logbuf.NewThroughputHistory(3600),
		store:            store,
		settingsStore:    settingsStore,
		netMinInterval:   defaultNetworkMinInterval,
		powerMinInterval: defaultPowerMinInterval,
		unsubEvents:      unsub,
		quitCh:           make(chan struct{}),
		eventDone:        make(chan struct{}),
		samplerDone:      make(chan struct{}),
		sampleInterval:   defaultThroughputInterval,
	}
	c.logs.Addf(logbuf.LevelInfo, "mobile", "controller initialized (storage=%s memory_only=%t)", store.BackendName(), store.InMemoryOnly())

	sched, err := c.newSchedulerLocked(settingsStore, store)
	if err != nil {
		unsub()
		return nil, errors.New(profiles.RedactError(err))
	}
	c.scheduler = sched

	go c.forwardEvents(evCh)
	go c.sampleThroughputLoop()
	return c, nil
}

func (c *Controller) newSchedulerLocked(ss *settings.Store, ps *profiles.Store) (*subscriptions.Scheduler, error) {
	return subscriptions.NewScheduler(subscriptions.SchedulerOptions{
		Settings: ss,
		Profiles: ps,
		Fetcher:  subscriptions.NewFetcher(c.httpClient),
	})
}

func openProfileStore(dataDir string, secrets SecretBridge) (*profiles.Store, error) {
	var backend profiles.SecretBackend
	allowInMem := false
	memOnly := false
	if secrets == nil || !secrets.Persistent() {
		backend = profiles.NewMemorySecretBackend()
		allowInMem = true
		memOnly = true
	} else {
		backend = &secretBridgeAdapter{bridge: secrets}
	}
	return profiles.OpenStore(profiles.StoreOptions{
		Dir:               dataDir,
		Backend:           backend,
		AllowInMemoryOnly: allowInMem,
		MemoryOnly:        memOnly,
	})
}

// RebindSecrets switches the profile store to a new SecretBridge (for example,
// when retrying Android Keystore after a memory-only fallback). Profiles from
// the existing store are migrated while preserving their IDs and metadata; if
// opening or migration fails, the original store remains intact and accessible.
// Fails if a session is currently active.
func (c *Controller) RebindSecrets(secrets SecretBridge) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	snap := c.engine.Snapshot()
	if snap.State != core.StateIdle && snap.State != core.StateFailed {
		return errors.New("mobile: stop active VPN session before rebinding storage")
	}

	c.storeMu.Lock()
	defer c.storeMu.Unlock()

	store, err := openProfileStore(c.dataDir, secrets)
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	if c.store != nil {
		if err := store.MigrateFrom(c.store); err != nil {
			return errors.New(profiles.RedactError(err))
		}
	}

	newSettings, err := settings.Open(c.dataDir, store.InMemoryOnly())
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	if c.settingsStore != nil && c.settingsStore.MemoryOnly() && !newSettings.MemoryOnly() {
		prev := c.settingsStore.Get()
		_, _ = newSettings.Update(func(s *settings.Settings) error {
			if s.SelectedProfileID == "" && prev.SelectedProfileID != "" {
				s.SelectedProfileID = prev.SelectedProfileID
			}
			if prev.Autostart {
				s.Autostart = true
			}
			if prev.AutoConnect {
				s.AutoConnect = true
			}
			if prev.KillSwitch {
				s.KillSwitch = true
			}
			if prev.MTU != 0 {
				s.MTU = prev.MTU
			}
			if prev.Language != "" && prev.Language != settings.LangAuto {
				s.Language = prev.Language
			}
			if prev.Theme != "" && prev.Theme != settings.ThemeDark {
				s.Theme = prev.Theme
			}
			if prev.SplitTunnel.Mode != "" && prev.SplitTunnel.Mode != settings.SplitTunnelDisabled {
				s.SplitTunnel = prev.SplitTunnel.Clone()
			}
			if len(prev.Subscriptions) > 0 && len(s.Subscriptions) == 0 {
				s.Subscriptions = slices.Clone(prev.Subscriptions)
			}
			return nil
		})
	}

	newSched, err := c.newSchedulerLocked(newSettings, store)
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	oldSched := c.scheduler
	c.store = store
	c.settingsStore = newSettings
	c.scheduler = newSched
	if oldSched != nil {
		_ = oldSched.Close()
	}
	return nil
}

// InMemoryOnly reports whether profiles are currently kept in memory only.
func (c *Controller) InMemoryOnly() bool {
	if c == nil {
		return true
	}
	c.storeMu.RLock()
	defer c.storeMu.RUnlock()
	return c.store.InMemoryOnly()
}

// StorageMode returns the active storage backend name ("keystore" or "memory").
func (c *Controller) StorageMode() string {
	if c == nil {
		return "memory"
	}
	c.storeMu.RLock()
	defer c.storeMu.RUnlock()
	return c.store.BackendName()
}

type mobileEvent struct {
	Version          int    `json:"version"`
	Session          int64  `json:"session"`
	State            string `json:"state"`
	Server           string `json:"server"`
	Error            string `json:"error"`
	KillSwitchActive bool   `json:"kill_switch_active"`
	Notice           string `json:"notice,omitempty"`
}

func (c *Controller) forwardEvents(ch <-chan core.Event) {
	defer close(c.eventDone)
	for {
		select {
		case <-c.quitCh:
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			c.dispatchEvent(ev)
		}
	}
}

func (c *Controller) clearSessionTracker(sid uint64) {
	if sid == 0 {
		return
	}
	c.mu.Lock()
	if sid > c.endedSessionID {
		c.endedSessionID = sid
	}
	var tr *socketTracker
	if c.activeSessionID == sid {
		tr = c.activeTracker
		c.activeTracker = nil
		c.activeSessionID = 0
		c.nativeAppScope = false
		c.nativeFilter = androidPackageFilter{}
	}
	c.mu.Unlock()
	if tr != nil {
		tr.ResetAll()
	}
}

func (c *Controller) dispatchEvent(ev core.Event) {
	if ev.State == core.StateFailed || ev.State == core.StateIdle {
		c.clearSessionTracker(ev.SessionID)
	}
	if c.logs != nil {
		lvl := logbuf.LevelInfo
		if ev.State == core.StateFailed {
			lvl = logbuf.LevelError
		}
		if ev.Error != "" {
			c.logs.Addf(lvl, "engine", "session %d -> %s (%s)", ev.SessionID, ev.State, ev.Error)
		} else {
			c.logs.Addf(lvl, "engine", "session %d -> %s", ev.SessionID, ev.State)
		}
		if ev.KillSwitchActive {
			c.logs.Add(logbuf.LevelWarn, "killswitch", "Kill Switch engaged; traffic blocked")
		}
		if ev.Notice != "" {
			c.logs.Add(logbuf.LevelInfo, "engine", ev.Notice)
		}
	}
	if c.listener == nil {
		return
	}
	me := mobileEvent{
		Version:          SchemaVersion,
		Session:          int64(ev.SessionID),
		State:            string(ev.State),
		Server:           string(ev.ServerState),
		Error:            profiles.SanitizeText(ev.Error),
		KillSwitchActive: ev.KillSwitchActive || c.ksHook.Active(),
		Notice:           profiles.SanitizeText(ev.Notice),
	}
	b, err := json.Marshal(me)
	if err != nil {
		return
	}
	c.listener.OnEvent(string(b))
}

func mobileTrafficBytes(cnt core.Counters) (tx, rx int64) {
	tx, rx = cnt.PayloadTxBytes, cnt.PayloadRxBytes
	if tx == 0 && rx == 0 {
		tx = cnt.TransportTxBytes + cnt.DirectUDPTxBytes
		rx = cnt.TransportRxBytes + cnt.DirectUDPRxBytes
	}
	return tx, rx
}

func (c *Controller) sampleThroughputLoop() {
	defer close(c.samplerDone)
	interval := c.sampleInterval
	if interval <= 0 {
		interval = defaultThroughputInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.quitCh:
			return
		case now := <-ticker.C:
			snap := c.engine.Snapshot()
			if snap.State != core.StateRunning {
				continue
			}
			tx, rx := mobileTrafficBytes(snap.Counters)
			var srvCounters []logbuf.ServerCounters
			if len(snap.Servers) > 0 {
				srvCounters = make([]logbuf.ServerCounters, 0, len(snap.Servers))
				for _, srv := range snap.Servers {
					srvCounters = append(srvCounters, logbuf.ServerCounters{
						Name:          srv.Name,
						TxBytes:       srv.TransportTxBytes + srv.DirectUDPTxBytes,
						RxBytes:       srv.TransportRxBytes + srv.DirectUDPRxBytes,
						ActiveStreams: srv.ActiveStreams,
					})
				}
			}
			c.throughput.RecordDetailed(now, tx, rx, snap.Counters.ActiveStreams, srvCounters)
		}
	}
}

type mobileTrafficSample struct {
	TimestampMs   int64                           `json:"timestamp_ms"`
	TxBps         float64                         `json:"tx_bps"`
	RxBps         float64                         `json:"rx_bps"`
	ActiveStreams int                             `json:"active_streams,omitempty"`
	Servers       map[string]logbuf.ServerTraffic `json:"servers,omitempty"`
}

type mobileLogEntry struct {
	Seq       uint64 `json:"seq"`
	Time      string `json:"time"`
	Level     string `json:"level"`
	Component string `json:"component"`
	Message   string `json:"message"`
}

func formatMobileTrafficSamples(samples []logbuf.TrafficSample) []mobileTrafficSample {
	out := make([]mobileTrafficSample, len(samples))
	for i, s := range samples {
		out[i] = mobileTrafficSample{
			TimestampMs:   s.Time.UTC().UnixMilli(),
			TxBps:         s.TxBps,
			RxBps:         s.RxBps,
			ActiveStreams: s.ActiveStreams,
			Servers:       s.Servers,
		}
	}
	return out
}

// GetTrafficHistoryJSON returns the retained live TX/RX throughput samples
// (up to 3600 1-second points) as a JSON array.
func (c *Controller) GetTrafficHistoryJSON() string {
	if c == nil || c.throughput == nil {
		return "[]"
	}
	return mustMarshalJSON(formatMobileTrafficSamples(c.throughput.Samples()))
}

// GetTrafficHistoryWindowJSON returns retained throughput samples inside the
// trailing windowSec seconds. windowSec <= 0 returns the full retained history.
// Android charts request only the visible period so the 1 Hz UI tick does not
// marshal and parse all 3600 points on every refresh.
func (c *Controller) GetTrafficHistoryWindowJSON(windowSec int32) string {
	if c == nil || c.throughput == nil {
		return "[]"
	}
	if windowSec <= 0 {
		return c.GetTrafficHistoryJSON()
	}
	return mustMarshalJSON(formatMobileTrafficSamples(c.throughput.SamplesWindow(time.Duration(windowSec)*time.Second, "")))
}

// GetTrafficHistoryForServerJSON returns retained throughput samples projected
// onto serverName (or aggregate samples when serverName is empty).
func (c *Controller) GetTrafficHistoryForServerJSON(serverName string) string {
	if c == nil || c.throughput == nil {
		return "[]"
	}
	return mustMarshalJSON(formatMobileTrafficSamples(c.throughput.SamplesForServer(serverName)))
}

// GetLogsJSON returns secret-redacted client log entries filtered by optional
// level ("", "all", "info", "warn", "error") and substring query as a JSON array.
func (c *Controller) GetLogsJSON(level, query string) string {
	if c == nil || c.logs == nil {
		return "[]"
	}
	entries := c.logs.List(level, query)
	out := make([]mobileLogEntry, len(entries))
	for i, e := range entries {
		ts := ""
		if !e.Time.IsZero() {
			ts = e.Time.UTC().Format(time.RFC3339)
		}
		out[i] = mobileLogEntry{
			Seq:       e.Seq,
			Time:      ts,
			Level:     string(e.Level),
			Component: e.Component,
			Message:   e.Message,
		}
	}
	return mustMarshalJSON(out)
}

// ClearLogs removes all entries from the in-memory redacted log buffer.
func (c *Controller) ClearLogs() {
	if c == nil || c.logs == nil {
		return
	}
	c.logs.Clear()
}

// ExportDiagnosticBundleJSON generates a strictly secret-redacted JSON
// diagnostic bundle containing client metadata, sanitized session snapshot,
// diagnostic report text, and redacted log entries.
func (c *Controller) ExportDiagnosticBundleJSON(diagText string) string {
	if c == nil {
		return `{"error":"controller is nil"}`
	}
	snap := c.engine.Snapshot()
	var entries []logbuf.Entry
	if c.logs != nil {
		entries = c.logs.List("", "")
	}
	meta := logbuf.BundleMeta{
		App:         "protom-android",
		Version:     VersionString,
		OS:          "android",
		Mode:        "tun",
		MemoryOnly:  c.InMemoryOnly(),
		GeneratedAt: time.Now().UTC(),
	}
	data, err := logbuf.BuildBundle(meta, snap, entries, diagText)
	if err != nil {
		return mustMarshalJSON(map[string]string{"error": profiles.RedactError(err)})
	}
	if c.logs != nil {
		c.logs.Add(logbuf.LevelInfo, "diag", "diagnostic bundle exported")
	}
	return string(data)
}

// ValidateProfile validates raw profile bytes (single protom:// link,
// multi-line links, or client JSON) purely in memory and returns JSON
// ValidationResult with zero secrets.
func (c *Controller) ValidateProfile(raw []byte) string {
	return c.ValidateProfileWithOptions(raw, false)
}

// Use the same input schema and listener policy for the editor preview,
// validation and commit, including JSON with profile-specific fields.
func mobileImportOptions(allowExternal bool) profiles.BundleImportOptions {
	return profiles.BundleImportOptions{
		DefaultSOCKS5:       profiles.DefaultSOCKS5Listen,
		AllowEmptySOCKS5:    true,
		AllowExternalListen: allowExternal,
	}
}

// ValidateProfileWithOptions validates raw profile bytes in memory with an
// explicit opt-in flag for non-loopback proxy listen addresses.
func (c *Controller) ValidateProfileWithOptions(raw []byte, allowExternal bool) string {
	prev := profiles.PreviewImportSyntax(raw, mobileImportOptions(allowExternal))
	if !prev.Valid {
		res := core.ValidationResult{Code: string(profiles.CodeInvalidConfig)}
		if len(prev.Errors) > 0 {
			first := prev.Errors[0]
			res.Code, res.Field, res.Message = string(first.Code), first.Field, profiles.SanitizeText(first.Message)
		}
		return mustMarshalJSON(res)
	}
	names := make([]string, len(prev.Servers))
	for i, srv := range prev.Servers {
		names[i] = srv.Name
	}
	return mustMarshalJSON(core.ValidationResult{
		Valid: true,
		Summary: core.ValidationSummary{
			Name: prev.ProfileName, Format: prev.Format, ServerCount: len(names), ServerNames: names,
			SOCKS5: prev.SOCKS5, HTTP: prev.HTTP, HasAuth: prev.HasAuth, BalanceMode: prev.BalanceMode,
			BlockQUIC: prev.BlockQUIC, DisableUDP: prev.DisableUDP,
		},
	})
}

type profileItem struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	SubscriptionID      string   `json:"subscription_id,omitempty"`
	ServerCount         int      `json:"server_count"`
	ServerNames         []string `json:"server_names"`
	ServerIDs           []string `json:"server_ids,omitempty"`
	BalanceMode         string   `json:"balance_mode"`
	ActiveCount         int      `json:"active_count,omitempty"`
	Failover            bool     `json:"failover"`
	RuleSetIDs             []string `json:"rule_set_ids,omitempty"`
	DefaultRouteAction     string   `json:"default_route_action,omitempty"`
	DefaultRouteServerID   string   `json:"default_route_server_id,omitempty"`
	DefaultRouteServerName string   `json:"default_route_server_name,omitempty"`
	HasAuth                bool     `json:"has_auth"`
	AllowExternalListen bool     `json:"allow_external_listen"`
	CreatedAt           string   `json:"created_at"`
	UpdatedAt           string   `json:"updated_at"`
}

type importResult struct {
	OK      bool         `json:"ok"`
	Profile *profileItem `json:"profile,omitempty"`
	Code    string       `json:"code,omitempty"`
	Field   string       `json:"field,omitempty"`
	Error   string       `json:"error,omitempty"`
}

func toProfileItem(meta profiles.ProfileMeta) profileItem {
	balMode := meta.EffectiveBalanceMode()
	if meta.BalanceMode == "" && meta.ModeDefaults.DefaultMode != "" {
		balMode = meta.ModeDefaults.DefaultMode
	}
	if balMode == "" {
		balMode = "site"
	}
	names := make([]string, len(meta.ServerNames))
	for i, n := range meta.ServerNames {
		names[i] = profiles.SanitizeText(n)
	}
	return profileItem{
		ID:                  meta.ID,
		Name:                profiles.SanitizeText(meta.Name),
		SubscriptionID:      meta.SubscriptionID,
		ServerCount:         meta.ServerCount,
		ServerNames:         names,
		ServerIDs:           slices.Clone(meta.ServerIDs),
		BalanceMode:         balMode,
		ActiveCount:         meta.BalanceActive,
		Failover:            meta.FailoverEnabled(),
		RuleSetIDs:             slices.Clone(meta.RuleSetIDs),
		DefaultRouteAction:     meta.NormalizedDefaultRouteAction(),
		DefaultRouteServerID:   meta.DefaultRouteServerID,
		DefaultRouteServerName: profiles.SanitizeText(meta.DefaultRouteServerName),
		HasAuth:                meta.HasAuth,
		AllowExternalListen: meta.ModeDefaults.AllowExternalListen,
		CreatedAt:           meta.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:           meta.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// ImportProfile parses, validates, encrypts, and stores a profile using the
// shared internal/profiles pipeline. Returns JSON importResult with zero secrets.
func (c *Controller) ImportProfile(name string, raw []byte) string {
	return c.ImportProfileWithOptions(name, raw, false)
}

// ImportProfileWithOptions imports and stores a profile with an explicit opt-in
// for non-loopback listen addresses.
func (c *Controller) ImportProfileWithOptions(name string, raw []byte, allowExternal bool) string {
	if c == nil {
		return mustMarshalJSON(importResult{OK: false, Code: "closed", Error: "controller is nil"})
	}
	opts := mobileImportOptions(allowExternal)
	opts.ProfileName = strings.TrimSpace(name)
	c.storeMu.RLock()
	defer c.storeMu.RUnlock()
	if c.store == nil {
		return mustMarshalJSON(importResult{Code: "closed", Error: "store unavailable"})
	}
	res, err := c.store.ImportBundle(raw, opts)
	if err != nil {
		return mustMarshalJSON(validationImportError(err))
	}
	if len(res.CreatedProfiles) != 1 {
		return mustMarshalJSON(importResult{Code: "invalid_config", Error: "expected a single profile"})
	}
	item := toProfileItem(res.CreatedProfiles[0])
	return mustMarshalJSON(importResult{
		OK:      true,
		Profile: &item,
	})
}

func validationImportError(err error) importResult {
	var ve *profiles.ValidationError
	if errors.As(err, &ve) {
		return importResult{
			OK:    false,
			Code:  string(ve.Code),
			Field: ve.Field,
			Error: profiles.SanitizeText(ve.Message),
		}
	}
	return importResult{
		OK:    false,
		Code:  string(profiles.CodeInvalidConfig),
		Error: profiles.RedactError(err),
	}
}

// ListProfiles returns a JSON array of non-secret profile metadata.
func (c *Controller) ListProfiles() string {
	if c == nil {
		return "[]"
	}
	c.storeMu.RLock()
	list := c.store.List()
	c.storeMu.RUnlock()
	items := make([]profileItem, 0, len(list))
	for _, meta := range list {
		items = append(items, toProfileItem(meta))
	}
	return mustMarshalJSON(items)
}

// RenameProfile atomically updates a stored profile's display name without
// disturbing any other profile settings, routing rules, or encrypted secrets (F02).
func (c *Controller) RenameProfile(id string, newName string) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	cleanName := strings.TrimSpace(profiles.SanitizeText(newName))
	if cleanName == "" {
		return errors.New("mobile: profile name cannot be empty")
	}
	c.storeMu.RLock()
	defer c.storeMu.RUnlock()

	if _, err := c.store.PatchProfile(strings.TrimSpace(id), profiles.ProfilePatch{
		Name: &cleanName,
	}); err != nil {
		return errors.New(profiles.RedactError(err))
	}
	return nil
}

// DeleteProfile removes a profile and its secret key from storage.
func (c *Controller) DeleteProfile(id string) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	snap := c.engine.Snapshot()
	if snap.ProfileID == id && (snap.State == core.StateStarting || snap.State == core.StateRunning || snap.State == core.StateStopping) {
		return errors.New("mobile: disconnect active session before deleting this profile")
	}
	c.storeMu.RLock()
	err := c.store.Delete(id)
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	if ss != nil {
		_, _ = ss.Update(func(s *settings.Settings) error {
			if s.SelectedProfileID == id {
				s.SelectedProfileID = ""
			}
			return nil
		})
	}
	return nil
}

// StartVPN adopts tunFD with strict single-owner semantics and starts protoM
// in core.ModeTUN backed by gVisor netstack.
//
// Single-owner FD contract:
//   - Once StartVPN is entered with tunFD >= 0, Go immediately takes ownership
//     of tunFD and guarantees it is closed EXACTLY ONCE on any validation/start
//     error or on Stop() (zero leaks, zero double-close).
//   - Kotlin must call ParcelFileDescriptor.detachFd() immediately before
//     invoking StartVPN and never close the detached fd afterward.
func (c *Controller) StartVPN(profileID string, tunFD int32, mtu int32, tunCIDR string, dnsAddr string, ipv6Policy string) error {
	return c.StartVPNWithAppSelection(profileID, tunFD, mtu, tunCIDR, dnsAddr, ipv6Policy, false)
}

// StartVPNWithAppSelection uses the same ownership contract as StartVPN.
// selectedApps is true only when Android established this FD with a nonempty native allowlist.
func (c *Controller) StartVPNWithAppSelection(profileID string, tunFD int32, mtu int32, tunCIDR string, dnsAddr string, ipv6Policy string, selectedApps bool) error {
	return c.startVPN(profileID, tunFD, mtu, tunCIDR, dnsAddr, ipv6Policy, selectedApps, "")
}

// StartVPNWithPackageFilter binds the actual installed Android package scope to
// this specific TUN interface, not to mutable settings or a previous session.
func (c *Controller) StartVPNWithPackageFilter(profileID string, tunFD int32, mtu int32, tunCIDR string, dnsAddr string, ipv6Policy string, nativeFilterJSON string) error {
	return c.startVPN(profileID, tunFD, mtu, tunCIDR, dnsAddr, ipv6Policy, false, nativeFilterJSON)
}

func (c *Controller) startVPN(profileID string, tunFD int32, mtu int32, tunCIDR string, dnsAddr string, ipv6Policy string, selectedApps bool, nativeFilterJSON string) error {
	effectiveMTU := int(mtu)
	if effectiveMTU == 0 {
		effectiveMTU = defaultAndroidMTU
	}

	// Step 0: Immediately adopt tunFD so EVERY early error path closes it
	// exactly once without leaking.
	dev, err := adoptTunFD(int(tunFD), effectiveMTU)
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	handedOff := false
	defer func() {
		if !handedOff && dev != nil {
			_ = dev.Close()
		}
	}()

	if c == nil {
		return errors.New("mobile: nil controller")
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("mobile: controller is closed")
	}
	c.mu.Unlock()

	if strings.TrimSpace(tunCIDR) != "" {
		if p, perr := netip.ParsePrefix(strings.TrimSpace(tunCIDR)); perr != nil || !p.Addr().Is4() {
			return fmt.Errorf("mobile: invalid TUN CIDR %q", profiles.SanitizeText(tunCIDR))
		}
	}

	dnsText := strings.TrimSpace(dnsAddr)
	if dnsText == "" {
		dnsText = defaultAndroidDNS
	}
	parsedDNS, err := netip.ParseAddr(dnsText)
	if err != nil {
		return fmt.Errorf("mobile: invalid DNS address %q", profiles.SanitizeText(dnsText))
	}

	policyText := strings.ToLower(strings.TrimSpace(ipv6Policy))
	if policyText == "" {
		policyText = string(tunnel.IPv6Block)
	}
	policy := tunnel.IPv6Policy(policyText)
	switch policy {
	case tunnel.IPv6Block, tunnel.IPv6Tunnel:
	default:
		return fmt.Errorf("mobile: unsupported IPv6 policy %q", profiles.SanitizeText(ipv6Policy))
	}

	c.storeMu.RLock()
	loaded, err := c.store.Load(profileID)
	var curSettings settings.Settings
	if c.settingsStore != nil {
		curSettings = c.settingsStore.Get()
	} else {
		curSettings = settings.Default()
	}
	c.storeMu.RUnlock()
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}

	var nativeFilter androidPackageFilter
	if nativeFilterJSON != "" {
		if err := json.Unmarshal([]byte(nativeFilterJSON), &nativeFilter); err != nil {
			return errors.New("mobile: invalid Android VPN package filter")
		}
		switch nativeFilter.Mode {
		case profiles.AppSplitInclude:
			if len(nativeFilter.Apps) == 0 {
				return errors.New("mobile: empty Android VPN package allowlist")
			}
			selectedApps = true
		case profiles.AppSplitExclude, profiles.AppSplitDisabled:
		default:
			return errors.New("mobile: invalid Android VPN package filter mode")
		}
	}
	if !nativeFilter.agreesWithSettings(curSettings.SplitTunnel) {
		return errors.New("mobile: application selection changed while starting VPN; reconnect to apply the new selection")
	}
	if err := validateAndroidProfile(loaded.Meta, nativeFilter.AppSplitConfig); err != nil {
		return err
	}
	splitCfg := vpnDestinationRules(curSettings.SplitTunnel)
	if err := core.ValidateSplitTunnel(splitCfg); err != nil {
		return errors.New(profiles.RedactError(err))
	}

	c.storeMu.RLock()
	profileRouting := compileProfileRoutingConfigPtr(loaded.Meta, splitCfg, c.store.ListRuleSets(), c.store.ListServers())
	c.storeMu.RUnlock()
	if profileRouting != nil {
		*profileRouting = withVPNAppSelectionFallback(*profileRouting, selectedApps)
	}

	// Validate unified TUN routing policy (profile rules + legacy balance.pin +
	// split tunnel) BEFORE starting the TUN stack or touching traffic (F01).
	if err := tunnel.ValidateTunnelPolicyWithOptions(loaded.Config, loaded.Servers, tunnel.TunnelPolicyOptions{
		Routing:           profileRouting,
		SplitTunnel:       splitCfg,
		DisableDNSHijack:  false,
		DisableSniff:      false,
		EnforceAppSplit:   true,
		AppSplitSupported: false, // no per-packet app attribution in Android TUN
	}); err != nil {
		return errors.New(profiles.RedactError(err))
	}

	tracker := newSocketTracker()
	// Active VPN transport sockets must always be protected; a missing
	// platform bridge fails closed instead of silently leaving them unprotected.
	hooks := buildSocketHooksWithPolicy(c.bridge, tracker, func() bool { return true })

	tunHook := &mobileTunHook{
		dev:        dev,
		mtu:        effectiveMTU,
		dnsAddr:    parsedDNS,
		ipv6Policy: policy,
		onHandOff: func() {
			handedOff = true
		},
	}

	if c.logs != nil {
		c.logs.Addf(logbuf.LevelInfo, "vpn", "starting VPN session for profile %q (mtu=%d kill_switch=%t)", loaded.Meta.Name, effectiveMTU, curSettings.KillSwitch)
	}

	sid, err := c.engine.Start(context.Background(), core.StartRequest{
		Mode:                core.ModeTUN,
		ProfileID:           loaded.Meta.ID,
		ProfileName:         loaded.Meta.Name,
		Config:              loaded.Config,
		SkipLocalListeners:  true,
		AllowExternalListen: true,
		Hooks:               hooks,
		TunHook:             tunHook,
		SplitTunnel:         splitCfg,
		Routing:             profileRouting,
		DisableDNSHijack:    false,
		KillSwitch:          curSettings.KillSwitch,
		KillSwitchHook:      c.ksHook,
	})
	if err != nil {
		tracker.ResetAll()
		if c.logs != nil {
			c.logs.AddError("vpn", "start failed", err)
		}
		return errors.New(profiles.RedactError(err))
	}
	if c.throughput != nil {
		c.throughput.Reset()
		c.throughput.Record(time.Now().UTC(), 0, 0)
	}

	snap := c.engine.Snapshot()
	c.mu.Lock()
	wasClosed := c.closed
	if wasClosed || sid <= c.endedSessionID || snap.SessionID != sid || snap.State != core.StateRunning {
		if sid > c.endedSessionID {
			c.endedSessionID = sid
		}
		c.mu.Unlock()
		if wasClosed {
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.engine.Stop(stopCtx)
			stopCancel()
		}
		tracker.ResetAll()
		if wasClosed {
			return errors.New("mobile: controller is closed")
		}
		return nil
	}
	var oldTracker *socketTracker
	if c.activeTracker != nil && c.activeTracker != tracker {
		oldTracker = c.activeTracker
	}
	c.activeSessionID = sid
	c.nativeAppScope = selectedApps
	c.nativeFilter = nativeFilter
	c.activeTracker = tracker
	c.activeMTU = int32(effectiveMTU)
	c.activeDNS = parsedDNS.String()
	c.activeIPv6 = string(policy)
	c.mu.Unlock()

	if oldTracker != nil {
		oldTracker.ResetAll()
	}
	return nil
}

type mobileTunHook struct {
	dev        platform.TunDevice
	mtu        int
	dnsAddr    netip.Addr
	ipv6Policy tunnel.IPv6Policy
	onHandOff  func()
}

func (h *mobileTunHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	counting := &countingPacketDevice{
		dev:       h.dev,
		onPayload: req.OnPayload,
	}
	st, err := tunnel.New(counting, req.Balancer, tunnel.Config{
		MTU:                 h.mtu,
		BlockQUIC:           req.Config.QUICBlocked(),
		IPv6Policy:          h.ipv6Policy,
		DNSAddr:             h.dnsAddr,
		UpstreamDNS:         defaultUpstreamDNS,
		HijackDNS:           req.HijackDNS,
		DisableDNSHijack:    !req.HijackDNS,
		SplitMatcher:        req.SplitMatcher,
		Router:              req.Router,
		Connections:         req.Connections,
		OpenServer:          req.OpenServer,
		OpenBalanced:        req.OpenBalanced,
		DialUDPServer:       req.DialUDPServer,
		DialUDPBalanced:     req.DialUDPBalanced,
		ResolveStreamServer: req.ResolveStreamServer,
		LastUDPServer:       req.LastUDPServer,
		OnRouteError:        req.OnServerErr,
		SniffDomain:         true,
		DirectDial:          req.DirectDial,
		DirectUDP:           req.DirectUDP,
		OnFatal:             req.OnFatal,
	})
	if err != nil {
		return nil, err
	}
	// Ownership of h.dev now belongs exclusively to tunnel.Stack (st.Close closes it once).
	if h.onHandOff != nil {
		h.onHandOff()
	}
	return st, nil
}

// Stop stops the active VPN session cleanly. Safe to call repeatedly, when idle,
// or during starting. Closes the TUN stack & adopted FD and cancels active work.
func (c *Controller) Stop() error {
	if c == nil {
		return nil
	}
	// Capture final counters before teardown so UI can show last session totals.
	pre := c.buildSnapshot()
	if pre.SessionID > 0 && pre.State == string(core.StateRunning) {
		c.mu.Lock()
		c.lastSnap = pre
		c.mu.Unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultStopTimeout)
	defer cancel()

	err := c.engine.Stop(ctx)

	post := c.engine.Snapshot()
	var stoppedSID uint64
	if post.State == core.StateIdle && post.SessionID > 0 {
		stoppedSID = post.SessionID
	} else if pre.SessionID > 0 && pre.State != string(core.StateIdle) {
		stoppedSID = uint64(pre.SessionID)
	}
	c.clearSessionTracker(stoppedSID)

	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	return nil
}

type mobileServerSnapshot struct {
	Index            int    `json:"index"`
	Name             string `json:"name"`
	State            string `json:"state"`
	LatencyMs        int64  `json:"latency_ms"`
	PoolConns        int    `json:"pool_conns"`
	ActiveStreams    int    `json:"active_streams"`
	CutoffLimit      int    `json:"cutoff_limit"`
	Failures         int    `json:"failures"`
	Cooling          bool   `json:"cooling"`
	TransportTxBytes int64  `json:"transport_tx_bytes"`
	TransportRxBytes int64  `json:"transport_rx_bytes"`
	DirectUDPTxBytes int64  `json:"direct_udp_tx_bytes"`
	DirectUDPRxBytes int64  `json:"direct_udp_rx_bytes"`
}

type mobileSnapshot struct {
	Version          int                    `json:"version"`
	SessionID        int64                  `json:"session_id"`
	State            string                 `json:"state"`
	Mode             string                 `json:"mode"`
	ProfileID        string                 `json:"profile_id"`
	ProfileName      string                 `json:"profile_name"`
	ServerState      string                 `json:"server_state"`
	LastError        string                 `json:"last_error"`
	UptimeSec        int64                  `json:"uptime_sec"`
	MTU              int32                  `json:"mtu"`
	DNSAddr          string                 `json:"dns_addr"`
	IPv6Policy       string                 `json:"ipv6_policy"`
	StorageMode      string                 `json:"storage_mode"`
	InMemoryOnly     bool                   `json:"in_memory_only"`
	KillSwitchActive bool                   `json:"kill_switch_active"`
	Counters         core.Counters          `json:"counters"`
	Servers          []mobileServerSnapshot `json:"servers"`
}

func (c *Controller) buildSnapshot() mobileSnapshot {
	snap := c.engine.Snapshot()

	c.storeMu.RLock()
	storageMode := c.store.BackendName()
	inMem := c.store.InMemoryOnly()
	c.storeMu.RUnlock()

	c.mu.Lock()
	mtu := c.activeMTU
	dnsAddr := c.activeDNS
	ipv6 := c.activeIPv6
	prev := c.lastSnap
	c.mu.Unlock()

	if mtu == 0 {
		mtu = defaultAndroidMTU
	}
	if dnsAddr == "" {
		dnsAddr = defaultAndroidDNS
	}
	if ipv6 == "" {
		ipv6 = string(tunnel.IPv6Block)
	}

	out := mobileSnapshot{
		Version:          SchemaVersion,
		SessionID:        int64(snap.SessionID),
		State:            string(snap.State),
		Mode:             string(snap.Mode),
		ProfileID:        snap.ProfileID,
		ProfileName:      profiles.SanitizeText(snap.ProfileName),
		ServerState:      string(snap.ServerState),
		LastError:        profiles.SanitizeText(snap.LastError),
		UptimeSec:        snap.UptimeSec,
		MTU:              mtu,
		DNSAddr:          dnsAddr,
		IPv6Policy:       ipv6,
		StorageMode:      storageMode,
		InMemoryOnly:     inMem,
		KillSwitchActive: snap.KillSwitchActive || c.ksHook.Active(),
		Counters:         snap.Counters,
		Servers:          make([]mobileServerSnapshot, 0, len(snap.Servers)),
	}

	// Preserve last session's final byte totals after Stop until a new session starts.
	if snap.State == core.StateIdle && prev.SessionID > 0 && prev.SessionID == int64(snap.SessionID) {
		out.Counters.PayloadTxBytes = prev.Counters.PayloadTxBytes
		out.Counters.PayloadRxBytes = prev.Counters.PayloadRxBytes
		out.Counters.TransportTxBytes = prev.Counters.TransportTxBytes
		out.Counters.TransportRxBytes = prev.Counters.TransportRxBytes
		out.Counters.DirectUDPTxBytes = prev.Counters.DirectUDPTxBytes
		out.Counters.DirectUDPRxBytes = prev.Counters.DirectUDPRxBytes
	}

	for _, s := range snap.Servers {
		out.Servers = append(out.Servers, mobileServerSnapshot{
			Index:            s.Index,
			Name:             profiles.SanitizeText(s.Name),
			State:            string(s.State),
			LatencyMs:        s.LatencyMs,
			PoolConns:        s.PoolConns,
			ActiveStreams:    s.ActiveStreams,
			CutoffLimit:      s.CutoffLimit,
			Failures:         s.Failures,
			Cooling:          s.Cooling,
			TransportTxBytes: s.TransportTxBytes,
			TransportRxBytes: s.TransportRxBytes,
			DirectUDPTxBytes: s.DirectUDPTxBytes,
			DirectUDPRxBytes: s.DirectUDPRxBytes,
		})
	}
	return out
}

// SnapshotJSON returns a consistent, versioned, secret-free JSON snapshot.
func (c *Controller) SnapshotJSON() string {
	if c == nil {
		return `{"version":1,"state":"idle","server_state":"unknown"}`
	}
	return mustMarshalJSON(c.buildSnapshot())
}

// Probe performs a short, bounded reachability check against serverIndex of profileID.
// Returns JSON ProbeResult with redacted error messages and zero secrets.
func (c *Controller) Probe(profileID string, serverIndex int32) string {
	if c == nil {
		return mustMarshalJSON(core.ProbeResult{ServerIndex: int(serverIndex), Error: "controller is nil"})
	}
	c.storeMu.RLock()
	loaded, err := c.store.Load(profileID)
	c.storeMu.RUnlock()
	if err != nil {
		return mustMarshalJSON(core.ProbeResult{
			ServerIndex: int(serverIndex),
			Error:       profiles.RedactError(err),
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultProbeTimeout)
	defer cancel()

	hooks := buildSocketHooksWithPolicy(c.bridge, nil, c.vpnProtectionRequired)
	res, _ := c.engine.Probe(ctx, loaded.Config, int(serverIndex), hooks)
	res.ServerName = profiles.SanitizeText(res.ServerName)
	res.Error = profiles.SanitizeText(res.Error)
	return mustMarshalJSON(res)
}

// vpnProtectionRequired reports whether VpnService.protect() must protect
// outbound sockets right now. It is evaluated for every socket creation so a
// session that starts, stops, or engages Kill Switch mid-diagnostic is handled
// with the current state instead of a stale snapshot.
func (c *Controller) vpnProtectionRequired() bool {
	if c == nil {
		return false
	}
	if c.ksHook != nil && c.ksHook.Active() {
		return true
	}
	if c.engine != nil {
		switch c.engine.Snapshot().State {
		case core.StateStarting, core.StateRunning, core.StateStopping:
			return true
		}
	}
	return false
}

// Diagnose runs an explicit on-demand full diagnostic check against serverIndex
// of profileID. Cancellable via CancelDiagnose. Returns sanitized JSON DiagnoseResult.
func (c *Controller) Diagnose(profileID string, serverIndex int32) string {
	return c.DiagnoseWithProgress(profileID, serverIndex, nil)
}

// DiagnoseWithProgress runs Diagnose while forwarding sanitized step updates to
// an optional ProgressListener.
func (c *Controller) DiagnoseWithProgress(profileID string, serverIndex int32, progress ProgressListener) string {
	if c == nil {
		return mustMarshalJSON(core.DiagnoseResult{ServerIndex: int(serverIndex), Error: "controller is nil"})
	}
	c.storeMu.RLock()
	loaded, err := c.store.Load(profileID)
	c.storeMu.RUnlock()
	if err != nil {
		return mustMarshalJSON(core.DiagnoseResult{
			ServerIndex: int(serverIndex),
			Error:       profiles.RedactError(err),
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultDiagnoseTimeout)
	c.diagMu.Lock()
	if c.diagCancel != nil {
		c.diagCancel()
	}
	c.diagGen++
	myDiagGen := c.diagGen
	c.diagCancel = cancel
	c.diagMu.Unlock()

	defer func() {
		cancel()
		c.diagMu.Lock()
		if c.diagGen == myDiagGen {
			c.diagCancel = nil
		}
		c.diagMu.Unlock()
	}()

	var progressFn func(string)
	if progress != nil {
		tracker := newDiagnoseProgressTracker()
		progressFn = func(line string) {
			tracker.observe(line, func(step, total int32, label string) {
				progress.OnProgress(step, total, label)
			})
		}
	}

	hooks := buildSocketHooksWithPolicy(c.bridge, nil, c.vpnProtectionRequired)
	res, err := c.engine.Diagnose(ctx, loaded.Config, int(serverIndex), hooks, progressFn)

	// Collect any extra profile secrets for belt-and-suspenders redaction.
	var secrets []string
	if loaded.Config.SOCKS5Auth != nil && loaded.Config.SOCKS5Auth.Password != "" {
		secrets = append(secrets, loaded.Config.SOCKS5Auth.Password)
	}
	res.ServerName = profiles.SanitizeWithSecrets(res.ServerName, secrets...)
	res.Report = profiles.SanitizeWithSecrets(res.Report, secrets...)
	res.Error = profiles.SanitizeWithSecrets(res.Error, secrets...)
	if err != nil && res.Error == "" {
		res.Error = profiles.SanitizeWithSecrets(err.Error(), secrets...)
	}
	return mustMarshalJSON(res)
}

// CancelDiagnose cancels any in-flight Diagnose operation cleanly.
func (c *Controller) CancelDiagnose() {
	if c == nil {
		return
	}
	c.diagMu.Lock()
	cancel := c.diagCancel
	c.diagMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// NotifyNetworkChanged handles Wi-Fi <-> cellular transitions by closing stale
// underlying transport connections and resetting engine transport pools so
// protoM immediately reconnects over the new physical network without spawning
// a duplicate tunnel. Calls are rate-limited (debounced with a minimum 1.5s interval).
func (c *Controller) NotifyNetworkChanged() {
	if c == nil {
		return
	}
	snap := c.engine.Snapshot()
	if snap.State != core.StateRunning {
		return
	}

	now := time.Now()
	c.mu.Lock()
	if c.closed || c.activeSessionID != snap.SessionID || c.activeTracker == nil {
		c.mu.Unlock()
		return
	}
	if !c.lastNetChange.IsZero() && now.Sub(c.lastNetChange) < c.netMinInterval {
		c.mu.Unlock()
		return
	}
	c.lastNetChange = now
	c.netChangeCount++
	tr := c.activeTracker
	c.mu.Unlock()

	tr.ResetAll()
	c.engine.OnNetworkOrPowerChange()
	if c.logs != nil {
		c.logs.Add(logbuf.LevelInfo, "network", "underlying network changed; resetting transport pools")
	}
}

// NotifyPowerResume handles Android Doze/sleep wake-up events by resetting
// stale transport sockets and engine connection pools/cooldowns so traffic
// resumes immediately without spawning a duplicate tunnel. Safe in any state.
func (c *Controller) NotifyPowerResume() {
	if c == nil {
		return
	}
	snap := c.engine.Snapshot()
	if snap.State != core.StateRunning {
		return
	}

	now := time.Now()
	c.mu.Lock()
	if c.closed || c.activeSessionID != snap.SessionID || c.activeTracker == nil {
		c.mu.Unlock()
		return
	}
	if !c.lastPowerResume.IsZero() && now.Sub(c.lastPowerResume) < c.powerMinInterval {
		c.mu.Unlock()
		return
	}
	c.lastPowerResume = now
	c.powerResumeCount++
	tr := c.activeTracker
	c.mu.Unlock()

	tr.ResetAll()
	c.engine.OnNetworkOrPowerChange()
	if c.logs != nil {
		c.logs.Add(logbuf.LevelInfo, "power", "device wake detected; resetting transport pools")
	}
}

// --- Settings, Split Tunneling, Kill Switch, Subscriptions & Updater ---

type shorohPatch struct {
	Enabled           *bool    `json:"enabled,omitempty"`
	ReducedMotion     *bool    `json:"reduced_motion,omitempty"`
	Interactive       *bool    `json:"interactive,omitempty"`
	CursorReaction    *bool    `json:"cursor_reaction,omitempty"`
	RoamOutsideHeader *bool    `json:"roam_outside_header,omitempty"`
	AutonomousFreq    *string  `json:"autonomous_freq,omitempty"`
	PosX              *float32 `json:"pos_x,omitempty"`
	PosY              *float32 `json:"pos_y,omitempty"`
	HasCustomPos      *bool    `json:"has_custom_pos,omitempty"`
}

type settingsPatch struct {
	SelectedProfileID *string                       `json:"selected_profile_id,omitempty"`
	SelectedMode      *string                       `json:"selected_mode,omitempty"`
	Autostart         *bool                         `json:"autostart,omitempty"`
	AutoConnect       *bool                         `json:"auto_connect,omitempty"`
	MinimizeToTray    *bool                         `json:"minimize_to_tray,omitempty"`
	KillSwitch        *bool                         `json:"kill_switch,omitempty"`
	MTU               *int                          `json:"mtu,omitempty"`
	Language          *string                       `json:"language,omitempty"`
	Theme             *string                       `json:"theme,omitempty"`
	SplitTunnel       *settings.SplitTunnelSettings `json:"split_tunnel,omitempty"`
	Subscriptions     *[]settings.SubscriptionMeta  `json:"subscriptions,omitempty"`
	AutoUpdateCheck   *bool                         `json:"auto_update_check,omitempty"`
	UpdateRepo        *string                       `json:"update_repo,omitempty"`
	UpdateEndpoint    *string                       `json:"update_endpoint,omitempty"`
	SkippedVersion    *string                       `json:"skipped_version,omitempty"`
	Shoroh            *shorohPatch                  `json:"shoroh,omitempty"`
	WideSplitPanels   *bool                         `json:"wide_split_panels,omitempty"`
	RuleSetMirror     *string                       `json:"rule_set_mirror,omitempty"`
}

func normalizeSplitTunnelSettings(st settings.SplitTunnelSettings) settings.SplitTunnelSettings {
	out := st.Clone()
	switch strings.ToLower(strings.TrimSpace(out.Mode)) {
	case "", settings.SplitTunnelDisabled, settings.SplitTunnelOff:
		out.Mode = settings.SplitTunnelDisabled
	case settings.SplitTunnelExclude, settings.SplitTunnelBypass:
		out.Mode = settings.SplitTunnelExclude
	case settings.SplitTunnelInclude, settings.SplitTunnelOnly:
		out.Mode = settings.SplitTunnelInclude
	default:
		out.Mode = strings.ToLower(strings.TrimSpace(out.Mode))
	}
	out.Domains = cleanStringSlice(out.Domains)
	out.CIDRs = cleanStringSlice(out.CIDRs)
	out.Apps = cleanStringSlice(out.Apps)
	return out
}

func cleanStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// Android filters packages before delivering packets to TUN. An app-only
// include list must not install a second destination-only direct fallback.
func vpnDestinationRules(st settings.SplitTunnelSettings) core.SplitTunnelConfig {
	cfg := toCoreSplitTunnel(st)
	cfg.Apps = nil // package filtering belongs to VpnService.Builder
	if cfg.Mode == core.SplitTunnelInclude && len(cfg.Domains)+len(cfg.CIDRs) == 0 {
		cfg.Mode = core.SplitTunnelDisabled
	}
	return cfg
}

// Apply only to packets admitted by a real native allowlist. The shared
// compiler's ordered explicit rules and Block/server defaults remain intact.
func withVPNAppSelectionFallback(routing core.RoutingConfig, selectedApps bool) core.RoutingConfig {
	if selectedApps && routing.DefaultAction.Normalized() == core.RouteActionDirect {
		routing.DefaultAction = core.RouteActionProxy
	}
	return routing
}

// A false scope is meaningful only if the StartVPN call published it for this
// exact session. During the brief engine-start publication window it is unknown.
func (c *Controller) vpnNativeAppScope(sessionID uint64) (selected bool, known bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sessionID == 0 || c.activeSessionID != sessionID {
		return false, false
	}
	return c.nativeAppScope, true
}

func toCoreSplitTunnel(st settings.SplitTunnelSettings) core.SplitTunnelConfig {
	norm := normalizeSplitTunnelSettings(st)
	return core.SplitTunnelConfig{
		Mode:    core.SplitTunnelMode(norm.Mode),
		Domains: slices.Clone(norm.Domains),
		CIDRs:   slices.Clone(norm.CIDRs),
		Apps:    slices.Clone(norm.Apps),
	}
}

func redactSubForUI(sub settings.SubscriptionMeta) settings.SubscriptionMeta {
	cp := sub
	cp.URL = subscriptions.RedactURL(cp.URL)
	cp.LastError = profiles.SanitizeText(cp.LastError)
	return cp
}

// GetSettingsJSON returns the persisted application settings as JSON with
// subscription URL credentials redacted for UI display.
func (c *Controller) GetSettingsJSON() string {
	if c == nil {
		return mustMarshalJSON(settings.Default())
	}
	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return mustMarshalJSON(settings.Default())
	}
	cfg := ss.Get()
	cfg.Theme = settings.NormalizeTheme(cfg.Theme)
	cfg.RuleSetMirror = settings.NormalizeRuleSetMirror(cfg.RuleSetMirror)
	for i := range cfg.Subscriptions {
		cfg.Subscriptions[i] = redactSubForUI(cfg.Subscriptions[i])
	}
	return mustMarshalJSON(cfg)
}

// UpdateSettingsPatchJSON is an alias for UpdateSettingsJSON applying a partial
// JSON patch to persisted settings (or in-memory only when in memory-only mode).
func (c *Controller) UpdateSettingsPatchJSON(patchJSON string) error {
	return c.UpdateSettingsJSON(patchJSON)
}

// UpdateSettingsJSON applies a partial JSON patch to application settings,
// validates all fields (including split-tunnel rules and theme), and persists
// atomically (unless running in memory-only mode).
func (c *Controller) UpdateSettingsJSON(patchJSON string) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	var patch settingsPatch
	if err := json.Unmarshal([]byte(patchJSON), &patch); err != nil {
		return fmt.Errorf("mobile: invalid settings patch JSON: %s", profiles.RedactError(err))
	}
	if patch.Theme != nil {
		validTheme, err := settings.ValidateTheme(*patch.Theme)
		if err != nil {
			return errors.New(profiles.RedactError(err))
		}
		patch.Theme = &validTheme
	}
	if patch.RuleSetMirror != nil {
		validMirror, err := settings.ValidateRuleSetMirror(*patch.RuleSetMirror)
		if err != nil {
			return errors.New(profiles.RedactError(err))
		}
		patch.RuleSetMirror = &validMirror
	}
	if patch.MTU != nil {
		validMTU, err := settings.ValidateMTU(*patch.MTU)
		if err != nil {
			return errors.New(profiles.RedactError(err))
		}
		patch.MTU = &validMTU
	}
	if patch.SplitTunnel != nil {
		norm := normalizeSplitTunnelSettings(*patch.SplitTunnel)
		if err := core.ValidateSplitTunnel(toCoreSplitTunnel(norm)); err != nil {
			return errors.New(profiles.RedactError(err))
		}
		patch.SplitTunnel = &norm
	}

	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return errors.New("mobile: settings store unavailable")
	}

	_, err := ss.Update(func(s *settings.Settings) error {
		if patch.SelectedProfileID != nil {
			s.SelectedProfileID = strings.TrimSpace(*patch.SelectedProfileID)
		}
		if patch.SelectedMode != nil {
			s.SelectedMode = *patch.SelectedMode
		}
		if patch.Autostart != nil {
			s.Autostart = *patch.Autostart
		}
		if patch.AutoConnect != nil {
			s.AutoConnect = *patch.AutoConnect
		}
		if patch.MinimizeToTray != nil {
			s.MinimizeToTray = *patch.MinimizeToTray
		}
		if patch.KillSwitch != nil {
			s.KillSwitch = *patch.KillSwitch
		}
		if patch.MTU != nil {
			s.MTU = *patch.MTU
		}
		if patch.Language != nil {
			s.Language = *patch.Language
		}
		if patch.Theme != nil {
			s.Theme = *patch.Theme
		}
		if patch.SplitTunnel != nil {
			s.SplitTunnel = patch.SplitTunnel.Clone()
		}
		if patch.Subscriptions != nil {
			existingURLs := make(map[string]string, len(s.Subscriptions))
			for _, cur := range s.Subscriptions {
				existingURLs[cur.ID] = cur.URL
			}
			nextSubs := slices.Clone(*patch.Subscriptions)
			for i := range nextSubs {
				if orig, ok := existingURLs[nextSubs[i].ID]; ok {
					if nextSubs[i].URL == "" || nextSubs[i].URL == subscriptions.RedactURL(orig) {
						nextSubs[i].URL = orig
					}
				}
			}
			s.Subscriptions = nextSubs
		}
		if patch.AutoUpdateCheck != nil {
			s.AutoUpdateCheck = *patch.AutoUpdateCheck
		}
		if patch.UpdateRepo != nil {
			s.UpdateRepo = *patch.UpdateRepo
		}
		if patch.UpdateEndpoint != nil {
			s.UpdateEndpoint = *patch.UpdateEndpoint
		}
		if patch.SkippedVersion != nil {
			s.SkippedVersion = *patch.SkippedVersion
		}
		if patch.Shoroh != nil {
			if patch.Shoroh.Enabled != nil {
				s.Shoroh.Enabled = *patch.Shoroh.Enabled
			}
			if patch.Shoroh.ReducedMotion != nil {
				s.Shoroh.ReducedMotion = *patch.Shoroh.ReducedMotion
			}
			if patch.Shoroh.Interactive != nil {
				s.Shoroh.CursorReaction = *patch.Shoroh.Interactive
			}
			if patch.Shoroh.CursorReaction != nil {
				s.Shoroh.CursorReaction = *patch.Shoroh.CursorReaction
			}
			if patch.Shoroh.RoamOutsideHeader != nil {
				s.Shoroh.RoamOutsideHeader = *patch.Shoroh.RoamOutsideHeader
			}
			if patch.Shoroh.AutonomousFreq != nil {
				s.Shoroh.AutonomousFreq = *patch.Shoroh.AutonomousFreq
			}
			if patch.Shoroh.PosX != nil {
				s.Shoroh.PosX = *patch.Shoroh.PosX
			}
			if patch.Shoroh.PosY != nil {
				s.Shoroh.PosY = *patch.Shoroh.PosY
			}
			if patch.Shoroh.HasCustomPos != nil {
				s.Shoroh.HasCustomPos = *patch.Shoroh.HasCustomPos
			}
		}
		if patch.WideSplitPanels != nil {
			s.Workspace.CompactSidebar = !*patch.WideSplitPanels
		}
		if patch.RuleSetMirror != nil {
			s.RuleSetMirror = *patch.RuleSetMirror
		}
		return nil
	})
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}

	if patch.KillSwitch != nil {
		if c.engine != nil {
			c.engine.SetKillSwitchPolicy(*patch.KillSwitch, c.ksHook)
		}
		if !*patch.KillSwitch {
			return c.DisengageKillSwitch()
		}
	}
	return nil
}

// SetSelectedProfile persists the selected profile ID in settings.
func (c *Controller) SetSelectedProfile(profileID string) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return errors.New("mobile: settings store unavailable")
	}
	_, err := ss.Update(func(s *settings.Settings) error {
		s.SelectedProfileID = strings.TrimSpace(profileID)
		return nil
	})
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	return nil
}

// SetSplitTunnelJSON validates and persists split-tunnel rules.
func (c *Controller) SetSplitTunnelJSON(splitJSON string) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	var st settings.SplitTunnelSettings
	if err := json.Unmarshal([]byte(splitJSON), &st); err != nil {
		return fmt.Errorf("mobile: invalid split tunnel JSON: %s", profiles.RedactError(err))
	}
	norm := normalizeSplitTunnelSettings(st)
	if err := core.ValidateSplitTunnel(toCoreSplitTunnel(norm)); err != nil {
		return errors.New(profiles.RedactError(err))
	}

	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return errors.New("mobile: settings store unavailable")
	}
	_, err := ss.Update(func(s *settings.Settings) error {
		s.SplitTunnel = norm.Clone()
		return nil
	})
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	return nil
}

// SetKillSwitch persists the Kill Switch preference and immediately updates
// the active session's policy. When disabled, any currently engaged kill-switch
// state is immediately disengaged.
func (c *Controller) SetKillSwitch(enabled bool) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return errors.New("mobile: settings store unavailable")
	}
	_, err := ss.Update(func(s *settings.Settings) error {
		s.KillSwitch = enabled
		return nil
	})
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	if c.engine != nil {
		c.engine.SetKillSwitchPolicy(enabled, c.ksHook)
	}
	if !enabled {
		return c.DisengageKillSwitch()
	}
	return nil
}

// ReportKillSwitchFailure clears the Go-side Kill Switch active state when the
// Android VpnService fails to establish a blocking TUN interface, keeping Go
// snapshots, UI, tile, and notifications consistent.
func (c *Controller) ReportKillSwitchFailure(reason string) {
	if c == nil {
		return
	}
	clean := profiles.SanitizeText(strings.TrimSpace(reason))
	if clean == "" {
		clean = "failed to establish blocking Kill Switch VPN interface"
	}
	if c.ksHook != nil {
		_ = c.ksHook.Disengage()
	}
	if c.engine != nil {
		c.engine.FailKillSwitch(clean)
	}
	if c.logs != nil {
		c.logs.Add(logbuf.LevelError, "killswitch", clean)
	}
}

// DisengageKillSwitch manually disengages an active Kill Switch state without
// starting a new session. Safe and idempotent when not active.
func (c *Controller) DisengageKillSwitch() error {
	if c == nil {
		return nil
	}
	if err := c.engine.DisengageKillSwitch(); err != nil {
		return errors.New(profiles.RedactError(err))
	}
	if c.ksHook != nil {
		_ = c.ksHook.Disengage()
	}
	if c.logs != nil {
		c.logs.Add(logbuf.LevelInfo, "killswitch", "Kill Switch disengaged")
	}
	return nil
}

type subscriptionSyncSummary struct {
	Added        int      `json:"added"`
	Updated      int      `json:"updated"`
	Changed      int      `json:"changed"`
	Unchanged    int      `json:"unchanged"`
	Removed      int      `json:"removed"`
	Total        int      `json:"total"`
	ProfileIDs   []string `json:"profile_ids,omitempty"`
	ServerIDs    []string `json:"server_ids,omitempty"`
	AddedNames   []string `json:"added_names,omitempty"`
	UpdatedNames []string `json:"updated_names,omitempty"`
	RemovedNames []string `json:"removed_names,omitempty"`
}

type subscriptionOpResult struct {
	OK           bool                       `json:"ok"`
	Subscription *settings.SubscriptionMeta `json:"subscription,omitempty"`
	Sync         *subscriptionSyncSummary   `json:"sync,omitempty"`
	Error        string                     `json:"error,omitempty"`
}

func newSubscriptionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("sub-%d", time.Now().UnixNano())
	}
	return "sub-" + hex.EncodeToString(b[:])
}

func sanitizeStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		clean := strings.TrimSpace(profiles.SanitizeText(s))
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

func toSyncSummary(res subscriptions.SyncResult) *subscriptionSyncSummary {
	return &subscriptionSyncSummary{
		Added:        res.Added,
		Updated:      res.Updated,
		Changed:      res.Changed,
		Unchanged:    res.Unchanged,
		Removed:      res.Removed,
		Total:        res.Total,
		ProfileIDs:   slices.Clone(res.ProfileIDs),
		ServerIDs:    slices.Clone(res.ServerIDs),
		AddedNames:   sanitizeStringSlice(res.AddedNames),
		UpdatedNames: sanitizeStringSlice(res.UpdatedNames),
		RemovedNames: sanitizeStringSlice(res.RemovedNames),
	}
}

// AddSubscriptionJSON validates rawURL, persists a new subscription entry, and
// runs an immediate sync via the controller's subscription Scheduler.
func (c *Controller) AddSubscriptionJSON(name, rawURL string, autoUpdate bool, intervalHours int) string {
	if c == nil {
		return mustMarshalJSON(subscriptionOpResult{OK: false, Error: "controller is nil"})
	}
	trimmedURL := strings.TrimSpace(rawURL)
	if _, err := subscriptions.ValidateURL(trimmedURL); err != nil {
		return mustMarshalJSON(subscriptionOpResult{OK: false, Error: profiles.RedactError(err)})
	}
	if intervalHours <= 0 {
		intervalHours = subscriptions.DefaultIntervalHours
	}
	sub := settings.SubscriptionMeta{
		ID:            newSubscriptionID(),
		Name:          strings.TrimSpace(profiles.SanitizeText(name)),
		URL:           trimmedURL,
		AutoUpdate:    autoUpdate,
		IntervalHours: intervalHours,
	}

	c.storeMu.RLock()
	ss := c.settingsStore
	sched := c.scheduler
	c.storeMu.RUnlock()
	if ss == nil || sched == nil {
		return mustMarshalJSON(subscriptionOpResult{OK: false, Error: "subscription store unavailable"})
	}

	if _, err := ss.Update(func(s *settings.Settings) error {
		s.Subscriptions = append(s.Subscriptions, sub)
		return nil
	}); err != nil {
		return mustMarshalJSON(subscriptionOpResult{OK: false, Error: profiles.RedactError(err)})
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultSubSyncTimeout)
	defer cancel()
	res, updated, err := sched.TriggerNow(ctx, sub.ID)
	// Registration has already been persisted. Even if the scheduler exits
	// before loading this entry, retain the registered identity in the receipt.
	if updated.ID == "" {
		updated = sub
		updated.LastError = profiles.RedactError(err)
	}
	redacted := redactSubForUI(updated)
	if err != nil {
		return mustMarshalJSON(subscriptionOpResult{
			OK:           false,
			Subscription: &redacted,
			Sync:         toSyncSummary(res),
			Error:        profiles.RedactError(err),
		})
	}
	return mustMarshalJSON(subscriptionOpResult{
		OK:           true,
		Subscription: &redacted,
		Sync:         toSyncSummary(res),
	})
}

// ListSubscriptionsJSON returns all configured subscriptions as a JSON array
// with URL credentials redacted for UI display.
func (c *Controller) ListSubscriptionsJSON() string {
	if c == nil {
		return "[]"
	}
	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return "[]"
	}
	subs := ss.Get().Subscriptions
	if len(subs) == 0 {
		return "[]"
	}
	out := make([]settings.SubscriptionMeta, len(subs))
	for i, sub := range subs {
		out[i] = redactSubForUI(sub)
	}
	return mustMarshalJSON(out)
}

// SetSubscriptionAutoUpdate toggles periodic auto-update for a subscription ID.
func (c *Controller) SetSubscriptionAutoUpdate(id string, enabled bool) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	subID := strings.TrimSpace(id)
	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return errors.New("mobile: settings store unavailable")
	}
	_, err := ss.Update(func(s *settings.Settings) error {
		for i := range s.Subscriptions {
			if s.Subscriptions[i].ID == subID {
				s.Subscriptions[i].AutoUpdate = enabled
				return nil
			}
		}
		return subscriptions.ErrSubscriptionNotFound
	})
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	return nil
}

// UpdateSubscriptionJSON triggers an immediate sync of a single subscription.
func (c *Controller) UpdateSubscriptionJSON(id string) string {
	if c == nil {
		return mustMarshalJSON(subscriptionOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	sched := c.scheduler
	c.storeMu.RUnlock()
	if sched == nil {
		return mustMarshalJSON(subscriptionOpResult{OK: false, Error: "subscription scheduler unavailable"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultSubSyncTimeout)
	defer cancel()
	res, updated, err := sched.TriggerNow(ctx, strings.TrimSpace(id))
	if err != nil {
		var subPtr *settings.SubscriptionMeta
		if updated.ID != "" {
			redacted := redactSubForUI(updated)
			subPtr = &redacted
		}
		return mustMarshalJSON(subscriptionOpResult{
			OK:           false,
			Subscription: subPtr,
			Sync:         toSyncSummary(res),
			Error:        profiles.RedactError(err),
		})
	}
	redacted := redactSubForUI(updated)
	return mustMarshalJSON(subscriptionOpResult{
		OK:           true,
		Subscription: &redacted,
		Sync:         toSyncSummary(res),
	})
}

// UpdateAllSubscriptionsJSON triggers an immediate sync of all subscriptions.
func (c *Controller) UpdateAllSubscriptionsJSON() string {
	if c == nil {
		return mustMarshalJSON(subscriptionOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	sched := c.scheduler
	c.storeMu.RUnlock()
	if sched == nil {
		return mustMarshalJSON(subscriptionOpResult{OK: false, Error: "subscription scheduler unavailable"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultSubSyncAllTimeout)
	defer cancel()
	res, _, err := sched.TriggerNow(ctx, "")
	if err != nil {
		return mustMarshalJSON(subscriptionOpResult{
			OK:    false,
			Sync:  toSyncSummary(res),
			Error: profiles.RedactError(err),
		})
	}
	return mustMarshalJSON(subscriptionOpResult{
		OK:   true,
		Sync: toSyncSummary(res),
	})
}

// RemoveSubscription deletes a subscription entry and optionally removes all
// profiles imported by that subscription.
func (c *Controller) RemoveSubscription(id string, deleteProfiles bool) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	subID := strings.TrimSpace(id)
	if subID == "" {
		return subscriptions.ErrSubscriptionNotFound
	}

	c.storeMu.RLock()
	ss := c.settingsStore
	ps := c.store
	sched := c.scheduler
	c.storeMu.RUnlock()
	if ss == nil || ps == nil {
		return errors.New("mobile: stores unavailable")
	}

	doRemove := func() error {
		snap := c.engine.Snapshot()
		sessionActive := snap.State == core.StateStarting || snap.State == core.StateRunning || snap.State == core.StateStopping

		var toDelete []string
		if deleteProfiles {
			for _, meta := range ps.List() {
				if meta.SubscriptionID == subID {
					if sessionActive && snap.ProfileID == meta.ID {
						return errors.New("mobile: disconnect active session before removing subscription profiles")
					}
					toDelete = append(toDelete, meta.ID)
				}
			}
		}

		found := false
		_, err := ss.Update(func(s *settings.Settings) error {
			kept := make([]settings.SubscriptionMeta, 0, len(s.Subscriptions))
			for _, sub := range s.Subscriptions {
				if sub.ID == subID {
					found = true
					continue
				}
				kept = append(kept, sub)
			}
			if !found {
				return subscriptions.ErrSubscriptionNotFound
			}
			s.Subscriptions = kept
			for _, pid := range toDelete {
				if s.SelectedProfileID == pid {
					s.SelectedProfileID = ""
				}
			}
			return nil
		})
		if err != nil {
			return errors.New(profiles.RedactError(err))
		}

		var delErrs []error
		for _, pid := range toDelete {
			if derr := ps.Delete(pid); derr != nil && !errors.Is(derr, profiles.ErrProfileNotFound) {
				delErrs = append(delErrs, fmt.Errorf("mobile: delete profile %s: %w", pid, derr))
			}
		}
		if err := errors.Join(delErrs...); err != nil {
			return errors.New(profiles.RedactError(err))
		}
		return nil
	}

	if sched != nil {
		return sched.WithSubscriptionLock(subID, true, doRemove)
	}
	return doRemove()
}

type updateCheckResult struct {
	OK      bool                 `json:"ok"`
	Release *updater.ReleaseInfo `json:"release,omitempty"`
	Error   string               `json:"error,omitempty"`
}

type updateDownloadResult struct {
	OK    bool   `json:"ok"`
	Path  string `json:"path,omitempty"`
	Error string `json:"error,omitempty"`
}

func (c *Controller) newUpdateChecker() *updater.Checker {
	c.storeMu.RLock()
	ss := c.settingsStore
	hc := c.httpClient
	c.storeMu.RUnlock()

	var repo, endpoint string
	if ss != nil {
		cfg := ss.Get()
		repo = cfg.UpdateRepo
		endpoint = cfg.UpdateEndpoint
	}
	chk := updater.NewChecker(repo, endpoint, hc)
	chk.TargetOS = "android"
	chk.TargetArch = "arm64"
	chk.AssetKind = "android"
	return chk
}

// CheckForUpdateJSON checks GitHub Releases (or configured custom endpoint)
// for a newer Android arm64 APK release.
func (c *Controller) CheckForUpdateJSON(currentVersion string) string {
	if c == nil {
		return mustMarshalJSON(updateCheckResult{OK: false, Error: "controller is nil"})
	}
	ver := strings.TrimSpace(currentVersion)
	if ver == "" {
		ver = VersionString
	}
	chk := c.newUpdateChecker()
	ctx, cancel := context.WithTimeout(context.Background(), defaultUpdateCheckTimeout)
	defer cancel()

	info, err := chk.Check(ctx, ver)
	if err != nil {
		return mustMarshalJSON(updateCheckResult{
			OK:    false,
			Error: profiles.RedactError(err),
		})
	}

	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss != nil {
		_, _ = ss.Update(func(s *settings.Settings) error {
			s.LastUpdateCheck = time.Now().UTC()
			return nil
		})
	}
	return mustMarshalJSON(updateCheckResult{
		OK:      true,
		Release: info,
	})
}

// DownloadUpdateJSON downloads the release APK specified by releaseJSON into
// destDir and strictly verifies its SHA-256 digest against SHA256SUMS.
func (c *Controller) DownloadUpdateJSON(releaseJSON, destDir string) string {
	if c == nil {
		return mustMarshalJSON(updateDownloadResult{OK: false, Error: "controller is nil"})
	}
	var info updater.ReleaseInfo
	if err := json.Unmarshal([]byte(releaseJSON), &info); err != nil {
		return mustMarshalJSON(updateDownloadResult{
			OK:    false,
			Error: fmt.Sprintf("mobile: invalid release JSON: %s", profiles.RedactError(err)),
		})
	}
	// Also accept wrapped CheckForUpdateJSON payloads {"ok":true,"release":{...}}.
	if info.AssetURL == "" && info.Version == "" {
		var wrapped updateCheckResult
		if err := json.Unmarshal([]byte(releaseJSON), &wrapped); err == nil && wrapped.Release != nil {
			info = *wrapped.Release
		}
	}

	chk := c.newUpdateChecker()
	ctx, cancel := context.WithTimeout(context.Background(), defaultUpdateDLTimeout)
	defer cancel()

	stagedPath, err := chk.DownloadAndVerify(ctx, &info, destDir, nil)
	if err != nil {
		return mustMarshalJSON(updateDownloadResult{
			OK:    false,
			Error: profiles.RedactError(err),
		})
	}
	return mustMarshalJSON(updateDownloadResult{
		OK:   true,
		Path: stagedPath,
	})
}

// setHTTPClientForTest swaps the HTTP client used by subscriptions and updater
// and restarts the scheduler with the new client (for unit tests).
func (c *Controller) setHTTPClientForTest(hc *http.Client) error {
	c.storeMu.Lock()
	defer c.storeMu.Unlock()
	c.httpClient = hc
	if c.settingsStore != nil && c.store != nil {
		newSched, err := c.newSchedulerLocked(c.settingsStore, c.store)
		if err != nil {
			return err
		}
		old := c.scheduler
		c.scheduler = newSched
		if old != nil {
			_ = old.Close()
		}
	}
	return nil
}

// Close shuts down any active VPN session, cancels diagnostics, stops the
// subscription scheduler, and releases controller resources cleanly.
func (c *Controller) Close() error {
	if c == nil {
		return nil
	}
	var closeErr error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()

		c.CancelDiagnose()

		c.storeMu.Lock()
		sched := c.scheduler
		c.scheduler = nil
		c.storeMu.Unlock()
		if sched != nil {
			_ = sched.Close()
		}

		closeErr = c.Stop()
		c.mu.Lock()
		tr := c.activeTracker
		c.activeTracker = nil
		c.activeSessionID = 0
		c.nativeFilter = androidPackageFilter{}
		c.mu.Unlock()
		if tr != nil {
			tr.ResetAll()
		}
		if c.unsubEvents != nil {
			c.unsubEvents()
		}
		close(c.quitCh)
		<-c.eventDone
		if c.samplerDone != nil {
			<-c.samplerDone
		}
	})
	return closeErr
}

func mustMarshalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"error":"marshal failed"}`
	}
	return string(b)
}
