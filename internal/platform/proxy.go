// Package platform provides OS-specific integrations for protoM clients:
// system proxy management with crash-safe recovery journaling, local-only
// control IPC, and TUN device/route/DNS lifecycle management.
package platform

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sentinel errors returned by platform operations.
var (
	// ErrUnsupported indicates the current OS or desktop environment does not
	// support the requested platform feature.
	ErrUnsupported = errors.New("platform: unsupported on this system")

	// ErrProxyConflict indicates that the OS system proxy settings were modified
	// externally while protoM was running. The user's newer settings are preserved.
	ErrProxyConflict = errors.New("platform: system proxy was modified externally; preserving user settings")

	// ErrProxyLocked indicates another protoM instance already holds the
	// exclusive system proxy lock.
	ErrProxyLocked = errors.New("platform: another instance holds the system proxy lock")

	// ErrProxyVerifyFailed indicates reading back the OS proxy state after a
	// write did not match the requested state.
	ErrProxyVerifyFailed = errors.New("platform: system proxy state did not match after write")
)

// ProxyMode describes the OS system proxy operating mode.
type ProxyMode string

const (
	ProxyModeNone   ProxyMode = "none"
	ProxyModeManual ProxyMode = "manual"
	ProxyModePAC    ProxyMode = "pac"
	ProxyModeAuto   ProxyMode = "auto"
)

// ProxyEndpoint is a host:port pair for a single proxy protocol.
type ProxyEndpoint struct {
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"`
}

// IsZero reports whether the endpoint is unset.
func (e ProxyEndpoint) IsZero() bool {
	return strings.TrimSpace(e.Host) == "" && e.Port == 0
}

// String formats host:port, or empty when unset.
func (e ProxyEndpoint) String() string {
	if e.IsZero() {
		return ""
	}
	return net.JoinHostPort(strings.TrimSpace(e.Host), strconv.Itoa(e.Port))
}

// ParseProxyEndpoint parses a "host:port" string into a ProxyEndpoint.
func ParseProxyEndpoint(addr string) (ProxyEndpoint, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ProxyEndpoint{}, nil
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return ProxyEndpoint{}, fmt.Errorf("invalid proxy endpoint %q: %w", addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return ProxyEndpoint{}, fmt.Errorf("invalid proxy port in %q", addr)
	}
	return ProxyEndpoint{Host: host, Port: port}, nil
}

// ProxyState captures the complete OS system proxy configuration needed to
// apply, verify, detect conflicts, and losslessly restore user settings.
type ProxyState struct {
	Enabled    bool          `json:"enabled"`
	Mode       ProxyMode     `json:"mode"`
	HTTP       ProxyEndpoint `json:"http,omitempty"`
	HTTPS      ProxyEndpoint `json:"https,omitempty"`
	FTP        ProxyEndpoint `json:"ftp,omitempty"`
	SOCKS      ProxyEndpoint `json:"socks,omitempty"`
	Bypass     []string      `json:"bypass,omitempty"`
	PACURL     string        `json:"pac_url,omitempty"`
	AutoDetect bool          `json:"auto_detect,omitempty"`
	// RawServer optionally preserves a verbatim OS proxy server string (such as
	// Windows WinINet per-protocol lists) for lossless restore.
	RawServer string `json:"raw_server,omitempty"`
	// Extra carries optional OS-specific per-connection metadata (e.g. Windows
	// RAS connectoid snapshots) needed for lossless restore without affecting
	// cross-platform fields.
	Extra map[string]string `json:"extra,omitempty"`
}

