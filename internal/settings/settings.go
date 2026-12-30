// Package settings provides persistent, schema-versioned application settings
// shared across protoM desktop GUI, desktop CLI, and mobile clients.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// SchemaVersion is the current JSON schema version for settings.json.
const SchemaVersion = 1

// FileName is the settings file name written inside the configured directory.
const FileName = "settings.json"

// DefaultUpdateRepo is the default GitHub owner/repo checked for updates.
const DefaultUpdateRepo = "dracula-q/protoM-client"

// LegacyUpdateRepo was the default repository shipped by early client builds
// before the repository was renamed. It no longer exists on GitHub, so any
// persisted copy would make every update check fail with HTTP 404 forever;
// settings normalization migrates it to the current default.
const LegacyUpdateRepo = "protom-vpn/protom"

// Supported connection modes.
const (
	ModeLocal       = "local"
	ModeSystemProxy = "system-proxy"
	ModeTUN         = "tun"
)

// Supported UI languages.
const (
	LangAuto = "auto"
	LangEN   = "en"
	LangRU   = "ru"
)

// Supported UI color themes.
const (
	ThemeDark  = "dark"
	ThemeLight = "light"
)

// Supported remote rule-set mirror modes.
const (
	RuleSetMirrorDirect         = "direct"
	RuleSetMirrorJSDelivrFastly = "jsdelivr_fastly"
	RuleSetMirrorJSDelivrCF     = "jsdelivr_cf"
)

// Supported TUN MTU bounds (bytes). The same bounds are accepted by the desktop
// GUI/CLI, the Android VpnService builder, the privileged TUN helper, and the
// Go packet stack.
const (
	DefaultMTU = 1500
	MinMTU     = 576
	MaxMTU     = 65535

	// DefaultDesktopTunMTU preserves the effective TUN MTU used by the desktop
	// GUI/CLI before an explicit desktop MTU setting existed. settings.MTU kept
	// its cross-platform/Android default of 1500; desktop settings use the
	// separate DesktopTunMTU field and only switch away from 1400 after an
	// explicit user choice.
	DefaultDesktopTunMTU = 1400
)

// Supported split-tunnel routing modes (aligned with core.SplitTunnelMode).
const (
	SplitTunnelDisabled = "disabled"
	SplitTunnelExclude  = "exclude"
	SplitTunnelInclude  = "include"
	// Aliases also accepted during normalization/validation.
	SplitTunnelOff    = "off"
	SplitTunnelBypass = "bypass"
	SplitTunnelOnly   = "only"
)

var (
	// ErrSchemaUnsupported is returned when settings.json uses an unknown version.
	ErrSchemaUnsupported = errors.New("settings: unsupported schema version")
	// ErrInvalidMode is returned when SelectedMode is not recognized.
	ErrInvalidMode = errors.New("settings: invalid selected mode")
	// ErrInvalidLanguage is returned when Language is not recognized.
	ErrInvalidLanguage = errors.New("settings: invalid language")
	// ErrInvalidTheme is returned by ValidateTheme when an explicit theme value is not recognized.
	ErrInvalidTheme = errors.New("settings: invalid theme")
	// ErrInvalidRuleSetMirror is returned when RuleSetMirror is not recognized.
	ErrInvalidRuleSetMirror = errors.New("settings: invalid rule set mirror")
	// ErrInvalidSplitTunnelMode is returned when SplitTunnel.Mode is not recognized.
	ErrInvalidSplitTunnelMode = errors.New("settings: invalid split tunnel mode")
	// ErrInvalidMTU is returned when MTU is outside MinMTU..MaxMTU.
	ErrInvalidMTU = errors.New("settings: invalid TUN MTU")
)

// SplitTunnelSettings holds per-domain, per-CIDR, and per-app split-tunnel rules.
type SplitTunnelSettings struct {
	Mode       string   `json:"mode"`
	DomainMode string   `json:"domain_mode,omitempty"` // Independent Android mode; absent in legacy/shared desktop settings.
	Domains    []string `json:"domains,omitempty"`
	CIDRs      []string `json:"cidrs,omitempty"`
	Apps       []string `json:"apps,omitempty"`
}

// Clone returns a deep copy of s.
func (s SplitTunnelSettings) Clone() SplitTunnelSettings {
	return SplitTunnelSettings{
		Mode:       s.Mode,
		DomainMode: s.DomainMode,
		Domains:    slices.Clone(s.Domains),
		CIDRs:      slices.Clone(s.CIDRs),
		Apps:       slices.Clone(s.Apps),
	}
}

