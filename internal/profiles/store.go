package profiles

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	config "github.com/dracula-q/protoM/apis/profile"
)

// SchemaVersion is the on-disk metadata schema version for profiles.json.
const SchemaVersion = 1

var (
	// ErrProfileNotFound is returned when no profile matches the requested ID.
	ErrProfileNotFound = errors.New("profiles: profile not found")
	// ErrProfileConflict is returned when Update or Delete detects that the
	// target profile was concurrently modified since this Store last observed it.
	ErrProfileConflict = errors.New("profiles: profile was modified concurrently")
	// ErrSchemaUnsupported is returned when profiles.json uses an unknown future version.
	ErrSchemaUnsupported = errors.New("profiles: unsupported schema version")
	// ErrServerNotFound is returned when no library server matches the requested ID.
	ErrServerNotFound = errors.New("profiles: server not found")
	// ErrRuleSetNotFound is returned when no RuleSet matches the requested ID.
	ErrRuleSetNotFound = errors.New("profiles: rule set not found")
	// ErrServerInUse is returned when deleting a referenced server without replacement or unlink.
	ErrServerInUse = errors.New("profiles: server is referenced by one or more profiles")
	// ErrRuleSetInUse is returned when deleting a referenced RuleSet without unlinking.
	ErrRuleSetInUse = errors.New("profiles: rule set is referenced by one or more profiles")
	// ErrBuiltinRuleSetProtected is returned when attempting to delete a built-in catalog RuleSet.
	ErrBuiltinRuleSetProtected = errors.New("profiles: built-in rule set cannot be deleted")
	// ErrLastServerOfActiveProfile guards against silently deleting the only server of an active profile.
	ErrLastServerOfActiveProfile = errors.New("profiles: refusing to remove last server of active profile without replacement")
	// ErrProfileRequiresServer is returned when a profile would be left with zero servers.
	ErrProfileRequiresServer = errors.New("profiles: profile must contain at least one server")
	// ErrPartialImportNeedsAck is returned when multi-line input has both valid and invalid lines and AllowPartial is false.
	ErrPartialImportNeedsAck = errors.New("profiles: partial import contains invalid lines; explicit approval is required")
	// ErrCatchAllConflict is returned when multiple enabled routing layers specify
	// contradictory catch-all actions without an explicit CatchAllSource choice (R1).
	ErrCatchAllConflict = errors.New("profiles: conflicting catch-all actions across routing layers; explicit choice required")
	// ErrRoutingLayerNotFound is returned when a requested RoutingLayer ID is not attached to the profile.
	ErrRoutingLayerNotFound = errors.New("profiles: routing layer not found")
)

// ModeDefaults stores non-secret per-profile default startup preferences.
type ModeDefaults struct {
	DefaultMode         string `json:"default_mode,omitempty"`
	AllowExternalListen bool   `json:"allow_external_listen,omitempty"`
	AllowEmptySOCKS5    bool   `json:"allow_empty_socks5,omitempty"`
}