// Normalize returns a canonical copy of s for stable comparison and persistence.
func (s ProxyState) Normalize() ProxyState {
	out := s
	if out.Mode == "" {
		if out.Enabled {
			switch {
			case strings.TrimSpace(out.PACURL) != "":
				out.Mode = ProxyModePAC
			case out.AutoDetect:
				out.Mode = ProxyModeAuto
			default:
				out.Mode = ProxyModeManual
			}
		} else {
			out.Mode = ProxyModeNone
		}
	}
	if out.Mode == ProxyModeNone {
		out.Enabled = false
	} else {
		out.Enabled = true
	}
	out.HTTP.Host = strings.TrimSpace(out.HTTP.Host)
	out.HTTPS.Host = strings.TrimSpace(out.HTTPS.Host)
	out.FTP.Host = strings.TrimSpace(out.FTP.Host)
	out.SOCKS.Host = strings.TrimSpace(out.SOCKS.Host)
	out.PACURL = strings.TrimSpace(out.PACURL)
	out.RawServer = strings.TrimSpace(out.RawServer)

	if len(s.Bypass) > 0 {
		cleaned := make([]string, 0, len(s.Bypass))
		for _, item := range s.Bypass {
			item = strings.TrimSpace(item)
			if item != "" {
				cleaned = append(cleaned, item)
			}
		}
		if len(cleaned) > 0 {
			out.Bypass = cleaned
		} else {
			out.Bypass = nil
		}
	} else {
		out.Bypass = nil
	}
	if len(s.Extra) > 0 {
		out.Extra = make(map[string]string, len(s.Extra))
		for k, v := range s.Extra {
			out.Extra[k] = v
		}
	} else {
		out.Extra = nil
	}
	return out
}

// Equal reports whether a and b represent the same effective proxy state.
func (s ProxyState) Equal(other ProxyState) bool {
	a := s.Normalize()
	b := other.Normalize()
	if a.Enabled != b.Enabled || a.Mode != b.Mode || a.AutoDetect != b.AutoDetect || a.PACURL != b.PACURL {
		return false
	}
	if a.Mode == ProxyModeNone {
		return true
	}
	if a.Mode == ProxyModePAC || a.Mode == ProxyModeAuto {
		return true
	}
	if a.HTTP != b.HTTP || a.HTTPS != b.HTTPS || a.FTP != b.FTP || a.SOCKS != b.SOCKS {
		return false
	}
	if a.RawServer != "" && b.RawServer != "" && a.RawServer != b.RawServer {
		return false
	}
	return equalBypass(a.Bypass, b.Bypass)
}

func equalBypass(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	ac := make([]string, len(a))
	bc := make([]string, len(b))
	for i := range a {
		ac[i] = strings.ToLower(strings.TrimSpace(a[i]))
		bc[i] = strings.ToLower(strings.TrimSpace(b[i]))
	}
	slices.Sort(ac)
	slices.Sort(bc)
	return slices.Equal(ac, bc)
}

// DefaultProxyBypass lists local addresses that should never be routed through
// a system HTTP/SOCKS proxy.
var DefaultProxyBypass = []string{
	"localhost",
	"127.0.0.0/8",
	"::1",
}

// ManualProxyState builds a manual ProxyState from HTTP and/or SOCKS endpoints.
func ManualProxyState(httpAddr, socksAddr string, bypass []string) (ProxyState, error) {
	httpEP, err := ParseProxyEndpoint(httpAddr)
	if err != nil {
		return ProxyState{}, err
	}
	socksEP, err := ParseProxyEndpoint(socksAddr)
	if err != nil {
		return ProxyState{}, err
	}
	if httpEP.IsZero() && socksEP.IsZero() {
		return ProxyState{}, errors.New("platform: at least one HTTP or SOCKS proxy endpoint is required")
	}
	if len(bypass) == 0 {
		bypass = DefaultProxyBypass
	}
	st := ProxyState{
		Enabled: true,
		Mode:    ProxyModeManual,
		HTTP:    httpEP,
		HTTPS:   httpEP,
		FTP:     httpEP,
		SOCKS:   socksEP,
		Bypass:  slices.Clone(bypass),
	}
	return st.Normalize(), nil
}

// SystemProxyDriver abstracts OS-level system proxy reads and writes so all
// journaling, verification, conflict detection, and crash-recovery logic can
// be tested without modifying the host OS.
type SystemProxyDriver interface {
	Supported() error
	ReadState() (ProxyState, error)
	WriteState(state ProxyState) error
}