// SubscriptionMeta stores persistent metadata and usage counters for a remote
// profile subscription feed.
type SubscriptionMeta struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	URL           string    `json:"url"`
	AutoUpdate    bool      `json:"auto_update"`
	IntervalHours int       `json:"interval_hours"`
	LastUpdated   time.Time `json:"last_updated,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
	Upload        int64     `json:"upload,omitempty"`
	Download      int64     `json:"download,omitempty"`
	Total         int64     `json:"total,omitempty"`
	Expire        int64     `json:"expire,omitempty"`
}

// Settings holds persisted cross-platform application preferences.
type Settings struct {
	Version           int                 `json:"version"`
	SelectedProfileID string              `json:"selected_profile_id,omitempty"`
	SelectedMode      string              `json:"selected_mode"`
	Autostart         bool                `json:"autostart"`
	AutoConnect       bool                `json:"auto_connect"`
	MinimizeToTray    bool                `json:"minimize_to_tray"`
	KillSwitch        bool                `json:"kill_switch"`
	MTU               int                 `json:"mtu,omitempty"`
	DesktopTunMTU     int                 `json:"desktop_tun_mtu,omitempty"`
	Language          string              `json:"language"`
	Theme             string              `json:"theme,omitempty"`
	RuleSetMirror     string              `json:"rule_set_mirror,omitempty"`
	SplitTunnel       SplitTunnelSettings `json:"split_tunnel"`
	Subscriptions     []SubscriptionMeta  `json:"subscriptions,omitempty"`
	AutoUpdateCheck   bool                `json:"auto_update_check"`
	UpdateRepo        string              `json:"update_repo"`
	UpdateEndpoint    string              `json:"update_endpoint,omitempty"`
	SkippedVersion    string              `json:"skipped_version,omitempty"`
	LastUpdateCheck   time.Time           `json:"last_update_check,omitempty"`
	Workspace         WorkspaceSettings   `json:"workspace"`
	Shoroh            ShorohSettings      `json:"mascot"`
}

// UnmarshalJSON losslessly migrates legacy "shoroh" settings into the new "mascot"
// key while preserving every user preference and default-true booleans (A2).
func (s *Settings) UnmarshalJSON(data []byte) error {
	type settingsAlias Settings
	aux := (*settingsAlias)(s)
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err == nil {
		_, hasMascot := raw["mascot"]
		if !hasMascot {
			if legacyRaw, hasShoroh := raw["shoroh"]; hasShoroh && len(legacyRaw) > 0 {
				migrated := DefaultShorohSettings()
				if err := json.Unmarshal(legacyRaw, &migrated); err != nil {
					return err
				}
				s.Shoroh = migrated
			}
		}
	}
	return nil
}

// Default returns a Settings value populated with schema defaults.
func Default() Settings {
	return Settings{
		Version:         SchemaVersion,
		SelectedMode:    ModeLocal,
		Language:        LangAuto,
		Theme:           ThemeDark,
		MTU:             DefaultMTU,
		RuleSetMirror:   RuleSetMirrorDirect,
		SplitTunnel:     SplitTunnelSettings{Mode: SplitTunnelDisabled},
		AutoUpdateCheck: true,
		UpdateRepo:      DefaultUpdateRepo,
		Workspace:       DefaultWorkspaceSettings(),
		Shoroh:          DefaultShorohSettings(),
	}
}

// Clone returns a deep copy of s so callers cannot mutate shared slices.
func (s Settings) Clone() Settings {
	cp := s
	cp.SplitTunnel = s.SplitTunnel.Clone()
	cp.Subscriptions = slices.Clone(s.Subscriptions)
	cp.Workspace = s.Workspace.Clone()
	return cp
}

// NormalizeAndValidate applies default values to empty optional fields and
// validates enum fields and schema version.
func (s *Settings) NormalizeAndValidate() error {
	if s.Version == 0 {
		s.Version = SchemaVersion
	}
	if s.Version < 1 || s.Version > SchemaVersion {
		return fmt.Errorf("%w: got %d, supported <= %d", ErrSchemaUnsupported, s.Version, SchemaVersion)
	}

	s.SelectedProfileID = strings.TrimSpace(s.SelectedProfileID)

	if s.MTU == 0 {
		s.MTU = DefaultMTU
	}
	if _, err := ValidateMTU(s.MTU); err != nil {
		return err
	}
	if s.DesktopTunMTU != 0 {
		if _, err := ValidateMTU(s.DesktopTunMTU); err != nil {
			return err
		}
	}

	mode := strings.ToLower(strings.TrimSpace(s.SelectedMode))
	if mode == "" {
		mode = ModeLocal
	}
	switch mode {
	case ModeLocal, ModeSystemProxy, ModeTUN:
		s.SelectedMode = mode
	default:
		return fmt.Errorf("%w: %q", ErrInvalidMode, s.SelectedMode)
	}

	lang := strings.ToLower(strings.TrimSpace(s.Language))
	if lang == "" {
		lang = LangAuto
	}
	switch lang {
	case LangAuto, LangEN, LangRU:
		s.Language = lang
	default:
		return fmt.Errorf("%w: %q", ErrInvalidLanguage, s.Language)
	}

	s.Theme = NormalizeTheme(s.Theme)

	if strings.TrimSpace(s.RuleSetMirror) == "" {
		s.RuleSetMirror = RuleSetMirrorDirect
	} else {
		mirror, err := ValidateRuleSetMirror(s.RuleSetMirror)
		if err != nil {
			return err
		}
		s.RuleSetMirror = mirror
	}

	stMode := strings.ToLower(strings.TrimSpace(s.SplitTunnel.Mode))
	if stMode == "" {
		stMode = SplitTunnelDisabled
	}
	switch stMode {
	case SplitTunnelDisabled, SplitTunnelExclude, SplitTunnelInclude, SplitTunnelOff, SplitTunnelBypass, SplitTunnelOnly:
		s.SplitTunnel.Mode = stMode
	default:
		return fmt.Errorf("%w: %q", ErrInvalidSplitTunnelMode, s.SplitTunnel.Mode)
	}
	switch mode := strings.ToLower(strings.TrimSpace(s.SplitTunnel.DomainMode)); mode {
	case "", SplitTunnelDisabled, SplitTunnelExclude, SplitTunnelInclude:
		s.SplitTunnel.DomainMode = mode
	default:
		return fmt.Errorf("%w (domain_mode): %q", ErrInvalidSplitTunnelMode, s.SplitTunnel.DomainMode)
	}

	s.UpdateRepo = strings.TrimSpace(s.UpdateRepo)
	if s.UpdateRepo == "" || s.UpdateRepo == LegacyUpdateRepo {
		s.UpdateRepo = DefaultUpdateRepo
	}
	s.UpdateEndpoint = strings.TrimSpace(s.UpdateEndpoint)
	s.SkippedVersion = strings.TrimSpace(s.SkippedVersion)

	for i := range s.Subscriptions {
		s.Subscriptions[i].ID = strings.TrimSpace(s.Subscriptions[i].ID)
		s.Subscriptions[i].Name = strings.TrimSpace(s.Subscriptions[i].Name)
		s.Subscriptions[i].URL = strings.TrimSpace(s.Subscriptions[i].URL)
		if s.Subscriptions[i].IntervalHours < 0 {
			s.Subscriptions[i].IntervalHours = 0
		}
	}

	if err := s.Workspace.NormalizeAndValidate(); err != nil {
		return err
	}
	if err := s.Shoroh.NormalizeAndValidate(); err != nil {
		return err
	}

	return nil
}

// NormalizeTheme returns ThemeLight when raw is "light" (case-insensitive) and
// safely falls back to ThemeDark ("dark") for empty or unrecognized values.
func NormalizeTheme(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), ThemeLight) {
		return ThemeLight
	}
	return ThemeDark
}

// ValidateTheme validates an explicitly supplied theme identifier ("dark" or "light").
func ValidateTheme(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ThemeDark:
		return ThemeDark, nil
	case ThemeLight:
		return ThemeLight, nil
	default:
		return "", fmt.Errorf("%w: %q (must be dark or light)", ErrInvalidTheme, raw)
	}
}

// ValidateMTU validates an explicitly supplied TUN MTU in bytes.
func ValidateMTU(mtu int) (int, error) {
	if mtu < MinMTU || mtu > MaxMTU {
		return 0, fmt.Errorf("%w: %d (must be between %d and %d)", ErrInvalidMTU, mtu, MinMTU, MaxMTU)
	}
	return mtu, nil
}

// EffectiveDesktopTunMTU returns the desktop TUN MTU to use. Settings without
// an explicit desktop value (including legacy settings that only serialized the
// shared MTU=1500 default) keep the historical desktop default of 1400 bytes.
func (s Settings) EffectiveDesktopTunMTU() int {
	if s.DesktopTunMTU > 0 {
		return s.DesktopTunMTU
	}
	return DefaultDesktopTunMTU
}

// NormalizeRuleSetMirror returns a canonical RuleSetMirror identifier
// ("direct", "jsdelivr_fastly", or "jsdelivr_cf"), falling back to "direct"
// for empty or unrecognized inputs.
func NormalizeRuleSetMirror(raw string) string {
	if m, err := ValidateRuleSetMirror(raw); err == nil {
		return m
	}
	return RuleSetMirrorDirect
}

// ValidateRuleSetMirror validates an explicitly supplied remote rule-set mirror
// identifier ("direct", "jsdelivr_fastly", or "jsdelivr_cf").
func ValidateRuleSetMirror(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RuleSetMirrorDirect, "github":
		return RuleSetMirrorDirect, nil
	case RuleSetMirrorJSDelivrFastly, "fastly":
		return RuleSetMirrorJSDelivrFastly, nil
	case RuleSetMirrorJSDelivrCF, "cf", "cloudflare", "testingcf":
		return RuleSetMirrorJSDelivrCF, nil
	default:
		return "", fmt.Errorf("%w: %q (must be direct, jsdelivr_fastly, or jsdelivr_cf)", ErrInvalidRuleSetMirror, raw)
	}
}

// Store manages thread-safe access and atomic persistence for Settings.
type Store struct {
	mu         sync.RWMutex
	dir        string
	path       string
	memoryOnly bool
	current    Settings
}

// Open initializes a Settings store in dir.
// When memoryOnly is true or dir is empty, Store operates strictly in memory
// and NEVER creates directories or touches settings.json on disk.
func Open(dir string, memoryOnly bool) (*Store, error) {
	dir = strings.TrimSpace(dir)
	if memoryOnly || dir == "" {
		return &Store{
			memoryOnly: true,
			current:    Default(),
		}, nil
	}

	st := &Store{
		dir:        dir,
		path:       filepath.Join(dir, FileName),
		memoryOnly: false,
		current:    Default(),
	}

	if _, err := os.Stat(st.path); err == nil {
		unlock, lerr := st.lockShared()
		if lerr != nil {
			return nil, lerr
		}
		err = st.loadFromDiskLocked()
		unlock()
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("settings: stat %s: %w", FileName, err)
	}
	return st, nil
}

// MemoryOnly reports whether this Store never reads from or writes to disk.
func (s *Store) MemoryOnly() bool {
	return s.memoryOnly
}

// Path returns the path to settings.json, or "" in memory-only mode.
func (s *Store) Path() string {
	return s.path
}

// Get returns a deep copy of the current Settings.
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current.Clone()
}

// Reload re-reads settings.json from disk for persistent stores.
// In memory-only mode it returns the current in-memory settings without touching disk.
func (s *Store) Reload() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.memoryOnly {
		return s.current.Clone(), nil
	}
	if _, err := os.Stat(s.dir); err == nil {
		unlock, lerr := s.lockShared()
		if lerr != nil {
			return Settings{}, lerr
		}
		defer unlock()
	}
	if err := s.loadFromDiskLocked(); err != nil {
		return Settings{}, err
	}
	return s.current.Clone(), nil
}

// Update passes a deep copy of the latest Settings (reloaded from disk under
// an inter-process lock for persistent stores) to fn. If fn returns nil,
// the modified Settings are validated, persisted atomically (unless memory-only),
// committed in memory, and returned as a deep copy.
// If fn or persistence fails, the previous state remains unchanged.
func (s *Store) Update(fn func(*Settings) error) (Settings, error) {
	if fn == nil {
		return s.Get(), nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var candidate Settings
	if !s.memoryOnly {
		unlock, err := s.lockExclusive()
		if err != nil {
			return Settings{}, err
		}
		defer unlock()

		loaded, err := s.readFromDiskLocked()
		if err != nil {
			return Settings{}, err
		}
		candidate = loaded.Clone()
	} else {
		candidate = s.current.Clone()
	}

	if err := fn(&candidate); err != nil {
		return Settings{}, err
	}
	if err := candidate.NormalizeAndValidate(); err != nil {
		return Settings{}, err
	}

	if !s.memoryOnly {
		data, err := json.MarshalIndent(candidate, "", "  ")
		if err != nil {
			return Settings{}, fmt.Errorf("settings: encode json: %w", err)
		}
		data = append(data, '\n')
		if err := writeFileAtomic(s.path, data, 0o600); err != nil {
			return Settings{}, fmt.Errorf("settings: persist: %w", err)
		}
	}

	s.current = candidate.Clone()
	return s.current.Clone(), nil
}

func (s *Store) loadFromDiskLocked() error {
	loaded, err := s.readFromDiskLocked()
	if err != nil {
		return err
	}
	s.current = loaded.Clone()
	return nil
}

func (s *Store) readFromDiskLocked() (Settings, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), nil
		}
		return Settings{}, fmt.Errorf("settings: read %s: %w", FileName, err)
	}

	loaded := Default()
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return Settings{}, fmt.Errorf("settings: parse %s: %w", FileName, err)
	}
	if err := loaded.NormalizeAndValidate(); err != nil {
		return Settings{}, err
	}
	return loaded, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".settings-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