// ProfileMeta is the non-secret metadata persisted in profiles.json.
type ProfileMeta struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	SubscriptionID string           `json:"subscription_id,omitempty"`
	ServerCount    int              `json:"server_count"`
	ServerNames    []string         `json:"server_names"`
	ServerIDs      []string         `json:"server_ids,omitempty"`
	BalanceMode    string           `json:"balance_mode,omitempty"`
	BalanceActive  int              `json:"balance_active,omitempty"`
	Failover       *bool            `json:"failover,omitempty"`
	SOCKS5         string           `json:"socks5,omitempty"`
	HTTP           string           `json:"http,omitempty"`
	BlockQUIC      *bool            `json:"block_quic,omitempty"`
	DisableUDP     bool             `json:"disable_udp,omitempty"`
	IdleReapSec    int              `json:"idle_reap_sec,omitempty"`
	IdleJunkSec    int              `json:"idle_junk_sec,omitempty"`
	Rotation       *config.Rotation `json:"rotation,omitempty"`
	ModeDefaults           ModeDefaults         `json:"mode_defaults"`
	DefaultRouteAction     string               `json:"default_route_action,omitempty"`
	DefaultRouteServerID   string               `json:"default_route_server_id,omitempty"`
	DefaultRouteServerName string               `json:"default_route_server_name,omitempty"`
	RoutingRules           []RouteRule          `json:"routing_rules,omitempty"`
	RuleSetIDs         []string             `json:"rule_set_ids,omitempty"`
	RuleSetLinks       []ProfileRuleSetLink `json:"rule_set_links,omitempty"`
	RoutingLayers      []RoutingLayer       `json:"routing_layers,omitempty"`
	CatchAllSource     string               `json:"catch_all_source,omitempty"`
	AppSplit           AppSplitConfig       `json:"app_split,omitzero"`
	HasAuth        bool             `json:"has_auth"`
	SecretRef      string           `json:"secret_ref"`
	SecretVer      uint64           `json:"secret_ver"`
	BlobFile       string           `json:"blob_file,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
}

// Clone returns a deep copy of m.
func (m ProfileMeta) Clone() ProfileMeta {
	cp := m
	cp.ServerNames = slices.Clone(m.ServerNames)
	cp.ServerIDs = slices.Clone(m.ServerIDs)
	cp.Failover = cloneBoolPtr(m.Failover)
	cp.BlockQUIC = cloneBoolPtr(m.BlockQUIC)
	cp.Rotation = cloneRotationPtr(m.Rotation)
	cp.RoutingRules = slices.Clone(m.RoutingRules)
	cp.RuleSetIDs = slices.Clone(m.RuleSetIDs)
	if len(m.RuleSetLinks) > 0 {
		cp.RuleSetLinks = make([]ProfileRuleSetLink, len(m.RuleSetLinks))
		for i, l := range m.RuleSetLinks {
			cp.RuleSetLinks[i] = l.Clone()
		}
	}
	if len(m.RoutingLayers) > 0 {
		cp.RoutingLayers = make([]RoutingLayer, len(m.RoutingLayers))
		for i, layer := range m.RoutingLayers {
			cp.RoutingLayers[i] = layer.Clone()
		}
	}
	cp.AppSplit = m.AppSplit.Clone()
	return cp
}

// FailoverEnabled reports whether traffic fails over away from a dead server (default true).
func (m ProfileMeta) FailoverEnabled() bool {
	return m.Failover == nil || *m.Failover
}

// EffectiveBalanceMode returns the normalized balance mode ("single", "site", or "random").
func (m ProfileMeta) EffectiveBalanceMode() string {
	switch strings.ToLower(strings.TrimSpace(m.BalanceMode)) {
	case "single":
		return "single"
	case "site":
		return "site"
	case "random":
		return "random"
	default:
		if m.ServerCount == 1 || len(m.ServerIDs) == 1 {
			return "single"
		}
		return "site"
	}
}

// NormalizedDefaultRouteAction returns the explicit profile catch-all route action
// ("proxy", "direct", "block", or "server"), or "" when unset (deferring to split-tunnel/default proxy).
func (m ProfileMeta) NormalizedDefaultRouteAction() string {
	raw := strings.ToLower(strings.TrimSpace(m.DefaultRouteAction))
	switch raw {
	case RouteActionProxy:
		return RouteActionProxy
	case RouteActionDirect:
		return RouteActionDirect
	case RouteActionBlock:
		return RouteActionBlock
	case RouteActionServer:
		return RouteActionServer
	default:
		if strings.HasPrefix(raw, "server:") && strings.TrimSpace(raw[len("server:"):]) != "" {
			return RouteActionServer
		}
		return ""
	}
}

// EffectiveDefaultRouteCoreAction returns the profile's own explicit catch-all action
// in core.RouteAction format ("proxy", "direct", "block", "server:<name>"), or "" when unset.
func (m ProfileMeta) EffectiveDefaultRouteCoreAction() string {
	norm := m.NormalizedDefaultRouteAction()
	switch norm {
	case RouteActionProxy, RouteActionDirect, RouteActionBlock:
		return norm
	case RouteActionServer:
		target := strings.TrimSpace(m.DefaultRouteServerName)
		if target == "" {
			raw := strings.TrimSpace(m.DefaultRouteAction)
			if strings.HasPrefix(strings.ToLower(raw), "server:") {
				target = strings.TrimSpace(raw[len("server:"):])
			}
		}
		if target == "" {
			target = strings.TrimSpace(m.DefaultRouteServerID)
		}
		if target != "" {
			return "server:" + target
		}
		return RouteActionProxy
	default:
		return ""
	}
}

// Revision returns the monotonic per-profile concurrency revision (SecretVer).
func (m ProfileMeta) Revision() uint64 {
	if m.SecretVer == 0 {
		return 1
	}
	return m.SecretVer
}

// CoreActionString formats a RouteRule action in core.RouteAction format ("direct", "proxy", "block", or "server:<name>").
func (r RouteRule) CoreActionString() string {
	if r.Action == RouteActionServer && r.ServerName != "" {
		return "server:" + r.ServerName
	}
	return r.Action
}

// LoadedProfile holds both non-secret metadata and the decrypted client config.
type LoadedProfile struct {
	Meta    ProfileMeta
	Config  *config.Client
	Servers []config.Link
}

type indexFile struct {
	SchemaVersion  int           `json:"schema_version"`
	Revision       uint64        `json:"revision,omitempty"`
	Profiles       []ProfileMeta `json:"profiles"`
	Servers        []ServerMeta  `json:"servers,omitempty"`
	RuleSets       []RuleSet     `json:"rule_sets,omitempty"`
	BuiltinsSeeded bool          `json:"builtins_seeded,omitempty"`
}

// StoreOptions configures an encrypted profile Store.
type StoreOptions struct {
	// Dir is the directory holding profiles.json and encrypted profile blobs.
	// Ignored when running in explicit in-memory-only mode.
	Dir string
	// Backend overrides OS secret store discovery (e.g. Android Keystore bridge
	// or tests). When nil, DefaultSecretBackend(Dir) is probed unless MemoryOnly is true.
	Backend SecretBackend
	// AllowInMemoryOnly opts into volatile in-memory storage when the OS secret
	// store is unavailable. Store NEVER silently falls back to plaintext files.
	AllowInMemoryOnly bool
	// MemoryOnly forces volatile in-memory storage regardless of whether Backend
	// or an OS secret store is persistent. Nothing is read from or written to Dir.
	MemoryOnly bool

	// test hook: if non-nil, invoked right before atomically writing profiles.json.
	beforeIndexWrite func(indexPath string, data []byte) error
}

// Store manages encrypted protoM profiles, shared library servers, and rule sets.
type cachedServerIdentity struct {
	secretVer uint64
	hash      [32]byte
}

type Store struct {
	mu               sync.Mutex
	dir              string
	backend          SecretBackend
	inMemoryOnly     bool
	index            indexFile
	lastIndexRaw     []byte
	memBlobs         map[string][]byte // used when inMemoryOnly or !backend.Persistent()
	idCache          map[string]cachedServerIdentity
	beforeIndexWrite func(indexPath string, data []byte) error
}

// OpenStore initializes a profile Store, loading existing metadata if present.
func OpenStore(opts StoreOptions) (*Store, error) {
	var backend SecretBackend
	inMemOnly := false
	if opts.MemoryOnly {
		backend = NewMemorySecretBackend()
		inMemOnly = true
	} else if opts.Backend == nil {
		b, err := DefaultSecretBackend(opts.Dir)
		if err != nil {
			if !opts.AllowInMemoryOnly {
				return nil, err
			}
			backend = NewMemorySecretBackend()
			inMemOnly = true
		} else {
			backend = b
		}
	} else {
		backend = opts.Backend
		if !backend.Persistent() {
			inMemOnly = true
		}
	}

	dir := opts.Dir
	if inMemOnly {
		dir = ""
	} else if dir == "" {
		return nil, errors.New("profiles: store directory is required for persistent backend")
	}

	s := &Store{
		dir:              dir,
		backend:          backend,
		inMemoryOnly:     inMemOnly,
		index:            indexFile{SchemaVersion: SchemaVersion},
		memBlobs:         make(map[string][]byte),
		idCache:          make(map[string]cachedServerIdentity),
		beforeIndexWrite: opts.beforeIndexWrite,
	}

	if !inMemOnly {
		if _, statErr := os.Stat(dir); statErr == nil {
			unlock, err := s.lockShared()
			if err != nil {
				return nil, err
			}
			loadErr := s.loadIndexLocked()
			unlock()
			if loadErr != nil {
				return nil, loadErr
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return nil, fmt.Errorf("profiles: stat store dir: %w", statErr)
		}
	}
	return s, nil
}

// InMemoryOnly reports whether the store is running in volatile memory-only
// mode (for example, because the OS secret store was unavailable and the user
// explicitly opted into memory-only mode).
func (s *Store) InMemoryOnly() bool { return s.inMemoryOnly }

// BackendName returns the active SecretBackend's name.
func (s *Store) BackendName() string { return s.backend.Name() }

// IndexPath returns the path to profiles.json (empty in memory-only mode).
func (s *Store) IndexPath() string {
	if s.inMemoryOnly {
		return ""
	}
	return filepath.Join(s.dir, "profiles.json")
}

// Revision returns the current monotonic index revision, refreshing from disk
// for persistent stores.
func (s *Store) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshFromDiskSharedLocked()
	return s.index.Revision
}

// List returns a copy of all stored profile metadata entries, refreshing from
// disk for persistent stores so changes from other Store instances are visible.
func (s *Store) List() []ProfileMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshFromDiskSharedLocked()
	out := make([]ProfileMeta, len(s.index.Profiles))
	for i, p := range s.index.Profiles {
		cp := p.Clone()
		resolveProfileServerNames(&cp, s.index.Servers)
		out[i] = cp
	}
	return out
}

// GetMeta returns metadata for a single profile ID without decrypting secrets,
// refreshing from disk for persistent stores.
func (s *Store) GetMeta(id string) (ProfileMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshFromDiskSharedLocked(); err != nil {
		return ProfileMeta{}, err
	}
	for _, p := range s.index.Profiles {
		if p.ID == id {
			cp := p.Clone()
			resolveProfileServerNames(&cp, s.index.Servers)
			return cp, nil
		}
	}
	return ProfileMeta{}, ErrProfileNotFound
}

// ImportAndSave validates raw profile data in memory, encrypts the whole
// profile with a fresh 32-byte XChaCha20-Poly1305 key stored in SecretBackend,
// writes the encrypted blob, and atomically updates profiles.json under the
// cross-process directory lock.
func (s *Store) ImportAndSave(raw []byte, opts ImportOptions, defaults ModeDefaults) (ProfileMeta, error) {
	imported, err := ImportRaw(raw, opts)
	if err != nil {
		return ProfileMeta{}, err
	}
	defer clear(imported.Canonical)
	defaults.AllowExternalListen = defaults.AllowExternalListen || opts.AllowExternalListen
	defaults.AllowEmptySOCKS5 = defaults.AllowEmptySOCKS5 || opts.AllowEmptySOCKS5

	id, err := newProfileID()
	if err != nil {
		return ProfileMeta{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return ProfileMeta{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ProfileMeta{}, err
	}

	now := time.Now().UTC()
	ver := uint64(1)
	secretRef := formatSecretRef(id, ver)
	blobFile := formatBlobFile(id, ver)

	ciphertext, key, err := encryptProfileBlob(SchemaVersion, id, secretRef, imported.Canonical)
	if err != nil {
		return ProfileMeta{}, err
	}
	defer clear(key)

	if err := s.writeBlobLocked(blobFile, ciphertext); err != nil {
		return ProfileMeta{}, err
	}
	if err := s.backend.Set(secretRef, key); err != nil {
		s.removeBlobLocked(blobFile)
		return ProfileMeta{}, fmt.Errorf("profiles: store secret: %w", err)
	}

	meta := ProfileMeta{
		ID:             id,
		Name:           imported.Name,
		SubscriptionID: strings.TrimSpace(opts.SubscriptionID),
		ServerCount:    len(imported.Servers),
		ServerNames:    slices.Clone(imported.ServerNames),
		ModeDefaults:   defaults,
		HasAuth:        imported.HasAuth,
		SecretRef:      secretRef,
		SecretVer:      ver,
		BlobFile:       blobFile,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	next := s.cloneIndexLocked()
	next.Revision++
	next.Profiles = append(next.Profiles, meta.Clone())
	data, err := s.commitIndexLocked(next)
	if err != nil {
		_ = s.backend.Delete(secretRef)
		s.removeBlobLocked(blobFile)
		return ProfileMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return meta.Clone(), nil
}

// Update validates replacement profile data, writes a new secret version
// (ref_vN+1) and encrypted blob, atomically replaces profiles.json, and only
// then deletes the previous secret version and blob. If any step fails before
// the metadata rename commits, the previous profile remains intact and openable.
// If the target profile was modified by another Store since this Store last
// observed it, Update refreshes this Store's cache and returns ErrProfileConflict.
func (s *Store) Update(id string, raw []byte, opts ImportOptions, defaults *ModeDefaults) (ProfileMeta, error) {
	imported, err := ImportRaw(raw, opts)
	if err != nil {
		return ProfileMeta{}, err
	}
	defer clear(imported.Canonical)

	s.mu.Lock()
	defer s.mu.Unlock()

	cachedPrev, hadCached := findProfileMeta(s.index.Profiles, id)

	unlock, err := s.lockExclusive()
	if err != nil {
		return ProfileMeta{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ProfileMeta{}, err
	}

	idx := -1
	for i, p := range s.index.Profiles {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ProfileMeta{}, ErrProfileNotFound
	}

	prev := s.index.Profiles[idx]
	if hadCached && prev.SecretVer != cachedPrev.SecretVer {
		return ProfileMeta{}, fmt.Errorf("%w: expected version %d, found %d", ErrProfileConflict, cachedPrev.SecretVer, prev.SecretVer)
	}

	md := prev.ModeDefaults
	if defaults != nil {
		md = *defaults
	}
	md.AllowExternalListen = md.AllowExternalListen || opts.AllowExternalListen
	md.AllowEmptySOCKS5 = md.AllowEmptySOCKS5 || opts.AllowEmptySOCKS5

	name := imported.Name
	if opts.Name == "" && prev.Name != "" {
		name = prev.Name
	}

	subID := prev.SubscriptionID
	if trimmedSub := strings.TrimSpace(opts.SubscriptionID); trimmedSub != "" {
		subID = trimmedSub
	}

	// If the profile is already library-backed, update its referenced library servers
	// while preserving custom profile rules, RuleSetIDs, and AppSplit.
	if len(prev.ServerIDs) > 0 {
		next := s.cloneIndexLocked()
		var written []secretBlobRef
		var replaced []secretBlobRef
		now := time.Now().UTC()

		srvIdxByID := make(map[string]int, len(next.Servers))
		for i, srv := range next.Servers {
			srvIdxByID[srv.ID] = i
		}
		idByKey := s.loadLibraryIdentityMapLocked(next.Servers)

		newServerIDs := make([]string, 0, len(imported.Servers))
		newServerNames := make([]string, 0, len(imported.Servers))

		for li, link := range imported.Servers {
			disp := sanitizeServerDisplayName(link.Name, link.Server)
			if len(imported.Servers) == 1 && link.Name == "" && name != "" {
				disp = sanitizeServerDisplayName(name, link.Server)
			}
			// If single-server profile owns a single server with the same SubscriptionID
			// and no other profile references that server, update it in place to keep its ID stable.
			if len(prev.ServerIDs) == 1 && len(imported.Servers) == 1 {
				onlyID := prev.ServerIDs[0]
				if sIdx, ok := srvIdxByID[onlyID]; ok && next.Servers[sIdx].SubscriptionID == subID {
					impact := computeServerImpact(&next, onlyID, "")
					if len(impact.Profiles) <= 1 {
						updSrv, wref, rref, uerr := s.writeUpdatedServerEntryLocked(next.Servers[sIdx], link, disp, next.Servers[sIdx].Tags, now)
						if uerr != nil {
							s.rollbackSecretsAndBlobsLocked(written)
							return ProfileMeta{}, uerr
						}
						written = append(written, wref)
						replaced = append(replaced, rref)
						next.Servers[sIdx] = updSrv
						newServerIDs = append(newServerIDs, updSrv.ID)
						newServerNames = append(newServerNames, updSrv.Name)
						continue
					}
				}
			}

			lk := serverLookupKey{subID: subID, hash: serverIdentityKey(link)}
			if existingID, ok := idByKey[lk]; ok {
				sIdx := srvIdxByID[existingID]
				newServerIDs = append(newServerIDs, existingID)
				newServerNames = append(newServerNames, next.Servers[sIdx].Name)
				continue
			}

			_ = li
			createdSrv, wref, cerr := s.writeNewServerEntryLocked(link, disp, subID, nil, now)
			if cerr != nil {
				s.rollbackSecretsAndBlobsLocked(written)
				return ProfileMeta{}, cerr
			}
			written = append(written, wref)
			srvIdxByID[createdSrv.ID] = len(next.Servers)
			next.Servers = append(next.Servers, createdSrv)
			idByKey[lk] = createdSrv.ID
			newServerIDs = append(newServerIDs, createdSrv.ID)
			newServerNames = append(newServerNames, createdSrv.Name)
		}

		nextVer := prev.SecretVer + 1
		if nextVer == 0 {
			nextVer = 1
		}
		var newSecretRef, newBlobFile string
		if imported.Config.SOCKS5Auth != nil {
			var wref secretBlobRef
			newSecretRef, newBlobFile, wref, err = s.writeProfileAuthBlobLocked(id, nextVer, imported.Config.SOCKS5Auth)
			if err != nil {
				s.rollbackSecretsAndBlobsLocked(written)
				return ProfileMeta{}, err
			}
			written = append(written, wref)
		}
		if prev.BlobFile != "" || prev.SecretRef != "" {
			replaced = append(replaced, secretBlobRef{secretRef: prev.SecretRef, blobFile: prev.BlobFile})
		}

		updated := prev.Clone()
		updated.Name = name
		updated.SubscriptionID = subID
		updated.ServerIDs = newServerIDs
		updated.ServerCount = len(newServerIDs)
		updated.ServerNames = newServerNames
		if imported.Format == "json" {
			updated.BalanceMode = imported.Config.Balance.Mode
			updated.BalanceActive = imported.Config.Balance.Active
			updated.Failover = cloneBoolPtr(imported.Config.Balance.Failover)
			updated.SOCKS5 = imported.Config.SOCKS5
			updated.HTTP = imported.Config.HTTP
			updated.BlockQUIC = cloneBoolPtr(imported.Config.BlockQUIC)
			updated.DisableUDP = imported.Config.DisableUDP
			updated.IdleReapSec = imported.Config.IdleReapSec
			updated.IdleJunkSec = imported.Config.IdleJunkSec
			if imported.Config.Rotation != (config.Rotation{}) {
				r := imported.Config.Rotation
				updated.Rotation = &r
			} else {
				updated.Rotation = nil
			}
		} else if updated.SOCKS5 == "" {
			updated.SOCKS5 = imported.Config.SOCKS5
		}
		updated.ModeDefaults = md
		updated.HasAuth = imported.HasAuth
		updated.SecretRef = newSecretRef
		updated.SecretVer = nextVer
		updated.BlobFile = newBlobFile
		updated.UpdatedAt = now

		next.Revision++
		next.Profiles[idx] = updated.Clone()
		data, cerr := s.commitIndexLocked(next)
		if cerr != nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return ProfileMeta{}, cerr
		}
		s.index = next
		if !s.inMemoryOnly {
			s.lastIndexRaw = data
		}
		s.cleanupSecretsAndBlobsLocked(replaced)
		return updated.Clone(), nil
	}

	nextVer := prev.SecretVer + 1
	if nextVer == 0 {
		nextVer = 1
	}
	newSecretRef := formatSecretRef(id, nextVer)
	newBlobFile := formatBlobFile(id, nextVer)

	ciphertext, key, err := encryptProfileBlob(SchemaVersion, id, newSecretRef, imported.Canonical)
	if err != nil {
		return ProfileMeta{}, err
	}
	defer clear(key)

	if err := s.writeBlobLocked(newBlobFile, ciphertext); err != nil {
		return ProfileMeta{}, err
	}
	if err := s.backend.Set(newSecretRef, key); err != nil {
		s.removeBlobLocked(newBlobFile)
		return ProfileMeta{}, fmt.Errorf("profiles: store secret: %w", err)
	}

	updated := prev.Clone()
	updated.Name = name
	updated.SubscriptionID = subID
	updated.ServerCount = len(imported.Servers)
	updated.ServerNames = slices.Clone(imported.ServerNames)
	updated.ModeDefaults = md
	updated.HasAuth = imported.HasAuth
	updated.SecretRef = newSecretRef
	updated.SecretVer = nextVer
	updated.BlobFile = newBlobFile
	updated.UpdatedAt = time.Now().UTC()

	next := s.cloneIndexLocked()
	next.Revision++
	next.Profiles[idx] = updated.Clone()
	data, err := s.commitIndexLocked(next)
	if err != nil {
		// Roll back only the newly written version; previous secret and blob remain intact.
		_ = s.backend.Delete(newSecretRef)
		s.removeBlobLocked(newBlobFile)
		return ProfileMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}

	// Only after profiles.json is durably replaced, clean up the old secret & blob.
	if prev.SecretRef != "" {
		_ = s.backend.Delete(prev.SecretRef)
	}
	s.removeBlobLocked(prev.BlobFile)

	return updated.Clone(), nil
}

// Load decrypts and validates a stored profile by ID, refreshing metadata from
// disk for persistent stores.
func (s *Store) Load(id string) (*LoadedProfile, error) {
	s.mu.Lock()
	unlock, err := s.lockShared()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if err := s.loadIndexLocked(); err != nil {
		unlock()
		s.mu.Unlock()
		return nil, err
	}
	var meta ProfileMeta
	found := false
	for _, p := range s.index.Profiles {
		if p.ID == id {
			meta = p.Clone()
			found = true
			break
		}
	}
	if !found {
		unlock()
		s.mu.Unlock()
		return nil, ErrProfileNotFound
	}

	// Library-backed profile: resolve servers live from shared Server Library.
	if len(meta.ServerIDs) > 0 {
		srvByID := make(map[string]ServerMeta, len(s.index.Servers))
		for _, srv := range s.index.Servers {
			srvByID[srv.ID] = srv
		}
		servers := make([]config.Link, 0, len(meta.ServerIDs))
		serverNames := make([]string, 0, len(meta.ServerIDs))
		for _, sid := range meta.ServerIDs {
			srvMeta, ok := srvByID[sid]
			if !ok {
				unlock()
				s.mu.Unlock()
				return nil, fmt.Errorf("%w: %q referenced by profile %q", ErrServerNotFound, sid, meta.ID)
			}
			link, derr := s.decryptServerEntryLocked(srvMeta)
			if derr != nil {
				unlock()
				s.mu.Unlock()
				return nil, derr
			}
			servers = append(servers, link)
			serverNames = append(serverNames, srvMeta.Name)
		}
		var auth *config.SOCKS5Auth
		if meta.HasAuth {
			var aerr error
			auth, aerr = s.readProfileAuthBlobLocked(meta)
			if aerr != nil {
				unlock()
				s.mu.Unlock()
				return nil, aerr
			}
		}
		resolveProfileServerNames(&meta, s.index.Servers)
		unlock()
		s.mu.Unlock()

		meta.ServerCount = len(servers)
		meta.ServerNames = serverNames
		cfg := buildClientConfigFromMeta(meta, servers, auth)
		if verr := cfg.ValidateWithOptions(!meta.ModeDefaults.AllowEmptySOCKS5); verr != nil {
			return nil, classifyConfigError(verr, cfg)
		}
		return &LoadedProfile{
			Meta:    meta,
			Config:  cfg,
			Servers: servers,
		}, nil
	}

	// Legacy monolithic-blob profile.
	ciphertext, err := s.readBlobLocked(meta.BlobFile)
	if err != nil {
		unlock()
		s.mu.Unlock()
		return nil, fmt.Errorf("profiles: read encrypted blob: %w", err)
	}
	key, err := s.backend.Get(meta.SecretRef)
	unlock()
	s.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("profiles: fetch secret: %w", err)
	}
	defer clear(key)

	plain, err := decryptProfileBlob(SchemaVersion, meta.ID, meta.SecretRef, key, ciphertext)
	if err != nil {
		return nil, err
	}
	defer clear(plain)

	var cfg *config.Client
	if meta.ModeDefaults.AllowEmptySOCKS5 {
		cfg, err = config.ParseClientJSONWithOptions(plain, false)
	} else {
		cfg, err = config.ParseClientJSON(plain)
	}
	if err != nil {
		return nil, classifyConfigError(err, nil)
	}
	servers, err := cfg.Servers()
	if err != nil {
		return nil, classifyConfigError(err, cfg)
	}
	return &LoadedProfile{
		Meta:    meta,
		Config:  cfg,
		Servers: servers,
	}, nil
}

// Delete removes a profile from profiles.json and deletes its key and encrypted blob.
// Shared library servers referenced by the profile remain in the library.
// If the target profile was modified by another Store since this Store last
// observed it, Delete refreshes this Store's cache and returns ErrProfileConflict.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cachedPrev, hadCached := findProfileMeta(s.index.Profiles, id)

	unlock, err := s.lockExclusive()
	if err != nil {
		return err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return err
	}

	idx := -1
	for i, p := range s.index.Profiles {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrProfileNotFound
	}
	removed := s.index.Profiles[idx]
	if hadCached && removed.SecretVer != cachedPrev.SecretVer {
		return fmt.Errorf("%w: expected version %d, found %d", ErrProfileConflict, cachedPrev.SecretVer, removed.SecretVer)
	}
	next := s.cloneIndexLocked()
	next.Revision++
	next.Profiles = append(next.Profiles[:idx], next.Profiles[idx+1:]...)
	data, err := s.commitIndexLocked(next)
	if err != nil {
		return err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}

	var errSecret error
	if removed.SecretRef != "" {
		errSecret = s.backend.Delete(removed.SecretRef)
	}
	s.removeBlobLocked(removed.BlobFile)
	if errSecret != nil {
		return fmt.Errorf("profiles: delete secret: %w", errSecret)
	}
	return nil
}

type migratedItem struct {
	meta     ProfileMeta
	plain    []byte
	authOnly *config.SOCKS5Auth
}

type migratedServerItem struct {
	meta ServerMeta
	link config.Link
}

type secretBlobRef struct {
	secretRef string
	blobFile  string
}

func (s *Store) snapshotPlaintextStore() ([]migratedItem, []migratedServerItem, []RuleSet, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockShared()
	if err != nil {
		return nil, nil, nil, false, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return nil, nil, nil, false, err
	}

	servers := make([]migratedServerItem, 0, len(s.index.Servers))
	for _, srv := range s.index.Servers {
		link, derr := s.decryptServerEntryLocked(srv)
		if derr != nil {
			return nil, nil, nil, false, fmt.Errorf("profiles: migrate server %s: %w", srv.ID, derr)
		}
		servers = append(servers, migratedServerItem{
			meta: srv.Clone(),
			link: link,
		})
	}

	items := make([]migratedItem, 0, len(s.index.Profiles))
	clearItems := func() {
		for i := range items {
			clear(items[i].plain)
		}
	}

	for _, p := range s.index.Profiles {
		if len(p.ServerIDs) > 0 {
			var auth *config.SOCKS5Auth
			if p.HasAuth {
				var aerr error
				auth, aerr = s.readProfileAuthBlobLocked(p)
				if aerr != nil {
					clearItems()
					return nil, nil, nil, false, fmt.Errorf("profiles: migrate profile auth %s: %w", p.ID, aerr)
				}
			}
			items = append(items, migratedItem{
				meta:     p.Clone(),
				authOnly: auth,
			})
			continue
		}

		ciphertext, err := s.readBlobLocked(p.BlobFile)
		if err != nil {
			clearItems()
			return nil, nil, nil, false, fmt.Errorf("profiles: migrate read blob %s: %w", p.ID, err)
		}
		key, err := s.backend.Get(p.SecretRef)
		if err != nil {
			clearItems()
			return nil, nil, nil, false, fmt.Errorf("profiles: migrate fetch secret %s: %w", p.ID, err)
		}
		plain, err := decryptProfileBlob(SchemaVersion, p.ID, p.SecretRef, key, ciphertext)
		clear(key)
		if err != nil {
			clearItems()
			return nil, nil, nil, false, fmt.Errorf("profiles: migrate decrypt %s: %w", p.ID, err)
		}
		var cfg *config.Client
		if p.ModeDefaults.AllowEmptySOCKS5 {
			cfg, err = config.ParseClientJSONWithOptions(plain, false)
		} else {
			cfg, err = config.ParseClientJSON(plain)
		}
		if err != nil {
			clear(plain)
			clearItems()
			return nil, nil, nil, false, classifyConfigError(err, nil)
		}
		if _, err := cfg.Servers(); err != nil {
			clear(plain)
			clearItems()
			return nil, nil, nil, false, classifyConfigError(err, cfg)
		}
		items = append(items, migratedItem{
			meta:  p.Clone(),
			plain: plain,
		})
	}

	ruleSets := make([]RuleSet, len(s.index.RuleSets))
	for i, rs := range s.index.RuleSets {
		ruleSets[i] = rs.Clone()
	}

	return items, servers, ruleSets, s.index.BuiltinsSeeded, nil
}

// MigrateFrom copies all profiles, library servers, and rule sets from src into s
// under s's store lock, decrypting via src and re-encrypting with fresh keys in
// s's SecretBackend. Exact IDs, names, timestamps, server metadata, routing rules,
// and ModeDefaults are preserved so active/selected IDs remain valid.
//
// Existing entries already present in s are preserved; if an ID already exists
// in s it is atomically updated to a new secret version. If any item fails to
// read, decrypt, validate, encrypt, store its secret, or commit profiles.json,
// all newly written blobs and secrets in s are rolled back and src is never
// mutated.
func (s *Store) MigrateFrom(src *Store) error {
	if s == nil {
		return errors.New("profiles: nil destination store")
	}
	if src == nil || src == s {
		return nil
	}

	items, srvItems, ruleSets, builtinsSeeded, err := src.snapshotPlaintextStore()
	if err != nil {
		return err
	}
	defer func() {
		for i := range items {
			clear(items[i].plain)
		}
	}()
	if len(items) == 0 && len(srvItems) == 0 && len(ruleSets) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return err
	}

	next := s.cloneIndexLocked()
	var written []secretBlobRef
	var replaced []secretBlobRef
	rollback := func() {
		s.rollbackSecretsAndBlobsLocked(written)
	}

	for _, srvItem := range srvItems {
		existingIdx := -1
		for i, srv := range next.Servers {
			if srv.ID == srvItem.meta.ID {
				existingIdx = i
				break
			}
		}
		ver := uint64(1)
		if existingIdx >= 0 {
			ver = next.Servers[existingIdx].SecretVer + 1
			if ver == 0 {
				ver = 1
			}
		}
		secretRef := formatServerSecretRef(srvItem.meta.ID, ver)
		blobFile := formatServerBlobFile(srvItem.meta.ID, ver)
		ciphertext, key, cerr := encryptServerBlob(SchemaVersion, srvItem.meta.ID, secretRef, srvItem.link)
		if cerr != nil {
			rollback()
			return cerr
		}
		if werr := s.writeBlobLocked(blobFile, ciphertext); werr != nil {
			clear(key)
			rollback()
			return werr
		}
		serr := s.backend.Set(secretRef, key)
		clear(key)
		if serr != nil {
			s.removeBlobLocked(blobFile)
			rollback()
			return fmt.Errorf("profiles: store server secret: %w", serr)
		}
		written = append(written, secretBlobRef{secretRef: secretRef, blobFile: blobFile})

		migratedSrv := srvItem.meta.Clone()
		migratedSrv.SecretRef = secretRef
		migratedSrv.SecretVer = ver
		migratedSrv.BlobFile = blobFile
		if existingIdx >= 0 {
			replaced = append(replaced, secretBlobRef{
				secretRef: next.Servers[existingIdx].SecretRef,
				blobFile:  next.Servers[existingIdx].BlobFile,
			})
			next.Servers[existingIdx] = migratedSrv
		} else {
			next.Servers = append(next.Servers, migratedSrv)
		}
	}

	for _, item := range items {
		existingIdx := -1
		for i, p := range next.Profiles {
			if p.ID == item.meta.ID {
				existingIdx = i
				break
			}
		}

		ver := uint64(1)
		if existingIdx >= 0 {
			ver = next.Profiles[existingIdx].SecretVer + 1
			if ver == 0 {
				ver = 1
			}
		}

		migratedMeta := item.meta.Clone()
		migratedMeta.SecretVer = ver

		if len(item.meta.ServerIDs) > 0 {
			if item.authOnly != nil {
				secretRef, blobFile, wref, werr := s.writeProfileAuthBlobLocked(item.meta.ID, ver, item.authOnly)
				if werr != nil {
					rollback()
					return werr
				}
				written = append(written, wref)
				migratedMeta.HasAuth = true
				migratedMeta.SecretRef = secretRef
				migratedMeta.BlobFile = blobFile
			} else {
				migratedMeta.HasAuth = false
				migratedMeta.SecretRef = ""
				migratedMeta.BlobFile = ""
			}
		} else {
			secretRef := formatSecretRef(item.meta.ID, ver)
			blobFile := formatBlobFile(item.meta.ID, ver)

			ciphertext, key, cerr := encryptProfileBlob(SchemaVersion, item.meta.ID, secretRef, item.plain)
			if cerr != nil {
				rollback()
				return cerr
			}
			if werr := s.writeBlobLocked(blobFile, ciphertext); werr != nil {
				clear(key)
				rollback()
				return werr
			}
			serr := s.backend.Set(secretRef, key)
			clear(key)
			if serr != nil {
				s.removeBlobLocked(blobFile)
				rollback()
				return fmt.Errorf("profiles: store secret: %w", serr)
			}
			written = append(written, secretBlobRef{secretRef: secretRef, blobFile: blobFile})
			migratedMeta.SecretRef = secretRef
			migratedMeta.BlobFile = blobFile
		}

		if existingIdx >= 0 {
			if next.Profiles[existingIdx].SecretRef != "" || next.Profiles[existingIdx].BlobFile != "" {
				replaced = append(replaced, secretBlobRef{
					secretRef: next.Profiles[existingIdx].SecretRef,
					blobFile:  next.Profiles[existingIdx].BlobFile,
				})
			}
			next.Profiles[existingIdx] = migratedMeta
		} else {
			next.Profiles = append(next.Profiles, migratedMeta)
		}
	}

	if len(ruleSets) > 0 {
		rsByID := make(map[string]int, len(next.RuleSets))
		for i, rs := range next.RuleSets {
			rsByID[rs.ID] = i
		}
		for _, rs := range ruleSets {
			if idx, ok := rsByID[rs.ID]; ok {
				next.RuleSets[idx] = rs.Clone()
			} else {
				rsByID[rs.ID] = len(next.RuleSets)
				next.RuleSets = append(next.RuleSets, rs.Clone())
			}
		}
	}
	if builtinsSeeded {
		next.BuiltinsSeeded = true
	}

	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		rollback()
		return err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}

	s.cleanupSecretsAndBlobsLocked(replaced)
	return nil
}

func findProfileMeta(profiles []ProfileMeta, id string) (ProfileMeta, bool) {
	for _, p := range profiles {
		if p.ID == id {
			return p, true
		}
	}
	return ProfileMeta{}, false
}

func (s *Store) loadIndexLocked() error {
	if s.inMemoryOnly {
		return nil
	}
	raw, err := os.ReadFile(s.IndexPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.index = indexFile{SchemaVersion: SchemaVersion}
			s.lastIndexRaw = nil
			return nil
		}
		return fmt.Errorf("profiles: read index: %w", err)
	}
	if s.lastIndexRaw != nil && bytes.Equal(raw, s.lastIndexRaw) {
		return nil
	}
	var idx indexFile
	if err := json.Unmarshal(raw, &idx); err != nil {
		return fmt.Errorf("profiles: parse index: %w", err)
	}
	if idx.SchemaVersion == 0 {
		idx.SchemaVersion = SchemaVersion
	}
	if idx.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: got %d, want %d", ErrSchemaUnsupported, idx.SchemaVersion, SchemaVersion)
	}
	for _, p := range idx.Profiles {
		if len(p.ServerIDs) == 0 || p.BlobFile != "" {
			if err := validateBlobFile(p.BlobFile); err != nil {
				return fmt.Errorf("profiles: invalid index entry %q: %w", p.ID, err)
			}
		}
	}
	for _, srv := range idx.Servers {
		if err := validateBlobFile(srv.BlobFile); err != nil {
			return fmt.Errorf("profiles: invalid server entry %q: %w", srv.ID, err)
		}
	}
	s.index = idx
	s.lastIndexRaw = raw
	return nil
}

func validateBlobFile(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return errors.New("invalid blob filename")
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return errors.New("invalid blob filename")
		}
	}
	return nil
}

func (s *Store) cloneIndexLocked() indexFile {
	cp := indexFile{
		SchemaVersion:  SchemaVersion,
		Revision:       s.index.Revision,
		Profiles:       make([]ProfileMeta, len(s.index.Profiles)),
		BuiltinsSeeded: s.index.BuiltinsSeeded,
	}
	for i, p := range s.index.Profiles {
		cp.Profiles[i] = p.Clone()
	}
	if len(s.index.Servers) > 0 {
		cp.Servers = make([]ServerMeta, len(s.index.Servers))
		for i, srv := range s.index.Servers {
			cp.Servers[i] = srv.Clone()
		}
	}
	if len(s.index.RuleSets) > 0 {
		cp.RuleSets = make([]RuleSet, len(s.index.RuleSets))
		for i, rs := range s.index.RuleSets {
			cp.RuleSets[i] = rs.Clone()
		}
	}
	return cp
}

func (s *Store) commitIndexLocked(next indexFile) ([]byte, error) {
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("profiles: encode index: %w", err)
	}
	data = append(data, '\n')
	if s.beforeIndexWrite != nil {
		if err := s.beforeIndexWrite(s.IndexPath(), data); err != nil {
			return nil, err
		}
	}
	if s.inMemoryOnly {
		return data, nil
	}
	if err := writeFileAtomic(s.IndexPath(), data, 0o600); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Store) writeBlobLocked(blobFile string, data []byte) error {
	if err := validateBlobFile(blobFile); err != nil {
		return err
	}
	if s.inMemoryOnly {
		cp := make([]byte, len(data))
		copy(cp, data)
		s.memBlobs[blobFile] = cp
		return nil
	}
	blobsDir := filepath.Join(s.dir, "blobs")
	if err := os.MkdirAll(blobsDir, 0o700); err != nil {
		return fmt.Errorf("profiles: create blobs dir: %w", err)
	}
	path := filepath.Join(blobsDir, blobFile)
	return writeFileAtomic(path, data, 0o600)
}

func (s *Store) readBlobLocked(blobFile string) ([]byte, error) {
	if err := validateBlobFile(blobFile); err != nil {
		return nil, err
	}
	if s.inMemoryOnly {
		b, ok := s.memBlobs[blobFile]
		if !ok {
			return nil, os.ErrNotExist
		}
		cp := make([]byte, len(b))
		copy(cp, b)
		return cp, nil
	}
	return os.ReadFile(filepath.Join(s.dir, "blobs", blobFile))
}

func (s *Store) removeBlobLocked(blobFile string) {
	if blobFile == "" || validateBlobFile(blobFile) != nil {
		return
	}
	if s.inMemoryOnly {
		if b, ok := s.memBlobs[blobFile]; ok {
			clear(b)
			delete(s.memBlobs, blobFile)
		}
		return
	}
	_ = os.Remove(filepath.Join(s.dir, "blobs", blobFile))
}

func encryptProfileBlob(schemaVer int, id, secretRef string, plain []byte) (ciphertext, key []byte, err error) {
	key = make([]byte, chacha20poly1305.KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, nil, err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		clear(key)
		return nil, nil, err
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		clear(key)
		return nil, nil, err
	}
	aad := profileAAD(schemaVer, id, secretRef)
	out := make([]byte, len(nonce), len(nonce)+len(plain)+aead.Overhead())
	copy(out, nonce)
	out = aead.Seal(out, nonce, plain, aad)
	return out, key, nil
}

func decryptProfileBlob(schemaVer int, id, secretRef string, key, ciphertext []byte) ([]byte, error) {
	if len(key) != chacha20poly1305.KeySize {
		return nil, errors.New("profiles: invalid key size")
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < chacha20poly1305.NonceSizeX+aead.Overhead() {
		return nil, errors.New("profiles: encrypted blob is truncated")
	}
	nonce := ciphertext[:chacha20poly1305.NonceSizeX]
	body := ciphertext[chacha20poly1305.NonceSizeX:]
	plain, err := aead.Open(nil, nonce, body, profileAAD(schemaVer, id, secretRef))
	if err != nil {
		return nil, errors.New("profiles: failed to decrypt profile blob")
	}
	return plain, nil
}

func profileAAD(schemaVer int, id, secretRef string) []byte {
	return []byte(fmt.Sprintf("protom-profile:v%d:%s:%s", schemaVer, id, secretRef))
}

func newProfileID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	// RFC 4122 UUID v4 format.
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func formatSecretRef(id string, ver uint64) string {
	return fmt.Sprintf("protom_%s_v%d", id, ver)
}

func formatBlobFile(id string, ver uint64) string {
	return fmt.Sprintf("%s_v%d.enc", id, ver)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".protom-tmp-*")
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