// MultiMechanismProxyDriver is an optional interface implemented by
// SystemProxyDriver backends that control multiple independent OS proxy
// mechanisms (such as Linux sessions with both GNOME gsettings and KDE
// kconfig). Each mechanism is snapshotted, applied, verified, conflict-checked,
// and restored independently so one mechanism never clobbers another.
type MultiMechanismProxyDriver interface {
	SystemProxyDriver
	ReadMechanismStates() (map[string]ProxyState, error)
	WriteMechanismState(mechanism string, state ProxyState) error
}

// ProxyManager applies and restores OS system proxy settings safely using an
// exclusive inter-process lock file and an atomic crash-recovery journal.
type ProxyManager struct {
	stateDir string
	driver   SystemProxyDriver
	ownerID  string

	mu      sync.Mutex
	lock    *fileLock
	journal *ProxyJournal
	active  bool
}

// NewProxyManager constructs a ProxyManager persisting its recovery journal and
// exclusive lock inside stateDir. If driver is nil, the platform's default
// SystemProxyDriver is used.
func NewProxyManager(stateDir string, driver SystemProxyDriver) (*ProxyManager, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, errors.New("platform: stateDir is required for ProxyManager")
	}
	if driver == nil {
		driver = DefaultSystemProxyDriver()
	}
	ownerID, err := newOwnerID()
	if err != nil {
		return nil, fmt.Errorf("platform: generate owner id: %w", err)
	}
	return &ProxyManager{
		stateDir: stateDir,
		driver:   driver,
		ownerID:  ownerID,
	}, nil
}

func newOwnerID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// OwnerID returns the unique identifier assigned to this ProxyManager instance.
func (m *ProxyManager) OwnerID() string { return m.ownerID }

// JournalPath returns the path to the atomic recovery journal file.
func (m *ProxyManager) JournalPath() string { return proxyJournalPath(m.stateDir) }

// LockPath returns the path to the exclusive inter-process lock file.
func (m *ProxyManager) LockPath() string { return proxyLockPath(m.stateDir) }

// Supported reports whether the underlying driver supports system proxy changes.
func (m *ProxyManager) Supported() error { return m.driver.Supported() }

// Apply records the current OS proxy state to an atomic recovery journal before
// writing target, verifies the write by re-reading, and holds the exclusive
// lock until Restore completes.
func (m *ProxyManager) Apply(target ProxyState) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.driver.Supported(); err != nil {
		return err
	}
	target = target.Normalize()

	if m.lock == nil {
		lk, err := acquireFileLock(m.LockPath())
		if err != nil {
			return err
		}
		m.lock = lk
	}

	releaseOnErr := func() {
		if !m.active && m.lock != nil {
			_ = m.lock.Close()
			m.lock = nil
		}
	}

	// If a previous crashed instance left a stale journal behind, resolve it
	// before snapshotting original state so we never record our own stale proxy
	// as the user's original setting.
	if !m.active {
		if err := m.recoverStaleLocked(); err != nil && !errors.Is(err, ErrProxyConflict) {
			releaseOnErr()
			return fmt.Errorf("platform: recover stale proxy journal before apply: %w", err)
		}
	}

	if mm, ok := m.driver.(MultiMechanismProxyDriver); ok {
		return m.applyMultiLocked(mm, target, releaseOnErr)
	}

	var original ProxyState
	if m.active && m.journal != nil {
		original = m.journal.Original
	} else {
		var err error
		original, err = m.driver.ReadState()
		if err != nil {
			releaseOnErr()
			return fmt.Errorf("platform: read original system proxy state: %w", err)
		}
		original = original.Normalize()
	}

	j := &ProxyJournal{
		Version:   proxyJournalVersion,
		OwnerID:   m.ownerID,
		CreatedAt: time.Now().UTC(),
		Original:  original,
		Applied:   target,
	}
	if err := writeProxyJournal(m.JournalPath(), j); err != nil {
		releaseOnErr()
		return fmt.Errorf("platform: write proxy recovery journal: %w", err)
	}

	if err := m.driver.WriteState(target); err != nil {
		rollbackErr := m.rollbackAfterFailedApply(original)
		releaseOnErr()
		if rollbackErr != nil {
			return fmt.Errorf("platform: apply system proxy: %w (rollback also failed; recovery journal retained: %v)", err, rollbackErr)
		}
		return fmt.Errorf("platform: apply system proxy: %w", err)
	}

	verified, err := m.driver.ReadState()
	if err != nil {
		rollbackErr := m.rollbackAfterFailedApply(original)
		releaseOnErr()
		if rollbackErr != nil {
			return fmt.Errorf("platform: verify system proxy after write: %w (rollback also failed; recovery journal retained: %v)", err, rollbackErr)
		}
		return fmt.Errorf("platform: verify system proxy after write: %w", err)
	}
	if !verified.Equal(target) {
		rollbackErr := m.rollbackAfterFailedApply(original)
		releaseOnErr()
		if rollbackErr != nil {
			return fmt.Errorf("%w (rollback also failed; recovery journal retained: %v)", ErrProxyVerifyFailed, rollbackErr)
		}
		return ErrProxyVerifyFailed
	}

	m.journal = j
	m.active = true
	return nil
}

func (m *ProxyManager) applyMultiLocked(mm MultiMechanismProxyDriver, target ProxyState, releaseOnErr func()) error {
	var (
		origMap     map[string]ProxyState
		origPrimary ProxyState
	)
	if m.active && m.journal != nil && len(m.journal.MechanismOriginals) > 0 {
		origMap = cloneProxyStateMap(m.journal.MechanismOriginals)
		origPrimary = m.journal.Original
	} else {
		var err error
		origMap, err = mm.ReadMechanismStates()
		if err != nil {
			releaseOnErr()
			return fmt.Errorf("platform: read original system proxy state: %w", err)
		}
		if len(origMap) == 0 {
			releaseOnErr()
			return fmt.Errorf("%w: no active proxy mechanisms", ErrUnsupported)
		}
		for k, v := range origMap {
			origMap[k] = v.Normalize()
		}
		if kde, ok := origMap["kde"]; ok {
			origPrimary = kde
		} else {
			mechs := sortedMechanismKeys(origMap)
			origPrimary = origMap[mechs[0]]
		}
	}

	mechs := sortedMechanismKeys(origMap)
	appliedMap := make(map[string]ProxyState, len(origMap))
	for _, mech := range mechs {
		appliedMap[mech] = target
	}

	j := &ProxyJournal{
		Version:            proxyJournalVersion,
		OwnerID:            m.ownerID,
		CreatedAt:          time.Now().UTC(),
		Original:           origPrimary,
		Applied:            target,
		MechanismOriginals: origMap,
		MechanismApplied:   appliedMap,
	}
	if err := writeProxyJournal(m.JournalPath(), j); err != nil {
		releaseOnErr()
		return fmt.Errorf("platform: write proxy recovery journal: %w", err)
	}

	written := make([]string, 0, len(mechs))
	for _, mech := range mechs {
		written = append(written, mech)
		if err := mm.WriteMechanismState(mech, target); err != nil {
			rollbackErr := m.rollbackMultiAfterFailedApply(mm, origMap, written)
			releaseOnErr()
			if rollbackErr != nil {
				return fmt.Errorf("platform: apply system proxy (%s): %w (rollback also failed; recovery journal retained: %v)", mech, err, rollbackErr)
			}
			return fmt.Errorf("platform: apply system proxy (%s): %w", mech, err)
		}
	}

	verifiedMap, err := mm.ReadMechanismStates()
	if err != nil {
		rollbackErr := m.rollbackMultiAfterFailedApply(mm, origMap, mechs)
		releaseOnErr()
		if rollbackErr != nil {
			return fmt.Errorf("platform: verify system proxy after write: %w (rollback also failed; recovery journal retained: %v)", err, rollbackErr)
		}
		return fmt.Errorf("platform: verify system proxy after write: %w", err)
	}
	for _, mech := range mechs {
		cur, ok := verifiedMap[mech]
		if !ok || !cur.Equal(target) {
			rollbackErr := m.rollbackMultiAfterFailedApply(mm, origMap, mechs)
			releaseOnErr()
			if rollbackErr != nil {
				return fmt.Errorf("%w (%s) (rollback also failed; recovery journal retained: %v)", ErrProxyVerifyFailed, mech, rollbackErr)
			}
			return fmt.Errorf("%w: mechanism %s", ErrProxyVerifyFailed, mech)
		}
	}

	m.journal = j
	m.active = true
	return nil
}

func (m *ProxyManager) rollbackMultiAfterFailedApply(mm MultiMechanismProxyDriver, origMap map[string]ProxyState, mechs []string) error {
	var errs []error
	for _, mech := range mechs {
		if err := mm.WriteMechanismState(mech, origMap[mech]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", mech, err))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	curMap, err := mm.ReadMechanismStates()
	if err != nil {
		return err
	}
	for _, mech := range mechs {
		if cur, ok := curMap[mech]; !ok || !cur.Equal(origMap[mech]) {
			return fmt.Errorf("%w: mechanism %s", ErrProxyVerifyFailed, mech)
		}
	}
	_ = removeProxyJournal(m.JournalPath())
	return nil
}

func (m *ProxyManager) rollbackAfterFailedApply(original ProxyState) error {
	if err := m.driver.WriteState(original); err != nil {
		return err
	}
	if cur, err := m.driver.ReadState(); err != nil || !cur.Equal(original) {
		if err != nil {
			return err
		}
		return ErrProxyVerifyFailed
	}
	_ = removeProxyJournal(m.JournalPath())
	return nil
}

// Restore rolls back system proxy settings applied by this manager.
//
// If the current OS proxy state no longer matches the applied state (the user
// modified proxy settings externally while protoM was running), Restore leaves
// the user's new settings untouched, clears the journal, releases the lock, and
// returns ErrProxyConflict.
//
// If restoring the original state fails, the journal is preserved on disk for
// retry on next Stop or startup RecoverStale.
func (m *ProxyManager) Restore() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.lock == nil {
		lk, err := acquireFileLock(m.LockPath())
		if err != nil {
			return err
		}
		m.lock = lk
	}

	j := m.journal
	if j == nil {
		var err error
		j, err = readProxyJournal(m.JournalPath())
		if err != nil {
			if errors.Is(err, errJournalNotFound) {
				m.active = false
				if m.lock != nil {
					_ = m.lock.Close()
					m.lock = nil
				}
				return nil
			}
			_ = m.lock.Close()
			m.lock = nil
			return err
		}
	}

	err := m.restoreFromJournalLocked(j)
	if err == nil || errors.Is(err, ErrProxyConflict) {
		m.active = false
		m.journal = nil
		if m.lock != nil {
			_ = m.lock.Close()
			m.lock = nil
		}
	}
	return err
}

// RecoverStale checks for a recovery journal left behind by a previous crashed
// instance and restores the original OS proxy settings if protoM's applied
// settings are still in place.
func (m *ProxyManager) RecoverStale() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.active {
		return nil
	}
	lk, err := acquireFileLock(m.LockPath())
	if err != nil {
		return err
	}
	defer lk.Close()

	return m.recoverStaleLocked()
}

func (m *ProxyManager) recoverStaleLocked() error {
	j, err := readProxyJournal(m.JournalPath())
	if err != nil {
		if errors.Is(err, errJournalNotFound) {
			return nil
		}
		return err
	}
	if err := m.driver.Supported(); err != nil {
		return err
	}
	return m.restoreFromJournalLocked(j)
}

func (m *ProxyManager) restoreFromJournalLocked(j *ProxyJournal) error {
	if mm, ok := m.driver.(MultiMechanismProxyDriver); ok && len(j.MechanismOriginals) > 0 {
		return m.restoreMultiFromJournalLocked(mm, j)
	}
	current, err := m.driver.ReadState()
	if err != nil {
		return fmt.Errorf("platform: read system proxy for restore: %w", err)
	}
	if !current.Equal(j.Applied) {
		// User changed proxy settings while protoM was active or after a crash:
		// never clobber the user's choice.
		if rmErr := removeProxyJournal(m.JournalPath()); rmErr != nil {
			return fmt.Errorf("%w (failed to remove journal: %v)", ErrProxyConflict, rmErr)
		}
		return ErrProxyConflict
	}

	if err := m.driver.WriteState(j.Original); err != nil {
		return fmt.Errorf("platform: restore original system proxy: %w", err)
	}
	verified, err := m.driver.ReadState()
	if err != nil {
		return fmt.Errorf("platform: verify restored system proxy: %w", err)
	}
	if !verified.Equal(j.Original) {
		return fmt.Errorf("%w: restored proxy state mismatch", ErrProxyVerifyFailed)
	}
	if err := removeProxyJournal(m.JournalPath()); err != nil {
		return fmt.Errorf("platform: remove proxy recovery journal: %w", err)
	}
	return nil
}

func (m *ProxyManager) restoreMultiFromJournalLocked(mm MultiMechanismProxyDriver, j *ProxyJournal) error {
	curMap, err := mm.ReadMechanismStates()
	if err != nil {
		return fmt.Errorf("platform: read system proxy for restore: %w", err)
	}

	mechs := sortedMechanismKeys(j.MechanismOriginals)
	var (
		conflictMechs    []string
		restoredMechs    []string
		restoreErrs      []error
		remainingOrig    = make(map[string]ProxyState)
		remainingApplied = make(map[string]ProxyState)
	)

	appliedFor := func(mech string) ProxyState {
		if a, ok := j.MechanismApplied[mech]; ok {
			return a.Normalize()
		}
		return j.Applied.Normalize()
	}

	for _, mech := range mechs {
		orig := j.MechanismOriginals[mech].Normalize()
		applied := appliedFor(mech)
		cur, present := curMap[mech]
		if !present || !cur.Equal(applied) {
			// User modified this mechanism externally (or it is no longer active):
			// preserve the user's newer setting without clobbering it.
			conflictMechs = append(conflictMechs, mech)
			continue
		}
		if err := mm.WriteMechanismState(mech, orig); err != nil {
			restoreErrs = append(restoreErrs, fmt.Errorf("%s: %w", mech, err))
			remainingOrig[mech] = orig
			remainingApplied[mech] = applied
			continue
		}
		restoredMechs = append(restoredMechs, mech)
	}

	if len(restoredMechs) > 0 {
		verifiedMap, err := mm.ReadMechanismStates()
		if err != nil {
			restoreErrs = append(restoreErrs, fmt.Errorf("verify restored system proxy: %w", err))
			for _, mech := range restoredMechs {
				remainingOrig[mech] = j.MechanismOriginals[mech].Normalize()
				remainingApplied[mech] = appliedFor(mech)
			}
		} else {
			for _, mech := range restoredMechs {
				orig := j.MechanismOriginals[mech].Normalize()
				if got, ok := verifiedMap[mech]; !ok || !got.Equal(orig) {
					restoreErrs = append(restoreErrs, fmt.Errorf("%w: mechanism %s restored proxy state mismatch", ErrProxyVerifyFailed, mech))
					remainingOrig[mech] = orig
					remainingApplied[mech] = appliedFor(mech)
				}
			}
		}
	}

	if len(restoreErrs) > 0 {
		if len(remainingOrig) > 0 {
			updated := *j
			updated.MechanismOriginals = remainingOrig
			updated.MechanismApplied = remainingApplied
			if writeErr := writeProxyJournal(m.JournalPath(), &updated); writeErr == nil {
				*j = updated
			}
		}
		return fmt.Errorf("platform: restore original system proxy: %w", errors.Join(restoreErrs...))
	}

	if rmErr := removeProxyJournal(m.JournalPath()); rmErr != nil {
		if len(conflictMechs) > 0 {
			return fmt.Errorf("%w (%s) (failed to remove journal: %v)", ErrProxyConflict, strings.Join(conflictMechs, ", "), rmErr)
		}
		return fmt.Errorf("platform: remove proxy recovery journal: %w", rmErr)
	}
	if len(conflictMechs) > 0 {
		return fmt.Errorf("%w: %s", ErrProxyConflict, strings.Join(conflictMechs, ", "))
	}
	return nil
}

func sortedMechanismKeys(m map[string]ProxyState) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func cloneProxyStateMap(m map[string]ProxyState) map[string]ProxyState {
	out := make(map[string]ProxyState, len(m))
	for k, v := range m {
		out[k] = v.Normalize()
	}
	return out
}
