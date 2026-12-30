package profiles

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	netx "github.com/dracula-q/protoM/apis/network"
	config "github.com/dracula-q/protoM/apis/profile"
)

// ServerMeta holds strictly non-secret metadata for a server in the shared library.
// Secret material (UserID, PSK, DialectSecret, full protom:// link) is encrypted
// separately in BlobFile using a 32-byte XChaCha20-Poly1305 key stored in SecretBackend.
type ServerMeta struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Address        string    `json:"address"`
	PortLow        int       `json:"port_low,omitempty"`
	PortHigh       int       `json:"port_high,omitempty"`
	HasRelays      bool      `json:"has_relays,omitempty"`
	RelayCount     int       `json:"relay_count,omitempty"`
	SubscriptionID string    `json:"subscription_id,omitempty"`
	Tags           []string  `json:"tags,omitempty"`
	LastLatencyMs  int64     `json:"last_latency_ms,omitempty"`
	LastProbeAt    time.Time `json:"last_probe_at,omitempty"`
	LastProbeOK    *bool     `json:"last_probe_ok,omitempty"`
	SecretRef      string    `json:"secret_ref"`
	SecretVer      uint64    `json:"secret_ver"`
	BlobFile       string    `json:"blob_file,omitempty"`
	IdentityHash   string    `json:"identity_hash,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Clone returns a deep copy of m.
func (m ServerMeta) Clone() ServerMeta {
	cp := m
	cp.Tags = slices.Clone(m.Tags)
	cp.LastProbeOK = cloneBoolPtr(m.LastProbeOK)
	return cp
}

// LoadedServer holds decrypted link credentials for an explicit connect, probe, or edit action.
type LoadedServer struct {
	Meta    ServerMeta
	Link    config.Link
	RawLink string
}

// ProfileSpec represents an editable Connection Profile draft for atomic validation and save.
// On SaveProfile, omitted optional fields preserve previously stored metadata and encrypted
// secrets unless explicitly overridden or cleared via the corresponding Clear*/Detach* flags
// or pointer overrides (F02 lossless persistence).
type ProfileSpec struct {
	// ExpectedRevision, when > 0, enforces optimistic concurrency against the stored
	// profile's SecretVer / Revision(), returning ErrProfileConflict on stale writes.
	ExpectedRevision   uint64             `json:"expected_revision,omitempty"`
	Name               string             `json:"name"`
	SubscriptionID     string             `json:"subscription_id,omitempty"`
	DetachSubscription bool               `json:"detach_subscription,omitempty"`
	ServerIDs          []string           `json:"server_ids"`
	BalanceMode        string             `json:"balance_mode,omitempty"`
	BalanceActive      int                `json:"balance_active,omitempty"`
	BalanceActivePtr   *int               `json:"balance_active_ptr,omitempty"`
	Failover           *bool              `json:"failover,omitempty"`
	ClearFailover      bool               `json:"clear_failover,omitempty"`
	SOCKS5             string             `json:"socks5,omitempty"`
	ClearSOCKS5        bool               `json:"clear_socks5,omitempty"`
	HTTP               string             `json:"http,omitempty"`
	ClearHTTP          bool               `json:"clear_http,omitempty"`
	SOCKS5Auth         *config.SOCKS5Auth `json:"socks5_auth,omitempty"`
	// KeepExistingAuth is retained for backward compatibility; SaveProfile now
	// preserves existing encrypted SOCKS5Auth automatically whenever SOCKS5Auth == nil
	// and ClearSOCKS5Auth is false.
	KeepExistingAuth        bool                 `json:"keep_existing_auth,omitempty"`
	ClearSOCKS5Auth         bool                 `json:"clear_socks5_auth,omitempty"`
	BlockQUIC               *bool                `json:"block_quic,omitempty"`
	ClearBlockQUIC          bool                 `json:"clear_block_quic,omitempty"`
	DisableUDP              bool                 `json:"disable_udp,omitempty"`
	DisableUDPPtr           *bool                `json:"disable_udp_ptr,omitempty"`
	IdleReapSec             int                  `json:"idle_reap_sec,omitempty"`
	IdleReapSecPtr          *int                 `json:"idle_reap_sec_ptr,omitempty"`
	IdleJunkSec             int                  `json:"idle_junk_sec,omitempty"`
	IdleJunkSecPtr          *int                 `json:"idle_junk_sec_ptr,omitempty"`
	Rotation                *config.Rotation     `json:"rotation,omitempty"`
	ClearRotation           bool                 `json:"clear_rotation,omitempty"`
	ModeDefaults            ModeDefaults         `json:"mode_defaults"`
	ModeDefaultsPtr         *ModeDefaults        `json:"mode_defaults_ptr,omitempty"`
	DefaultRouteAction      string               `json:"default_route_action,omitempty"`
	DefaultRouteServerID    string               `json:"default_route_server_id,omitempty"`
	DefaultRouteServerName  string               `json:"default_route_server_name,omitempty"`
	ClearDefaultRouteAction bool                 `json:"clear_default_route_action,omitempty"`
	RoutingRules            []RouteRule          `json:"routing_rules,omitempty"`
	ClearRoutingRules       bool                 `json:"clear_routing_rules,omitempty"`
	RuleSetIDs              []string             `json:"rule_set_ids,omitempty"`
	ClearRuleSetIDs         bool                 `json:"clear_rule_set_ids,omitempty"`
	RuleSetLinks            []ProfileRuleSetLink `json:"rule_set_links,omitempty"`
	ClearRuleSetLinks       bool                 `json:"clear_rule_set_links,omitempty"`
	RoutingLayers           []RoutingLayer       `json:"routing_layers,omitempty"`
	ClearRoutingLayers      bool                 `json:"clear_routing_layers,omitempty"`
	CatchAllSource          string               `json:"catch_all_source,omitempty"`
	ClearCatchAllSource     bool                 `json:"clear_catch_all_source,omitempty"`
	AppSplit                AppSplitConfig       `json:"app_split,omitzero"`
	AppSplitPtr             *AppSplitConfig      `json:"app_split_ptr,omitempty"`
}

// ProfilePatch specifies an atomic, revision-checked partial update to an existing profile.
// Any nil pointer field means "not provided — preserve existing stored value".
// Non-nil pointers cleanly distinguish false, 0 ("All"), "", and empty slices ([]T{}) from "not provided".
type ProfilePatch struct {
	ExpectedRevision       uint64                `json:"expected_revision,omitempty"`
	Name                   *string               `json:"name,omitempty"`
	SubscriptionID         *string               `json:"subscription_id,omitempty"`
	ServerIDs              *[]string             `json:"server_ids,omitempty"`
	BalanceMode            *string               `json:"balance_mode,omitempty"`
	BalanceActive          *int                  `json:"balance_active,omitempty"`
	Failover               *bool                 `json:"failover,omitempty"`
	ClearFailover          bool                  `json:"clear_failover,omitempty"`
	SOCKS5                 *string               `json:"socks5,omitempty"`
	HTTP                   *string               `json:"http,omitempty"`
	SOCKS5Auth             *config.SOCKS5Auth    `json:"socks5_auth,omitempty"`
	ClearSOCKS5Auth        bool                  `json:"clear_socks5_auth,omitempty"`
	BlockQUIC              *bool                 `json:"block_quic,omitempty"`
	ClearBlockQUIC         bool                  `json:"clear_block_quic,omitempty"`
	DisableUDP             *bool                 `json:"disable_udp,omitempty"`
	IdleReapSec            *int                  `json:"idle_reap_sec,omitempty"`
	IdleJunkSec            *int                  `json:"idle_junk_sec,omitempty"`
	Rotation               *config.Rotation      `json:"rotation,omitempty"`
	ClearRotation          bool                  `json:"clear_rotation,omitempty"`
	ModeDefaults           *ModeDefaults         `json:"mode_defaults,omitempty"`
	DefaultRouteAction     *string               `json:"default_route_action,omitempty"`
	DefaultRouteServerID   *string               `json:"default_route_server_id,omitempty"`
	DefaultRouteServerName *string               `json:"default_route_server_name,omitempty"`
	RoutingRules           *[]RouteRule          `json:"routing_rules,omitempty"`
	RuleSetIDs             *[]string             `json:"rule_set_ids,omitempty"`
	RuleSetLinks           *[]ProfileRuleSetLink `json:"rule_set_links,omitempty"`
	RoutingLayers          *[]RoutingLayer       `json:"routing_layers,omitempty"`
	CatchAllSource         *string               `json:"catch_all_source,omitempty"`
	AppSplit               *AppSplitConfig       `json:"app_split,omitempty"`
}

type serverBlobPayload struct {
	Link string `json:"link"`
}

type profileAuthBlobPayload struct {
	SOCKS5Auth *config.SOCKS5Auth `json:"socks5_auth,omitempty"`
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneRotationPtr(r *config.Rotation) *config.Rotation {
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

func formatServerSecretRef(id string, ver uint64) string {
	return fmt.Sprintf("protom_srv_%s_v%d", id, ver)
}

func formatServerBlobFile(id string, ver uint64) string {
	return fmt.Sprintf("srv_%s_v%d.enc", id, ver)
}

func serverAAD(schemaVer int, id, secretRef string) []byte {
	return []byte(fmt.Sprintf("protom-server:v%d:%s:%s", schemaVer, id, secretRef))
}

func encryptServerBlob(schemaVer int, id, secretRef string, link config.Link) (ciphertext, key []byte, err error) {
	payload, err := json.Marshal(serverBlobPayload{Link: link.String()})
	if err != nil {
		return nil, nil, err
	}
	defer clear(payload)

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
	aad := serverAAD(schemaVer, id, secretRef)
	out := make([]byte, len(nonce), len(nonce)+len(payload)+aead.Overhead())
	copy(out, nonce)
	out = aead.Seal(out, nonce, payload, aad)
	return out, key, nil
}

func decryptServerBlob(schemaVer int, id, secretRef string, key, ciphertext []byte) (config.Link, error) {
	if len(key) != chacha20poly1305.KeySize {
		return config.Link{}, errors.New("profiles: invalid server key size")
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return config.Link{}, err
	}
	if len(ciphertext) < chacha20poly1305.NonceSizeX+aead.Overhead() {
		return config.Link{}, errors.New("profiles: encrypted server blob is truncated")
	}
	nonce := ciphertext[:chacha20poly1305.NonceSizeX]
	body := ciphertext[chacha20poly1305.NonceSizeX:]
	plain, err := aead.Open(nil, nonce, body, serverAAD(schemaVer, id, secretRef))
	if err != nil {
		return config.Link{}, errors.New("profiles: failed to decrypt server blob")
	}
	defer clear(plain)

	var p serverBlobPayload
	if err := json.Unmarshal(plain, &p); err != nil {
		return config.Link{}, errors.New("profiles: corrupted server payload")
	}
	link, err := config.ParseLink(p.Link)
	if err != nil {
		return config.Link{}, fmt.Errorf("profiles: invalid stored server link: %s", RedactError(err))
	}
	return link, nil
}

func serverIdentityKey(l config.Link) [32]byte {
	h := sha256.New()
	writeStr := func(s string) {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(len(s)))
		_, _ = h.Write(b[:])
		_, _ = h.Write([]byte(s))
	}
	writeInt := func(n int) {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], uint64(n))
		_, _ = h.Write(b[:])
	}
	writeStr(strings.ToLower(strings.TrimSpace(l.Server)))
	writeInt(l.PortLow)
	writeInt(l.PortHigh)
	writeStr(l.Epoch)
	_, _ = h.Write(l.UserID[:])
	_, _ = h.Write(l.PSK[:])
	_, _ = h.Write(l.DialectSecret[:])
	writeInt(len(l.Via))
	for _, v := range l.Via {
		writeStr(strings.ToLower(strings.TrimSpace(v)))
	}
	writeInt(l.EpochDays)
	if l.NoShield {
		writeInt(1)
	} else {
		writeInt(0)
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func formatServerIdentityHash(h [32]byte) string {
	return hex.EncodeToString(h[:])
}

func parseServerIdentityHash(raw string) ([32]byte, bool) {
	var out [32]byte
	s := strings.TrimSpace(raw)
	if len(s) != 64 {
		return out, false
	}
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		return out, false
	}
	copy(out[:], b)
	return out, true
}

func clearLinkSecrets(l *config.Link) {
	if l == nil {
		return
	}
	clear(l.UserID[:])
	clear(l.PSK[:])
	clear(l.DialectSecret[:])
}

func (s *Store) pruneIdentityCacheLocked(servers []ServerMeta) {
	if len(s.idCache) == 0 {
		return
	}
	live := make(map[string]uint64, len(servers))
	for _, srv := range servers {
		live[srv.ID] = srv.SecretVer
	}
	for id, ce := range s.idCache {
		ver, ok := live[id]
		if !ok || ver != ce.secretVer {
			delete(s.idCache, id)
		}
	}
}

func (s *Store) cacheServerIdentityLocked(id string, secretVer uint64, h [32]byte) {
	if s.idCache == nil {
		s.idCache = make(map[string]cachedServerIdentity)
	}
	s.idCache[id] = cachedServerIdentity{secretVer: secretVer, hash: h}
}

func (s *Store) serverIdentityHashFastLocked(srv ServerMeta) ([32]byte, bool) {
	if h, ok := parseServerIdentityHash(srv.IdentityHash); ok {
		return h, true
	}
	if ce, ok := s.idCache[srv.ID]; ok && ce.secretVer == srv.SecretVer {
		return ce.hash, true
	}
	return [32]byte{}, false
}

func (s *Store) serverIdentityHashLocked(srv ServerMeta) ([32]byte, bool) {
	if h, ok := s.serverIdentityHashFastLocked(srv); ok {
		return h, true
	}
	link, err := s.decryptServerEntryLocked(srv)
	if err != nil {
		return [32]byte{}, false
	}
	h := serverIdentityKey(link)
	clearLinkSecrets(&link)
	s.cacheServerIdentityLocked(srv.ID, srv.SecretVer, h)
	return h, true
}

func sanitizeServerDisplayName(name, fallbackAddr string) string {
	n := SanitizeText(strings.TrimSpace(name))
	if n == "" {
		n = SanitizeText(strings.TrimSpace(fallbackAddr))
	}
	if n == "" {
		n = "protoM Server"
	}
	return n
}

func sanitizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		t := SanitizeText(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if !seen[key] {
			seen[key] = true
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Store) refreshFromDiskSharedLocked() error {
	if s.inMemoryOnly {
		return nil
	}
	if _, err := os.Stat(s.dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.index = indexFile{SchemaVersion: SchemaVersion}
			s.lastIndexRaw = nil
			return nil
		}
		return err
	}
	unlock, err := s.lockShared()
	if err != nil {
		return err
	}
	defer unlock()
	return s.loadIndexLocked()
}

// EnsureLibrary losslessly migrates any legacy monolithic-blob profiles in the
// Store into deduplicated shared ServerMeta entries + library-backed ProfileMeta
// references, and seeds default built-in RuleSets when persisting.
// If the Store is empty and its directory does not yet exist on disk, EnsureLibrary
// is a read-only no-op that never creates directories prematurely.
func (s *Store) EnsureLibrary() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inMemoryOnly {
		if _, err := os.Stat(s.dir); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}

	if err := s.refreshFromDiskSharedLocked(); err != nil {
		return err
	}
	if !s.needsLibraryMigrationLocked() {
		return nil
	}

	unlock, err := s.lockExclusive()
	if err != nil {
		return err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return err
	}
	if !s.needsLibraryMigrationLocked() {
		return nil
	}

	next := s.cloneIndexLocked()
	written, replaced, changed, err := s.migrateIndexToLibraryLocked(&next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return err
	}
	if !changed {
		return nil
	}
	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)
	return nil
}

func (s *Store) needsLibraryMigrationLocked() bool {
	for _, p := range s.index.Profiles {
		if len(p.ServerIDs) == 0 && p.BlobFile != "" {
			return true
		}
	}
	return false
}

func (s *Store) rollbackSecretsAndBlobsLocked(items []secretBlobRef) {
	for _, w := range items {
		if w.secretRef != "" {
			_ = s.backend.Delete(w.secretRef)
		}
		if w.blobFile != "" {
			s.removeBlobLocked(w.blobFile)
		}
	}
}

func (s *Store) cleanupSecretsAndBlobsLocked(items []secretBlobRef) {
	for _, old := range items {
		if old.secretRef != "" {
			_ = s.backend.Delete(old.secretRef)
		}
		if old.blobFile != "" {
			s.removeBlobLocked(old.blobFile)
		}
	}
}

type serverLookupKey struct {
	subID string
	hash  [32]byte
}

func (s *Store) loadLibraryIdentityMapLocked(servers []ServerMeta) map[serverLookupKey]string {
	s.pruneIdentityCacheLocked(servers)
	out := make(map[serverLookupKey]string, len(servers))
	for _, srv := range servers {
		h, ok := s.serverIdentityHashLocked(srv)
		if !ok {
			continue
		}
		k := serverLookupKey{subID: srv.SubscriptionID, hash: h}
		if _, exists := out[k]; !exists {
			out[k] = srv.ID
		}
	}
	return out
}

func (s *Store) decryptServerEntryLocked(srv ServerMeta) (config.Link, error) {
	ciphertext, err := s.readBlobLocked(srv.BlobFile)
	if err != nil {
		return config.Link{}, fmt.Errorf("profiles: read server blob: %w", err)
	}
	key, err := s.backend.Get(srv.SecretRef)
	if err != nil {
		return config.Link{}, fmt.Errorf("profiles: fetch server secret: %w", err)
	}
	defer clear(key)
	link, err := decryptServerBlob(SchemaVersion, srv.ID, srv.SecretRef, key, ciphertext)
	if err != nil {
		return config.Link{}, err
	}
	if srv.Name != "" {
		link.Name = srv.Name
	}
	return link, nil
}

func (s *Store) writeNewServerEntryLocked(link config.Link, displayName, subID string, tags []string, now time.Time) (ServerMeta, secretBlobRef, error) {
	srvID, err := newProfileID()
	if err != nil {
		return ServerMeta{}, secretBlobRef{}, err
	}
	name := sanitizeServerDisplayName(displayName, link.Server)
	link.Name = name
	ver := uint64(1)
	secretRef := formatServerSecretRef(srvID, ver)
	blobFile := formatServerBlobFile(srvID, ver)

	ciphertext, key, err := encryptServerBlob(SchemaVersion, srvID, secretRef, link)
	if err != nil {
		return ServerMeta{}, secretBlobRef{}, err
	}
	defer clear(key)

	if err := s.writeBlobLocked(blobFile, ciphertext); err != nil {
		return ServerMeta{}, secretBlobRef{}, err
	}
	if err := s.backend.Set(secretRef, key); err != nil {
		s.removeBlobLocked(blobFile)
		return ServerMeta{}, secretBlobRef{}, fmt.Errorf("profiles: store server secret: %w", err)
	}

	idHash := serverIdentityKey(link)
	meta := ServerMeta{
		ID:             srvID,
		Name:           name,
		Address:        link.Server,
		PortLow:        link.PortLow,
		PortHigh:       link.PortHigh,
		HasRelays:      len(link.Via) > 0,
		RelayCount:     len(link.Via),
		SubscriptionID: strings.TrimSpace(subID),
		Tags:           sanitizeTags(tags),
		SecretRef:      secretRef,
		SecretVer:      ver,
		BlobFile:       blobFile,
		IdentityHash:   formatServerIdentityHash(idHash),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	s.cacheServerIdentityLocked(srvID, ver, idHash)
	return meta, secretBlobRef{secretRef: secretRef, blobFile: blobFile}, nil
}

func (s *Store) writeUpdatedServerEntryLocked(prev ServerMeta, link config.Link, displayName string, tags []string, now time.Time) (ServerMeta, secretBlobRef, secretBlobRef, error) {
	name := sanitizeServerDisplayName(displayName, link.Server)
	link.Name = name
	nextVer := prev.SecretVer + 1
	if nextVer == 0 {
		nextVer = 1
	}
	secretRef := formatServerSecretRef(prev.ID, nextVer)
	blobFile := formatServerBlobFile(prev.ID, nextVer)

	ciphertext, key, err := encryptServerBlob(SchemaVersion, prev.ID, secretRef, link)
	if err != nil {
		return ServerMeta{}, secretBlobRef{}, secretBlobRef{}, err
	}
	defer clear(key)

	if err := s.writeBlobLocked(blobFile, ciphertext); err != nil {
		return ServerMeta{}, secretBlobRef{}, secretBlobRef{}, err
	}
	if err := s.backend.Set(secretRef, key); err != nil {
		s.removeBlobLocked(blobFile)
		return ServerMeta{}, secretBlobRef{}, secretBlobRef{}, fmt.Errorf("profiles: store server secret: %w", err)
	}

	updated := prev.Clone()
	updated.Name = name
	if updated.Address != link.Server {
		updated.LastLatencyMs = 0
		updated.LastProbeAt = time.Time{}
		updated.LastProbeOK = nil
	}
	updated.Address = link.Server
	updated.PortLow = link.PortLow
	updated.PortHigh = link.PortHigh
	updated.HasRelays = len(link.Via) > 0
	updated.RelayCount = len(link.Via)
	if tags != nil {
		updated.Tags = sanitizeTags(tags)
	}
	idHash := serverIdentityKey(link)
	updated.SecretRef = secretRef
	updated.SecretVer = nextVer
	updated.BlobFile = blobFile
	updated.IdentityHash = formatServerIdentityHash(idHash)
	updated.UpdatedAt = now
	s.cacheServerIdentityLocked(updated.ID, nextVer, idHash)

	return updated,
		secretBlobRef{secretRef: secretRef, blobFile: blobFile},
		secretBlobRef{secretRef: prev.SecretRef, blobFile: prev.BlobFile},
		nil
}

func (s *Store) writeProfileAuthBlobLocked(profileID string, ver uint64, auth *config.SOCKS5Auth) (string, string, secretBlobRef, error) {
	if auth == nil {
		return "", "", secretBlobRef{}, nil
	}
	raw, err := json.Marshal(profileAuthBlobPayload{SOCKS5Auth: auth})
	if err != nil {
		return "", "", secretBlobRef{}, err
	}
	defer clear(raw)

	secretRef := formatSecretRef(profileID, ver)
	blobFile := formatBlobFile(profileID, ver)
	ciphertext, key, err := encryptProfileBlob(SchemaVersion, profileID, secretRef, raw)
	if err != nil {
		return "", "", secretBlobRef{}, err
	}
	defer clear(key)

	if err := s.writeBlobLocked(blobFile, ciphertext); err != nil {
		return "", "", secretBlobRef{}, err
	}
	if err := s.backend.Set(secretRef, key); err != nil {
		s.removeBlobLocked(blobFile)
		return "", "", secretBlobRef{}, fmt.Errorf("profiles: store profile auth secret: %w", err)
	}
	return secretRef, blobFile, secretBlobRef{secretRef: secretRef, blobFile: blobFile}, nil
}

func (s *Store) readProfileAuthBlobLocked(meta ProfileMeta) (*config.SOCKS5Auth, error) {
	if !meta.HasAuth || meta.BlobFile == "" || meta.SecretRef == "" {
		return nil, nil
	}
	ciphertext, err := s.readBlobLocked(meta.BlobFile)
	if err != nil {
		return nil, fmt.Errorf("profiles: read encrypted auth blob: %w", err)
	}
	key, err := s.backend.Get(meta.SecretRef)
	if err != nil {
		return nil, fmt.Errorf("profiles: fetch auth secret: %w", err)
	}
	defer clear(key)

	plain, err := decryptProfileBlob(SchemaVersion, meta.ID, meta.SecretRef, key, ciphertext)
	if err != nil {
		return nil, err
	}
	defer clear(plain)

	var p profileAuthBlobPayload
	if err := json.Unmarshal(plain, &p); err != nil {
		return nil, errors.New("profiles: corrupted profile auth payload")
	}
	return p.SOCKS5Auth, nil
}

// builtinSourceSnapshot captures the complete remote source configuration of a
// built-in RuleSet template (primary/mirror parts and legacy URL arrays).
type builtinSourceSnapshot struct {
	remoteURL  string
	remoteURLs []string
	parts      []RuleSetSourcePart
}

func cloneRuleSetSourceParts(parts []RuleSetSourcePart) []RuleSetSourcePart {
	if len(parts) == 0 {
		return nil
	}
	out := make([]RuleSetSourcePart, len(parts))
	for i, p := range parts {
		out[i] = p.Clone()
	}
	return out
}

func ruleSetSourcePartsEqual(a, b []RuleSetSourcePart) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Tag != b[i].Tag || a[i].URL != b[i].URL || a[i].Required != b[i].Required || !slices.Equal(a[i].Mirrors, b[i].Mirrors) {
			return false
		}
	}
	return true
}

// legacyBuiltinSourceSnapshots returns the exact source configurations shipped by
// earlier client builds for built-in templates whose upstream endpoints later broke
// (HTTP 404) or moved to newer public URLs. Used only to upgrade untouched built-in
// source metadata; user-custom URLs and cached entries are always preserved.
func legacyBuiltinSourceSnapshots(id string) []builtinSourceSnapshot {
	makeSnap := func(parts ...RuleSetSourcePart) builtinSourceSnapshot {
		urls := make([]string, len(parts))
		for i, p := range parts {
			urls[i] = p.URL
		}
		return builtinSourceSnapshot{
			remoteURL:  urls[0],
			remoteURLs: urls,
			parts:      parts,
		}
	}
	switch strings.TrimSpace(id) {
	case BuiltinRuleSetBypassRUID:
		return []builtinSourceSnapshot{makeSnap(
			RuleSetSourcePart{
				Tag:      "geoip-ru",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-ru.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/ru.srs"},
				Required: true,
			},
			RuleSetSourcePart{
				Tag:      "geosite-ru",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-ru.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/ru.srs"},
				Required: true,
			},
			RuleSetSourcePart{
				Tag:      "geosite-category-ru",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ru.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ru.srs"},
				Required: true,
			},
			RuleSetSourcePart{
				Tag:      "geosite-ru-available-only-inside",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-ru-available-only-inside.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/ru-available-only-inside.srs"},
				Required: true,
			},
		)}
	case BuiltinRuleSetBypassIranID:
		return []builtinSourceSnapshot{makeSnap(
			RuleSetSourcePart{
				Tag:      "geoip-ir",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-ir.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/ir.json"},
				Required: true,
			},
			RuleSetSourcePart{
				Tag:      "geosite-ir",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-ir.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ir.json"},
				Required: true,
			},
		)}
	case BuiltinRuleSetBypassChinaID:
		return []builtinSourceSnapshot{makeSnap(
			RuleSetSourcePart{
				Tag:      "geoip-cn",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/cn.json"},
				Required: true,
			},
			RuleSetSourcePart{
				Tag:      "geosite-cn",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.json"},
				Required: true,
			},
		)}
	case BuiltinRuleSetProxyChinaBlockedID:
		return []builtinSourceSnapshot{makeSnap(
			RuleSetSourcePart{
				Tag:      "geosite-geolocation-!cn",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-geolocation-!cn.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/geolocation-!cn.srs"},
				Required: true,
			},
		)}
	case BuiltinRuleSetBlockAdsID:
		return []builtinSourceSnapshot{makeSnap(
			RuleSetSourcePart{
				Tag:      "geosite-category-ads-all",
				URL:      "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ads-all.srs",
				Mirrors:  []string{"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ads-all.json"},
				Required: true,
			},
		)}
	default:
		return nil
	}
}

func matchesLegacyBuiltinSource(rs RuleSet, legacy builtinSourceSnapshot) bool {
	if rs.RemoteURL != "" && rs.RemoteURL != legacy.remoteURL {
		return false
	}
	if len(rs.RemoteURLs) > 0 && !slices.Equal(rs.RemoteURLs, legacy.remoteURLs) {
		return false
	}
	if len(rs.SourceParts) > 0 && !ruleSetSourcePartsEqual(rs.SourceParts, legacy.parts) {
		return false
	}
	return true
}

// upgradeLegacyBuiltinSource replaces obsolete built-in source endpoints with the
// current template endpoints while leaving entries, Enabled/GloballyDisabled flags,
// LocalEdited state, LastFetchedAt, LastBytes, LastError, and user overrides intact.
func upgradeLegacyBuiltinSource(dst *RuleSet, tpl RuleSet) bool {
	if dst == nil || !dst.BuiltIn {
		return false
	}
	for _, legacy := range legacyBuiltinSourceSnapshots(tpl.ID) {
		if !matchesLegacyBuiltinSource(*dst, legacy) {
			continue
		}
		if dst.RemoteURL == tpl.RemoteURL &&
			slices.Equal(dst.RemoteURLs, tpl.RemoteURLs) &&
			ruleSetSourcePartsEqual(dst.SourceParts, tpl.SourceParts) {
			return false
		}
		dst.RemoteURL = tpl.RemoteURL
		dst.RemoteURLs = slices.Clone(tpl.RemoteURLs)
		dst.SourceParts = cloneRuleSetSourceParts(tpl.SourceParts)
		return true
	}
	return false
}

func mergeBuiltinRuleSetTemplates(stored []RuleSet) ([]RuleSet, bool) {
	templates := BuiltinRuleSetTemplates()
	if len(stored) == 0 {
		return templates, len(templates) > 0
	}
	out := make([]RuleSet, len(stored))
	idxByID := make(map[string]int, len(stored))
	for i, rs := range stored {
		out[i] = rs.Clone()
		idxByID[strings.ToLower(strings.TrimSpace(rs.ID))] = i
	}
	changed := false
	for _, tpl := range templates {
		key := strings.ToLower(strings.TrimSpace(tpl.ID))
		if idx, exists := idxByID[key]; exists {
			if out[idx].BuiltIn && isObsoleteBuiltinDescription(key, out[idx].Description) {
				out[idx].Description = tpl.Description
				changed = true
			}
			// Upgrade known obsolete built-in endpoints (e.g. upstream 404s) to the current
			// template source config without touching cached entries, flags, or custom URLs.
			if out[idx].BuiltIn && upgradeLegacyBuiltinSource(&out[idx], tpl) {
				changed = true
			}
			// Backfill newly introduced upstream RemoteURLs / TemplateKey / Tags / Country / SourceParts
			// onto older stored built-in templates WITHOUT overwriting user-edited domains or Enabled flags.
			if out[idx].BuiltIn && out[idx].RemoteURL == "" && len(out[idx].RemoteURLs) == 0 && len(tpl.RemoteURLs) > 0 {
				out[idx].RemoteURLs = slices.Clone(tpl.RemoteURLs)
				out[idx].RemoteURL = tpl.RemoteURLs[0]
				changed = true
			}
			if out[idx].BuiltIn && out[idx].TemplateKey == "" && tpl.TemplateKey != "" {
				out[idx].TemplateKey = tpl.TemplateKey
				changed = true
			}
			if out[idx].BuiltIn && out[idx].Country == "" && tpl.Country != "" {
				out[idx].Country = tpl.Country
				changed = true
			}
			if out[idx].BuiltIn && len(out[idx].Tags) == 0 && len(tpl.Tags) > 0 {
				out[idx].Tags = slices.Clone(tpl.Tags)
				changed = true
			}
			if out[idx].BuiltIn && len(out[idx].SourceParts) == 0 && len(tpl.SourceParts) > 0 {
				// Preserve legacy AntiZapret pointing to Re:filter losslessly and flag MigrationHint!
				if strings.EqualFold(out[idx].ID, BuiltinRuleSetProxyAntiZapretID) && hasLegacyRefilterURLs(out[idx]) {
					if out[idx].MigrationHint == "" {
						out[idx].MigrationHint = MigrationHintLegacyAntiZapretRefilter
						changed = true
					}
				} else {
					out[idx].SourceParts = make([]RuleSetSourcePart, len(tpl.SourceParts))
					for pi, part := range tpl.SourceParts {
						out[idx].SourceParts[pi] = part.Clone()
					}
					changed = true
				}
			}
			// Also flag legacy AntiZapret pointing to Re:filter even if SourceParts was already empty/custom.
			if out[idx].BuiltIn && strings.EqualFold(out[idx].ID, BuiltinRuleSetProxyAntiZapretID) && hasLegacyRefilterURLs(out[idx]) {
				if out[idx].MigrationHint == "" {
					out[idx].MigrationHint = MigrationHintLegacyAntiZapretRefilter
					changed = true
				}
			}
			continue
		}
		out = append(out, tpl.Clone())
		changed = true
	}
	return out, changed
}

func ensureBuiltinsInIndex(next *indexFile) bool {
	merged, changed := mergeBuiltinRuleSetTemplates(next.RuleSets)
	if changed || !next.BuiltinsSeeded {
		next.RuleSets = merged
		next.BuiltinsSeeded = true
		return true
	}
	return false
}

func (s *Store) migrateIndexToLibraryLocked(next *indexFile) (written []secretBlobRef, replaced []secretBlobRef, changed bool, err error) {
	idByKey := s.loadLibraryIdentityMapLocked(next.Servers)
	srvByID := make(map[string]ServerMeta, len(next.Servers))
	for _, srv := range next.Servers {
		srvByID[srv.ID] = srv
	}

	if ensureBuiltinsInIndex(next) {
		changed = true
	}

	for idx := range next.Profiles {
		p := next.Profiles[idx]
		if len(p.ServerIDs) > 0 || p.BlobFile == "" {
			continue
		}

		ciphertext, rerr := s.readBlobLocked(p.BlobFile)
		if rerr != nil {
			return written, nil, false, fmt.Errorf("profiles: migrate read blob %s: %w", p.ID, rerr)
		}
		key, kerr := s.backend.Get(p.SecretRef)
		if kerr != nil {
			return written, nil, false, fmt.Errorf("profiles: migrate fetch secret %s: %w", p.ID, kerr)
		}
		plain, derr := decryptProfileBlob(SchemaVersion, p.ID, p.SecretRef, key, ciphertext)
		clear(key)
		if derr != nil {
			return written, nil, false, derr
		}

		var cfg *config.Client
		if p.ModeDefaults.AllowEmptySOCKS5 {
			cfg, err = config.ParseClientJSONWithOptions(plain, false)
		} else {
			cfg, err = config.ParseClientJSON(plain)
		}
		clear(plain)
		if err != nil {
			return written, nil, false, classifyConfigError(err, nil)
		}
		links, serr := cfg.Servers()
		if serr != nil {
			return written, nil, false, classifyConfigError(serr, cfg)
		}

		serverIDs := make([]string, 0, len(links))
		serverNames := make([]string, 0, len(links))
		nameToServerID := make(map[string]string, len(links))

		for _, link := range links {
			dispName := sanitizeServerDisplayName(link.Name, link.Server)
			if len(links) == 1 && link.Name == "" && p.Name != "" {
				dispName = sanitizeServerDisplayName(p.Name, link.Server)
			}
			lk := serverLookupKey{subID: p.SubscriptionID, hash: serverIdentityKey(link)}
			srvID, ok := idByKey[lk]
			if !ok {
				ts := p.CreatedAt
				if ts.IsZero() {
					ts = time.Now().UTC()
				}
				srvMeta, wref, werr := s.writeNewServerEntryLocked(link, dispName, p.SubscriptionID, nil, ts)
				if werr != nil {
					return written, nil, false, werr
				}
				written = append(written, wref)
				next.Servers = append(next.Servers, srvMeta)
				srvByID[srvMeta.ID] = srvMeta
				idByKey[lk] = srvMeta.ID
				srvID = srvMeta.ID
			}
			srvMeta := srvByID[srvID]
			serverIDs = append(serverIDs, srvID)
			serverNames = append(serverNames, srvMeta.Name)
			if link.Name != "" {
				nameToServerID[link.Name] = srvID
			}
		}

		rules := slices.Clone(p.RoutingRules)
		for _, site := range orderedPinSites(cfg.Balance.Pin) {
			targetID := nameToServerID[cfg.Balance.Pin[site]]
			ruleID, idErr := newProfileID()
			if idErr != nil {
				return written, nil, false, idErr
			}
			rules = append(rules, pinEntryToRouteRule(ruleID, site, targetID, srvByID[targetID].Name))
		}

		oldRef := secretBlobRef{secretRef: p.SecretRef, blobFile: p.BlobFile}
		nextVer := p.SecretVer + 1
		if nextVer == 0 {
			nextVer = 1
		}

		var newSecretRef, newBlobFile string
		if cfg.SOCKS5Auth != nil {
			var wref secretBlobRef
			newSecretRef, newBlobFile, wref, err = s.writeProfileAuthBlobLocked(p.ID, nextVer, cfg.SOCKS5Auth)
			if err != nil {
				return written, nil, false, err
			}
			written = append(written, wref)
		}

		replaced = append(replaced, oldRef)

		p.ServerIDs = serverIDs
		p.ServerCount = len(serverIDs)
		p.ServerNames = serverNames
		p.BalanceMode = cfg.Balance.Mode
		p.BalanceActive = cfg.Balance.Active
		p.Failover = cloneBoolPtr(cfg.Balance.Failover)
		p.SOCKS5 = cfg.SOCKS5
		p.HTTP = cfg.HTTP
		p.BlockQUIC = cloneBoolPtr(cfg.BlockQUIC)
		p.DisableUDP = cfg.DisableUDP
		p.IdleReapSec = cfg.IdleReapSec
		p.IdleJunkSec = cfg.IdleJunkSec
		rot := cfg.Rotation
		if rot != (config.Rotation{}) {
			p.Rotation = cloneRotationPtr(&rot)
		}
		p.RoutingRules = rules
		p.HasAuth = cfg.SOCKS5Auth != nil
		p.SecretRef = newSecretRef
		p.SecretVer = nextVer
		p.BlobFile = newBlobFile

		next.Profiles[idx] = p
		changed = true
	}

	return written, replaced, changed, nil
}

// The router uses the first matching rule, whereas balance.pin chooses the
// closest parent. Sort only the imported pins, never user-ordered rules.
func orderedPinSites(pins map[string]string) []string {
	sites := make([]string, 0, len(pins))
	for site := range pins {
		sites = append(sites, site)
	}
	slices.SortFunc(sites, func(a, b string) int {
		a, b = config.NormalizePinHost(a), config.NormalizePinHost(b)
		_, errA := netip.ParseAddr(a)
		_, errB := netip.ParseAddr(b)
		switch {
		case errA == nil && errB != nil:
			return -1
		case errA != nil && errB == nil:
			return 1
		case errA != nil && len(a) != len(b):
			return len(b) - len(a)
		default:
			return strings.Compare(a, b)
		}
	})
	return sites
}

func pinEntryToRouteRule(ruleID, site, targetID, dispTarget string) RouteRule {
	norm := config.NormalizePinHost(site)
	trimmed := strings.TrimSuffix(strings.TrimPrefix(norm, "["), "]")
	matchType := RouteMatchDomain
	val := norm
	if ip, err := netip.ParseAddr(trimmed); err == nil {
		ip = ip.Unmap()
		matchType = RouteMatchCIDR
		val = netip.PrefixFrom(ip, ip.BitLen()).String()
	}
	return RouteRule{
		ID:         ruleID,
		Enabled:    true,
		MatchType:  matchType,
		Value:      val,
		Action:     RouteActionServer,
		ServerID:   targetID,
		ServerName: SanitizeText(dispTarget),
		Strict:     true,
	}
}

func resolveProfileServerNames(p *ProfileMeta, servers []ServerMeta) {
	if p == nil || len(servers) == 0 {
		return
	}
	srvNameByID := make(map[string]string, len(servers))
	for _, srv := range servers {
		if srv.ID != "" && srv.Name != "" {
			srvNameByID[srv.ID] = srv.Name
		}
	}
	if len(p.ServerIDs) > 0 {
		names := make([]string, len(p.ServerIDs))
		for i, sid := range p.ServerIDs {
			if resolved, ok := srvNameByID[sid]; ok {
				names[i] = resolved
			} else if i < len(p.ServerNames) {
				names[i] = p.ServerNames[i]
			}
		}
		p.ServerNames = names
		p.ServerCount = len(p.ServerIDs)
	}
	for i := range p.RoutingRules {
		if p.RoutingRules[i].Action == RouteActionServer && p.RoutingRules[i].ServerID != "" {
			if resolved, ok := srvNameByID[p.RoutingRules[i].ServerID]; ok {
				p.RoutingRules[i].ServerName = resolved
			}
		}
	}
	if p.NormalizedDefaultRouteAction() == RouteActionServer && p.DefaultRouteServerID != "" {
		if resolved, ok := srvNameByID[p.DefaultRouteServerID]; ok {
			p.DefaultRouteServerName = resolved
		}
	}
}

// buildClientConfigFromMeta builds the base transport/listener config.Client for
// a library-backed profile. Ordered profile RoutingRules (exact domain, suffix,
// keyword, CIDR/IP, RuleSets, direct/proxy/server/block) are evaluated directly
// by core.Router via StartRequest.Routing rather than being synthesized into
// legacy Balance.Pin (preventing exact-to-suffix collapse, duplicate rule
// re-application in Balancer, and false TUN domain-pin rejections under F01).
func buildClientConfigFromMeta(meta ProfileMeta, servers []config.Link, auth *config.SOCKS5Auth) *config.Client {
	links := make([]string, len(servers))
	for i, srv := range servers {
		links[i] = srv.String()
	}

	socks5Addr := meta.SOCKS5
	if socks5Addr == "" && !meta.ModeDefaults.AllowEmptySOCKS5 {
		socks5Addr = DefaultSOCKS5Listen
	}

	var rot config.Rotation
	if meta.Rotation != nil {
		rot = *meta.Rotation
	}

	return &config.Client{
		SOCKS5:     socks5Addr,
		HTTP:       meta.HTTP,
		SOCKS5Auth: auth,
		Links:      links,
		Balance: config.Balance{
			Mode:     meta.BalanceMode,
			Active:   meta.BalanceActive,
			Failover: cloneBoolPtr(meta.Failover),
		},
		BlockQUIC:   cloneBoolPtr(meta.BlockQUIC),
		DisableUDP:  meta.DisableUDP,
		IdleReapSec: meta.IdleReapSec,
		IdleJunkSec: meta.IdleJunkSec,
		Rotation:    rot,
	}
}

// ListServers returns a deep copy of all shared library servers.
// If legacy inline profiles exist on disk, ListServers transparently surfaces
// any migrated library state once EnsureLibrary has run (or synthesizes read-only
// server metadata if the store has not yet been migrated on disk).
func (s *Store) ListServers() []ServerMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshFromDiskSharedLocked()

	out := make([]ServerMeta, len(s.index.Servers))
	for i, srv := range s.index.Servers {
		out[i] = srv.Clone()
	}
	return out
}

// GetServerMeta returns non-secret metadata for a single library server by ID.
func (s *Store) GetServerMeta(id string) (ServerMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshFromDiskSharedLocked(); err != nil {
		return ServerMeta{}, err
	}
	for _, srv := range s.index.Servers {
		if srv.ID == id {
			return srv.Clone(), nil
		}
	}
	return ServerMeta{}, ErrServerNotFound
}

// LoadServer decrypts and returns a single library server by ID.
func (s *Store) LoadServer(id string) (*LoadedServer, error) {
	s.mu.Lock()
	var unlock func()
	if !s.inMemoryOnly {
		var err error
		unlock, err = s.lockShared()
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if err := s.loadIndexLocked(); err != nil {
			unlock()
			s.mu.Unlock()
			return nil, err
		}
	}
	var meta ServerMeta
	found := false
	for _, srv := range s.index.Servers {
		if srv.ID == id {
			meta = srv.Clone()
			found = true
			break
		}
	}
	if !found {
		if unlock != nil {
			unlock()
		}
		s.mu.Unlock()
		return nil, ErrServerNotFound
	}
	link, err := s.decryptServerEntryLocked(meta)
	if unlock != nil {
		unlock()
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &LoadedServer{
		Meta:    meta,
		Link:    link,
		RawLink: link.String(),
	}, nil
}

// AddServerFromLink validates a protom:// link and stores it as a new ServerMeta
// in the shared library without creating a profile.
func (s *Store) AddServerFromLink(rawLink, name, subID string, tags []string) (ServerMeta, error) {
	link, err := config.ParseLink(strings.TrimSpace(rawLink))
	if err != nil {
		return ServerMeta{}, &ValidationError{
			Code:    CodeInvalidLink,
			Field:   "link",
			Message: RedactError(err),
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return ServerMeta{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ServerMeta{}, err
	}

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, merr
	}

	dispName := strings.TrimSpace(name)
	if dispName == "" {
		dispName = link.Name
	}
	srvMeta, wref, err := s.writeNewServerEntryLocked(link, dispName, subID, tags, time.Now().UTC())
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, err
	}
	written = append(written, wref)

	next.Servers = append(next.Servers, srvMeta)
	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)
	return srvMeta.Clone(), nil
}

// UpdateServer updates a shared server's link, display name, and/or tags in place.
// When rawLink is empty, the existing encrypted link credentials are preserved and
// updated with the new display name. All profiles referencing this server automatically
// reflect the updated server name and configuration.
func (s *Store) UpdateServer(id, rawLink, name string, tags []string) (ServerMeta, error) {
	var parsedLink *config.Link
	if strings.TrimSpace(rawLink) != "" {
		l, err := config.ParseLink(strings.TrimSpace(rawLink))
		if err != nil {
			return ServerMeta{}, &ValidationError{
				Code:    CodeInvalidLink,
				Field:   "link",
				Message: RedactError(err),
			}
		}
		parsedLink = &l
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return ServerMeta{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ServerMeta{}, err
	}

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, merr
	}

	srvIdx := -1
	for i, srv := range next.Servers {
		if srv.ID == id {
			srvIdx = i
			break
		}
	}
	if srvIdx < 0 {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, ErrServerNotFound
	}
	prev := next.Servers[srvIdx]

	var link config.Link
	if parsedLink != nil {
		link = *parsedLink
	} else {
		link, err = s.decryptServerEntryLocked(prev)
		if err != nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return ServerMeta{}, err
		}
	}

	dispName := strings.TrimSpace(name)
	if dispName == "" {
		if parsedLink != nil && parsedLink.Name != "" {
			dispName = parsedLink.Name
		} else {
			dispName = prev.Name
		}
	}

	now := time.Now().UTC()
	updated, wref, rref, err := s.writeUpdatedServerEntryLocked(prev, link, dispName, tags, now)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, err
	}
	written = append(written, wref)
	replaced = append(replaced, rref)

	next.Servers[srvIdx] = updated
	refreshReferencingProfilesServerMeta(&next, updated.ID, now)
	next.Revision++

	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)
	return updated.Clone(), nil
}

// DuplicateServer clones an existing library server into an independent manual
// library entry with a fresh ID and encrypted secret key.
func (s *Store) DuplicateServer(id, newName string) (ServerMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return ServerMeta{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ServerMeta{}, err
	}

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, merr
	}

	var src *ServerMeta
	for i := range next.Servers {
		if next.Servers[i].ID == id {
			src = &next.Servers[i]
			break
		}
	}
	if src == nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, ErrServerNotFound
	}

	link, err := s.decryptServerEntryLocked(*src)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, err
	}

	dispName := strings.TrimSpace(newName)
	if dispName == "" {
		dispName = src.Name + " (copy)"
	}

	dupMeta, wref, err := s.writeNewServerEntryLocked(link, dispName, "", src.Tags, time.Now().UTC())
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, err
	}
	written = append(written, wref)

	next.Servers = append(next.Servers, dupMeta)
	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ServerMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)
	return dupMeta.Clone(), nil
}

// RecordServerProbe updates non-secret probe latency and timestamp metadata on a library server.
func (s *Store) RecordServerProbe(id string, reachable bool, latencyMs int64, at time.Time) (ServerMeta, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	} else {
		at = at.UTC()
	}
	if latencyMs < 0 {
		latencyMs = 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return ServerMeta{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ServerMeta{}, err
	}

	next := s.cloneIndexLocked()
	idx := -1
	for i, srv := range next.Servers {
		if srv.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ServerMeta{}, ErrServerNotFound
	}

	okVal := reachable
	next.Servers[idx].LastProbeOK = &okVal
	next.Servers[idx].LastProbeAt = at
	if reachable {
		next.Servers[idx].LastLatencyMs = latencyMs
	} else {
		next.Servers[idx].LastLatencyMs = 0
	}
	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		return ServerMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return next.Servers[idx].Clone(), nil
}

// InspectServerImpact reports all profiles referencing serverID (either in their
// ordered server list or in profile routing rules) without mutating state.
func (s *Store) InspectServerImpact(serverID string) ServerImpact {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshFromDiskSharedLocked()
	return computeServerImpact(&s.index, serverID, "")
}

func computeServerImpact(idx *indexFile, serverID, activeProfileID string) ServerImpact {
	out := ServerImpact{ServerID: serverID}
	for _, srv := range idx.Servers {
		if srv.ID == serverID {
			out.ServerName = srv.Name
			break
		}
	}
	for _, p := range idx.Profiles {
		inServers := slices.Contains(p.ServerIDs, serverID)
		inRules := false
		for _, r := range p.RoutingRules {
			if r.Action == RouteActionServer && (r.ServerID == serverID || (r.ServerID == "" && out.ServerName != "" && r.ServerName == out.ServerName)) {
				inRules = true
				break
			}
		}
		if !inRules && p.NormalizedDefaultRouteAction() == RouteActionServer &&
			(p.DefaultRouteServerID == serverID || (p.DefaultRouteServerID == "" && out.ServerName != "" && p.DefaultRouteServerName == out.ServerName)) {
			inRules = true
		}
		if !inServers && !inRules {
			continue
		}
		out.Profiles = append(out.Profiles, ProfileImpactRef{
			ProfileID:    p.ID,
			ProfileName:  p.Name,
			InServers:    inServers,
			InRules:      inRules,
			IsOnlyServer: inServers && len(p.ServerIDs) == 1,
			IsActive:     activeProfileID != "" && p.ID == activeProfileID,
		})
	}
	return out
}

// DeleteServer removes serverID from the shared library while enforcing active-profile
// last-server protection and either replacing or cleanly unlinking references across
// profiles and routing rules.
func (s *Store) DeleteServer(serverID string, opts DeleteServerOptions) error {
	serverID = strings.TrimSpace(serverID)
	replID := strings.TrimSpace(opts.ReplacementServerID)
	if replID != "" && replID == serverID {
		return errors.New("profiles: replacement server must differ from deleted server")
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
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return merr
	}

	srvIdx := -1
	for i, srv := range next.Servers {
		if srv.ID == serverID {
			srvIdx = i
			break
		}
	}
	if srvIdx < 0 {
		s.rollbackSecretsAndBlobsLocked(written)
		return ErrServerNotFound
	}
	removedSrv := next.Servers[srvIdx]

	var replSrv *ServerMeta
	if replID != "" {
		for i := range next.Servers {
			if next.Servers[i].ID == replID {
				replSrv = &next.Servers[i]
				break
			}
		}
		if replSrv == nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return fmt.Errorf("%w: replacement %q", ErrServerNotFound, replID)
		}
	}

	impact := computeServerImpact(&next, serverID, strings.TrimSpace(opts.ActiveProfileID))
	if len(impact.Profiles) > 0 && replSrv == nil && !opts.UnlinkFromProfiles {
		s.rollbackSecretsAndBlobsLocked(written)
		return ErrServerInUse
	}
	for _, ref := range impact.Profiles {
		if ref.IsOnlyServer && ref.IsActive && replSrv == nil && !opts.ForceDeleteActiveLastServer {
			s.rollbackSecretsAndBlobsLocked(written)
			return ErrLastServerOfActiveProfile
		}
		if ref.IsOnlyServer && !ref.IsActive && replSrv == nil && !opts.DeleteEmptyProfiles {
			s.rollbackSecretsAndBlobsLocked(written)
			return ErrProfileRequiresServer
		}
	}

	srvNameByID := make(map[string]string, len(next.Servers))
	for _, srv := range next.Servers {
		srvNameByID[srv.ID] = srv.Name
	}

	now := time.Now().UTC()
	keptProfiles := make([]ProfileMeta, 0, len(next.Profiles))
	for _, p := range next.Profiles {
		inServers := slices.Contains(p.ServerIDs, serverID)
		changedProfile := false

		if inServers {
			changedProfile = true
			newIDs := make([]string, 0, len(p.ServerIDs))
			seen := make(map[string]bool, len(p.ServerIDs))
			for _, sid := range p.ServerIDs {
				if sid == serverID {
					if replSrv != nil && !seen[replSrv.ID] {
						seen[replSrv.ID] = true
						newIDs = append(newIDs, replSrv.ID)
					}
					continue
				}
				if !seen[sid] {
					seen[sid] = true
					newIDs = append(newIDs, sid)
				}
			}
			if len(newIDs) == 0 {
				// Profile lost its last server (allowed only when DeleteEmptyProfiles or ForceDeleteActiveLastServer).
				if p.BlobFile != "" || p.SecretRef != "" {
					replaced = append(replaced, secretBlobRef{secretRef: p.SecretRef, blobFile: p.BlobFile})
				}
				continue
			}
			p.ServerIDs = newIDs
			p.ServerCount = len(newIDs)
			names := make([]string, len(newIDs))
			for i, sid := range newIDs {
				names[i] = srvNameByID[sid]
			}
			p.ServerNames = names
			if p.BalanceActive > len(newIDs) {
				p.BalanceActive = len(newIDs)
			}
		}

		if len(p.RoutingRules) > 0 {
			newRules := make([]RouteRule, 0, len(p.RoutingRules))
			for _, r := range p.RoutingRules {
				matchesRemoved := r.Action == RouteActionServer &&
					(r.ServerID == serverID || (r.ServerID == "" && r.ServerName == removedSrv.Name))
				if !matchesRemoved {
					newRules = append(newRules, r)
					continue
				}
				changedProfile = true
				if replSrv != nil {
					r.ServerID = replSrv.ID
					r.ServerName = replSrv.Name
					newRules = append(newRules, r)
				}
				// When unlinking without replacement, drop rules targeting the removed
				// server cleanly so no dangling/broken target remains.
			}
			p.RoutingRules = newRules
		}

		if p.NormalizedDefaultRouteAction() == RouteActionServer &&
			(p.DefaultRouteServerID == serverID || (p.DefaultRouteServerID == "" && p.DefaultRouteServerName == removedSrv.Name)) {
			changedProfile = true
			if replSrv != nil {
				p.DefaultRouteServerID = replSrv.ID
				p.DefaultRouteServerName = replSrv.Name
			} else {
				p.DefaultRouteAction = RouteActionProxy
				p.DefaultRouteServerID = ""
				p.DefaultRouteServerName = ""
			}
		}

		if changedProfile {
			p.SecretVer++
			p.UpdatedAt = now
		}
		keptProfiles = append(keptProfiles, p)
	}

	next.Profiles = keptProfiles
	next.Servers = append(next.Servers[:srvIdx], next.Servers[srvIdx+1:]...)
	replaced = append(replaced, secretBlobRef{secretRef: removedSrv.SecretRef, blobFile: removedSrv.BlobFile})
	next.Revision++

	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)
	return nil
}

// DetachSubscription converts all servers and profiles belonging to subID into
// local manual records (SubscriptionID = "") so removing a subscription without
// deleting its records preserves them seamlessly.
func (s *Store) DetachSubscription(subID string) (detachedProfiles, detachedServers int, err error) {
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return 0, 0, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.inMemoryOnly {
		if _, serr := os.Stat(s.dir); errors.Is(serr, os.ErrNotExist) {
			return 0, 0, nil
		}
	}

	unlock, err := s.lockExclusive()
	if err != nil {
		return 0, 0, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return 0, 0, err
	}

	next := s.cloneIndexLocked()
	now := time.Now().UTC()
	for i := range next.Profiles {
		if next.Profiles[i].SubscriptionID == subID {
			next.Profiles[i].SubscriptionID = ""
			next.Profiles[i].SecretVer++
			next.Profiles[i].UpdatedAt = now
			detachedProfiles++
		}
	}
	for i := range next.Servers {
		if next.Servers[i].SubscriptionID == subID {
			next.Servers[i].SubscriptionID = ""
			next.Servers[i].UpdatedAt = now
			detachedServers++
		}
	}
	if detachedProfiles == 0 && detachedServers == 0 {
		return 0, 0, nil
	}

	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		return 0, 0, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return detachedProfiles, detachedServers, nil
}

func refreshReferencingProfilesServerMeta(next *indexFile, updatedServerID string, now time.Time) {
	srvNameByID := make(map[string]string, len(next.Servers))
	for _, srv := range next.Servers {
		srvNameByID[srv.ID] = srv.Name
	}
	updatedName := srvNameByID[updatedServerID]

	for i := range next.Profiles {
		p := &next.Profiles[i]
		touched := false
		if slices.Contains(p.ServerIDs, updatedServerID) {
			names := make([]string, len(p.ServerIDs))
			for j, sid := range p.ServerIDs {
				names[j] = srvNameByID[sid]
			}
			p.ServerNames = names
			p.ServerCount = len(p.ServerIDs)
			touched = true
		}
		for rIdx := range p.RoutingRules {
			if p.RoutingRules[rIdx].ServerID == updatedServerID && updatedName != "" {
				p.RoutingRules[rIdx].ServerName = updatedName
				touched = true
			}
		}
		if p.DefaultRouteServerID == updatedServerID && updatedName != "" {
			p.DefaultRouteServerName = updatedName
			touched = true
		}
		if touched {
			p.UpdatedAt = now
		}
	}
}

// ListRuleSets returns all configured RuleSets, transparently including all built-in
// catalog templates (even on older stores on disk that predate newly added templates)
// without overwriting user-edited sets or existing Enabled flags.
func (s *Store) ListRuleSets() []RuleSet {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshFromDiskSharedLocked()

	if len(s.index.RuleSets) == 0 && !s.index.BuiltinsSeeded {
		return BuiltinRuleSetTemplates()
	}
	merged, _ := mergeBuiltinRuleSetTemplates(s.index.RuleSets)
	return merged
}

// GetRuleSet returns a single RuleSet by ID.
func (s *Store) GetRuleSet(id string) (RuleSet, error) {
	id = strings.TrimSpace(id)
	for _, rs := range s.ListRuleSets() {
		if rs.ID == id {
			return rs, nil
		}
	}
	return RuleSet{}, ErrRuleSetNotFound
}

// UpsertRuleSet validates and creates or updates a shared RuleSet.
func (s *Store) UpsertRuleSet(rs RuleSet) (RuleSet, error) {
	return s.upsertRuleSetMerged(rs, nil)
}

// upsertRuleSetMerged persists rs atomically. When merge is non-nil and an entry
// with the same ID already exists, merge receives the latest on-disk existing entry
// while the store lock is held so callers can preserve flags changed concurrently
// (for example an Enabled toggle racing with a remote content update).
func (s *Store) upsertRuleSetMerged(rs RuleSet, merge func(existing RuleSet, incoming *RuleSet)) (RuleSet, error) {
	norm, err := normalizeAndValidateRuleSet(rs)
	if err != nil {
		return RuleSet{}, err
	}
	if norm.ID == "" {
		id, gerr := newProfileID()
		if gerr != nil {
			return RuleSet{}, gerr
		}
		norm.ID = id
	}
	norm.UpdatedAt = time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return RuleSet{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return RuleSet{}, err
	}

	next := s.cloneIndexLocked()
	ensureBuiltinsInIndex(&next)

	found := false
	for i := range next.RuleSets {
		if next.RuleSets[i].ID == norm.ID {
			existing := next.RuleSets[i].Clone()
			if existing.BuiltIn {
				norm.BuiltIn = true
				if norm.TemplateKey == "" {
					norm.TemplateKey = existing.TemplateKey
				}
			}
			if merge != nil {
				merge(existing, &norm)
			}
			next.RuleSets[i] = norm.Clone()
			found = true
			break
		}
	}
	if !found {
		next.RuleSets = append(next.RuleSets, norm.Clone())
	}

	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		return RuleSet{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return norm.Clone(), nil
}

// SetRuleSetEnabled atomically updates the global Enabled flag of ruleSetID (seeding
// built-in catalog sets if needed) without losing any stored entries or metadata.
// When enabled is false, GloballyDisabled is also set true so profiles referencing
// this source immediately honor the explicit global disable.
func (s *Store) SetRuleSetEnabled(ruleSetID string, enabled bool) (RuleSet, error) {
	rs, _, err := s.SetRuleSetGloballyDisabled(ruleSetID, !enabled)
	return rs, err
}

// SetRuleSetGloballyDisabled explicitly disables or re-enables a shared library RuleSet
// across all profiles and returns the updated RuleSet together with the affected-profile
// impact report so UIs can warn the user clearly before/after global disable (R1).
func (s *Store) SetRuleSetGloballyDisabled(ruleSetID string, disabled bool) (RuleSet, RuleSetImpact, error) {
	ruleSetID = strings.TrimSpace(ruleSetID)
	if ruleSetID == "" {
		return RuleSet{}, RuleSetImpact{}, ErrRuleSetNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return RuleSet{}, RuleSetImpact{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return RuleSet{}, RuleSetImpact{}, err
	}

	next := s.cloneIndexLocked()
	ensureBuiltinsInIndex(&next)

	rsIdx := -1
	for i := range next.RuleSets {
		if strings.EqualFold(next.RuleSets[i].ID, ruleSetID) {
			rsIdx = i
			break
		}
	}
	if rsIdx < 0 {
		return RuleSet{}, RuleSetImpact{}, ErrRuleSetNotFound
	}

	next.RuleSets[rsIdx].GloballyDisabled = disabled
	next.RuleSets[rsIdx].Enabled = !disabled
	next.RuleSets[rsIdx].UpdatedAt = time.Now().UTC()
	next.Revision++

	impact := computeRuleSetImpact(&next, next.RuleSets[rsIdx].ID)
	data, err := s.commitIndexLocked(next)
	if err != nil {
		return RuleSet{}, RuleSetImpact{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return next.RuleSets[rsIdx].Clone(), impact, nil
}

// AttachRuleSetToProfile atomically attaches or detaches ruleSetID on profileID using
// profile-bound RuleSetLinks (R1). It NEVER mutates global RuleSet.Enabled on other profiles.
// When attach is false, ruleSetID is removed from profile.RuleSetLinks, profile.RuleSetIDs,
// and any RouteMatchRuleSet entries in profile.RoutingRules.
func (s *Store) AttachRuleSetToProfile(profileID, ruleSetID string, attach bool) (ProfileMeta, RuleSet, error) {
	profileID = strings.TrimSpace(profileID)
	ruleSetID = strings.TrimSpace(ruleSetID)
	if profileID == "" {
		return ProfileMeta{}, RuleSet{}, ErrProfileNotFound
	}
	if ruleSetID == "" {
		return ProfileMeta{}, RuleSet{}, ErrRuleSetNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return ProfileMeta{}, RuleSet{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ProfileMeta{}, RuleSet{}, err
	}

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, RuleSet{}, merr
	}
	ensureBuiltinsInIndex(&next)

	pIdx := -1
	for i := range next.Profiles {
		if next.Profiles[i].ID == profileID {
			pIdx = i
			break
		}
	}
	if pIdx < 0 {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, RuleSet{}, ErrProfileNotFound
	}

	rsIdx := -1
	for i := range next.RuleSets {
		if strings.EqualFold(next.RuleSets[i].ID, ruleSetID) {
			rsIdx = i
			break
		}
	}
	if rsIdx < 0 {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, RuleSet{}, ErrRuleSetNotFound
	}

	canonRSID := next.RuleSets[rsIdx].ID
	canonRSName := next.RuleSets[rsIdx].Name
	now := time.Now().UTC()
	prof := &next.Profiles[pIdx]

	// Materialize legacy RuleSetIDs into RuleSetLinks before mutating so existing
	// profile links keep their exact prior state without touching other profiles.
	materializeProfileRuleSetLinks(prof, next.RuleSets)

	if attach {
		foundLink := false
		for i := range prof.RuleSetLinks {
			if strings.EqualFold(strings.TrimSpace(prof.RuleSetLinks[i].RuleSetID), canonRSID) {
				prof.RuleSetLinks[i].RuleSetID = canonRSID
				prof.RuleSetLinks[i].Enabled = true
				foundLink = true
				break
			}
		}
		if !foundLink {
			prof.RuleSetLinks = append(prof.RuleSetLinks, ProfileRuleSetLink{
				RuleSetID: canonRSID,
				Enabled:   true,
			})
		}
		syncLegacyRuleSetIDsFromLinks(prof)
	} else {
		prof.RuleSetLinks = slices.DeleteFunc(slices.Clone(prof.RuleSetLinks), func(l ProfileRuleSetLink) bool {
			return strings.EqualFold(strings.TrimSpace(l.RuleSetID), canonRSID)
		})
		prof.RuleSetIDs = slices.DeleteFunc(slices.Clone(prof.RuleSetIDs), func(id string) bool {
			return strings.EqualFold(strings.TrimSpace(id), canonRSID)
		})
		if len(prof.RoutingRules) > 0 {
			keptRules := make([]RouteRule, 0, len(prof.RoutingRules))
			for _, rr := range prof.RoutingRules {
				if rr.MatchType == RouteMatchRuleSet {
					v := strings.TrimSpace(rr.Value)
					if strings.EqualFold(v, canonRSID) || (canonRSName != "" && strings.EqualFold(v, canonRSName)) {
						continue
					}
				}
				keptRules = append(keptRules, rr)
			}
			prof.RoutingRules = keptRules
		}
	}

	prof.SecretVer++
	prof.UpdatedAt = now
	next.Revision++

	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, RuleSet{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)

	retProf := next.Profiles[pIdx].Clone()
	resolveProfileServerNames(&retProf, next.Servers)
	return retProf, next.RuleSets[rsIdx].Clone(), nil
}

// ResetBuiltinRuleSet restores a built-in catalog RuleSet to its factory template entries.
func (s *Store) ResetBuiltinRuleSet(id string) (RuleSet, error) {
	id = strings.TrimSpace(id)
	var tpl *RuleSet
	for _, item := range BuiltinRuleSetTemplates() {
		if item.ID == id {
			cp := item.Clone()
			tpl = &cp
			break
		}
	}
	if tpl == nil {
		return RuleSet{}, ErrRuleSetNotFound
	}
	return s.UpsertRuleSet(*tpl)
}

// InspectRuleSetImpact lists all profiles referencing ruleSetID before edit or delete.
func (s *Store) InspectRuleSetImpact(ruleSetID string) RuleSetImpact {
	ruleSetID = strings.TrimSpace(ruleSetID)
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshFromDiskSharedLocked()
	return computeRuleSetImpact(&s.index, ruleSetID)
}

func computeRuleSetImpact(idx *indexFile, ruleSetID string) RuleSetImpact {
	out := RuleSetImpact{RuleSetID: ruleSetID}
	canonID := strings.TrimSpace(ruleSetID)
	for _, rs := range idx.RuleSets {
		if strings.EqualFold(rs.ID, canonID) {
			canonID = rs.ID
			out.RuleSetID = rs.ID
			out.RuleSetName = rs.Name
			break
		}
	}
	if out.RuleSetName == "" {
		for _, tpl := range BuiltinRuleSetTemplates() {
			if strings.EqualFold(tpl.ID, canonID) {
				canonID = tpl.ID
				out.RuleSetID = tpl.ID
				out.RuleSetName = tpl.Name
				break
			}
		}
	}
	matchesRef := func(val string) bool {
		v := strings.TrimSpace(val)
		if v == "" {
			return false
		}
		if canonID != "" && strings.EqualFold(v, canonID) {
			return true
		}
		return out.RuleSetName != "" && strings.EqualFold(v, out.RuleSetName)
	}
	for _, p := range idx.Profiles {
		inSetList := false
		for _, sid := range p.RuleSetIDs {
			if strings.EqualFold(strings.TrimSpace(sid), canonID) {
				inSetList = true
				break
			}
		}
		if !inSetList {
			for _, link := range p.RuleSetLinks {
				if strings.EqualFold(strings.TrimSpace(link.RuleSetID), canonID) {
					inSetList = true
					break
				}
			}
		}
		if !inSetList {
			for _, layer := range p.RoutingLayers {
				for _, sid := range layer.RuleSetIDs {
					if strings.EqualFold(strings.TrimSpace(sid), canonID) {
						inSetList = true
						break
					}
				}
				if inSetList {
					break
				}
				if layer.BypassLAN && strings.EqualFold(canonID, BuiltinRuleSetBypassLANID) {
					inSetList = true
					break
				}
			}
		}
		inRules := false
		for _, r := range p.RoutingRules {
			if r.MatchType == RouteMatchRuleSet && matchesRef(r.Value) {
				inRules = true
				break
			}
		}
		if !inSetList && !inRules {
			continue
		}
		out.Profiles = append(out.Profiles, ProfileImpactRef{
			ProfileID:   p.ID,
			ProfileName: p.Name,
			InRules:     true,
		})
	}
	return out
}

// DeleteRuleSet removes a custom ruleSetID from the Store. Built-in catalog RuleSets
// cannot be deleted (returns ErrBuiltinRuleSetProtected; use SetRuleSetEnabled or
// ResetBuiltinRuleSet instead). When referenced by profiles, unlinkFromProfiles must
// be true (cleanly removing those rule references), otherwise ErrRuleSetInUse is returned.
func (s *Store) DeleteRuleSet(ruleSetID string, unlinkFromProfiles bool) error {
	ruleSetID = strings.TrimSpace(ruleSetID)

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
	ensureBuiltinsInIndex(&next)

	rsIdx := -1
	for i, rs := range next.RuleSets {
		if strings.EqualFold(rs.ID, ruleSetID) {
			rsIdx = i
			break
		}
	}
	if rsIdx < 0 {
		return ErrRuleSetNotFound
	}
	targetRS := next.RuleSets[rsIdx]
	if targetRS.BuiltIn {
		return fmt.Errorf("%w: %q", ErrBuiltinRuleSetProtected, targetRS.ID)
	}

	impact := computeRuleSetImpact(&next, targetRS.ID)
	if len(impact.Profiles) > 0 && !unlinkFromProfiles {
		return ErrRuleSetInUse
	}

	matchesRef := func(val string) bool {
		v := strings.TrimSpace(val)
		if v == "" {
			return false
		}
		if strings.EqualFold(v, targetRS.ID) {
			return true
		}
		return targetRS.Name != "" && strings.EqualFold(v, targetRS.Name)
	}

	now := time.Now().UTC()
	for i := range next.Profiles {
		p := &next.Profiles[i]
		changed := false
		if len(p.RuleSetIDs) > 0 {
			keptIDs := make([]string, 0, len(p.RuleSetIDs))
			for _, id := range p.RuleSetIDs {
				if strings.EqualFold(strings.TrimSpace(id), targetRS.ID) {
					changed = true
					continue
				}
				keptIDs = append(keptIDs, id)
			}
			p.RuleSetIDs = keptIDs
		}
		if len(p.RuleSetLinks) > 0 {
			keptLinks := make([]ProfileRuleSetLink, 0, len(p.RuleSetLinks))
			for _, link := range p.RuleSetLinks {
				if strings.EqualFold(strings.TrimSpace(link.RuleSetID), targetRS.ID) {
					changed = true
					continue
				}
				keptLinks = append(keptLinks, link)
			}
			p.RuleSetLinks = keptLinks
		}
		if len(p.RoutingLayers) > 0 {
			for li := range p.RoutingLayers {
				if len(p.RoutingLayers[li].RuleSetIDs) > 0 {
					kept := make([]string, 0, len(p.RoutingLayers[li].RuleSetIDs))
					for _, sid := range p.RoutingLayers[li].RuleSetIDs {
						if strings.EqualFold(strings.TrimSpace(sid), targetRS.ID) {
							changed = true
							continue
						}
						kept = append(kept, sid)
					}
					p.RoutingLayers[li].RuleSetIDs = kept
				}
			}
		}
		if len(p.RoutingRules) > 0 {
			filtered := make([]RouteRule, 0, len(p.RoutingRules))
			for _, r := range p.RoutingRules {
				if r.MatchType == RouteMatchRuleSet && matchesRef(r.Value) {
					changed = true
					continue
				}
				filtered = append(filtered, r)
			}
			p.RoutingRules = filtered
		}
		if changed {
			p.SecretVer++
			p.UpdatedAt = now
		}
	}

	next.RuleSets = append(next.RuleSets[:rsIdx], next.RuleSets[rsIdx+1:]...)
	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		return err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return nil
}

func validateAndNormalizeProfileSpec(spec ProfileSpec, idx *indexFile) (ProfileSpec, []string, error) {
	out := spec
	out.Name = SanitizeText(strings.TrimSpace(out.Name))
	if out.Name == "" {
		return ProfileSpec{}, nil, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "name",
			Message: "profile name is required",
		}
	}
	out.SubscriptionID = strings.TrimSpace(out.SubscriptionID)

	if len(out.ServerIDs) == 0 {
		return ProfileSpec{}, nil, ErrProfileRequiresServer
	}

	srvByID := make(map[string]ServerMeta, len(idx.Servers))
	libraryNames := make([]string, len(idx.Servers))
	for i, srv := range idx.Servers {
		srvByID[srv.ID] = srv
		libraryNames[i] = srv.Name
	}

	dedupIDs := make([]string, 0, len(out.ServerIDs))
	serverNames := make([]string, 0, len(out.ServerIDs))
	seenSrv := make(map[string]bool, len(out.ServerIDs))
	for _, rawID := range out.ServerIDs {
		sid := strings.TrimSpace(rawID)
		if sid == "" || seenSrv[sid] {
			continue
		}
		srv, ok := srvByID[sid]
		if !ok {
			return ProfileSpec{}, nil, fmt.Errorf("%w: %q", ErrServerNotFound, sid)
		}
		seenSrv[sid] = true
		dedupIDs = append(dedupIDs, sid)
		serverNames = append(serverNames, srv.Name)
	}
	if len(dedupIDs) == 0 {
		return ProfileSpec{}, nil, ErrProfileRequiresServer
	}
	out.ServerIDs = dedupIDs

	bm := strings.ToLower(strings.TrimSpace(out.BalanceMode))
	switch bm {
	case "", "single", "site", "random":
		out.BalanceMode = bm
	default:
		return ProfileSpec{}, nil, &ValidationError{
			Code:    CodeInvalidBalance,
			Field:   "balance.mode",
			Message: `balance.mode must be "single", "site", or "random"`,
		}
	}
	if out.BalanceActive < 0 || out.BalanceActive > 10000 {
		return ProfileSpec{}, nil, &ValidationError{
			Code:    CodeInvalidBalance,
			Field:   "balance.active",
			Message: "balance.active must be >= 0",
		}
	}

	out.SOCKS5 = strings.TrimSpace(out.SOCKS5)
	if out.SOCKS5 == "" && !out.ModeDefaults.AllowEmptySOCKS5 {
		out.SOCKS5 = DefaultSOCKS5Listen
	}
	out.HTTP = strings.TrimSpace(out.HTTP)

	if !out.ModeDefaults.AllowExternalListen {
		if out.SOCKS5 != "" && !netx.IsLoopbackListen(out.SOCKS5) {
			return ProfileSpec{}, nil, &ValidationError{
				Code:    CodeExternalListen,
				Field:   "socks5",
				Message: fmt.Sprintf("socks5 listen address %q is not loopback; explicit approval is required", out.SOCKS5),
			}
		}
		if out.HTTP != "" && !netx.IsLoopbackListen(out.HTTP) {
			return ProfileSpec{}, nil, &ValidationError{
				Code:    CodeExternalListen,
				Field:   "http",
				Message: fmt.Sprintf("http listen address %q is not loopback; explicit approval is required", out.HTTP),
			}
		}
	}

	// Validate listener ports, conflicts, auth, and rotation via config.Client rules.
	dummyLink := sampleValidationLink()
	testCfg := &config.Client{
		SOCKS5:      out.SOCKS5,
		HTTP:        out.HTTP,
		SOCKS5Auth:  out.SOCKS5Auth,
		Links:       []string{dummyLink},
		Balance:     config.Balance{Mode: out.BalanceMode, Active: out.BalanceActive, Failover: out.Failover},
		BlockQUIC:   out.BlockQUIC,
		DisableUDP:  out.DisableUDP,
		IdleReapSec: out.IdleReapSec,
		IdleJunkSec: out.IdleJunkSec,
	}
	if out.Rotation != nil {
		testCfg.Rotation = *out.Rotation
	}
	if err := testCfg.ValidateWithOptions(!out.ModeDefaults.AllowEmptySOCKS5); err != nil {
		return ProfileSpec{}, nil, classifyConfigError(err, testCfg)
	}

	rawDRA := strings.TrimSpace(vpnProfileFallback(out.DefaultRouteAction))
	dra := strings.ToLower(rawDRA)
	if strings.HasPrefix(dra, "server:") {
		target := strings.TrimSpace(rawDRA[len("server:"):])
		dra = RouteActionServer
		if strings.TrimSpace(out.DefaultRouteServerID) == "" && strings.TrimSpace(out.DefaultRouteServerName) == "" {
			if _, ok := srvByID[target]; ok {
				out.DefaultRouteServerID = target
			} else {
				out.DefaultRouteServerName = target
			}
		}
	}
	switch dra {
	case "", RouteActionProxy:
		out.DefaultRouteAction = dra
		out.DefaultRouteServerID = ""
		out.DefaultRouteServerName = ""
	case RouteActionServer:
		out.DefaultRouteAction = RouteActionServer
		out.DefaultRouteServerID = strings.TrimSpace(out.DefaultRouteServerID)
		out.DefaultRouteServerName = SanitizeText(strings.TrimSpace(out.DefaultRouteServerName))
		if out.DefaultRouteServerID != "" {
			srv, ok := srvByID[out.DefaultRouteServerID]
			if !ok {
				return ProfileSpec{}, nil, &ValidationError{
					Code:    CodeInvalidConfig,
					Field:   "default_route_server_id",
					Message: fmt.Sprintf("unknown server id %q", SanitizeText(out.DefaultRouteServerID)),
				}
			}
			out.DefaultRouteServerName = srv.Name
		} else if out.DefaultRouteServerName != "" {
			var matchedSrv ServerMeta
			matched := false
			for _, candidate := range srvByID {
				if candidate.Name == out.DefaultRouteServerName {
					matchedSrv = candidate
					matched = true
					break
				}
			}
			if !matched {
				for _, candidate := range srvByID {
					if strings.EqualFold(candidate.Name, out.DefaultRouteServerName) {
						matchedSrv = candidate
						matched = true
						break
					}
				}
			}
			if !matched {
				return ProfileSpec{}, nil, &ValidationError{
					Code:    CodeInvalidConfig,
					Field:   "default_route_server_name",
					Message: fmt.Sprintf("unknown server %q", SanitizeText(out.DefaultRouteServerName)),
				}
			}
			out.DefaultRouteServerID = matchedSrv.ID
			out.DefaultRouteServerName = matchedSrv.Name
		} else {
			return ProfileSpec{}, nil, &ValidationError{
				Code:    CodeInvalidConfig,
				Field:   "default_route_action",
				Message: "default_route_action=\"server\" requires default_route_server_id or default_route_server_name",
			}
		}
		if out.DefaultRouteServerID != "" && !seenSrv[out.DefaultRouteServerID] {
			if srv, ok := srvByID[out.DefaultRouteServerID]; ok {
				seenSrv[out.DefaultRouteServerID] = true
				out.ServerIDs = append(out.ServerIDs, out.DefaultRouteServerID)
				serverNames = append(serverNames, srv.Name)
			}
		}
	default:
		return ProfileSpec{}, nil, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "default_route_action",
			Message: `default_route_action must be "", "proxy", "direct", "block", or "server"`,
		}
	}

	ruleSetByID := make(map[string]bool, len(idx.RuleSets)+8)
	for _, rs := range idx.RuleSets {
		ruleSetByID[rs.ID] = true
	}
	for _, tpl := range BuiltinRuleSetTemplates() {
		ruleSetByID[tpl.ID] = true
	}

	normSetIDs := make([]string, 0, len(out.RuleSetIDs))
	seenSet := make(map[string]bool, len(out.RuleSetIDs))
	for _, rawSetID := range out.RuleSetIDs {
		sid := strings.TrimSpace(rawSetID)
		if sid == "" || seenSet[sid] {
			continue
		}
		if !ruleSetByID[sid] {
			return ProfileSpec{}, nil, fmt.Errorf("%w: %q", ErrRuleSetNotFound, sid)
		}
		seenSet[sid] = true
		normSetIDs = append(normSetIDs, sid)
	}
	out.RuleSetIDs = normSetIDs

	if len(out.RuleSetLinks) > 0 {
		normLinks := make([]ProfileRuleSetLink, 0, len(out.RuleSetLinks))
		seenLink := make(map[string]bool, len(out.RuleSetLinks))
		for _, rawLink := range out.RuleSetLinks {
			sid := strings.TrimSpace(rawLink.RuleSetID)
			if sid == "" {
				continue
			}
			key := strings.ToLower(sid)
			if seenLink[key] {
				continue
			}
			if !ruleSetByID[sid] {
				// Case-insensitive resolution against known sets
				matched := ""
				for k := range ruleSetByID {
					if strings.EqualFold(k, sid) {
						matched = k
						break
					}
				}
				if matched == "" {
					return ProfileSpec{}, nil, fmt.Errorf("%w: %q", ErrRuleSetNotFound, sid)
				}
				sid = matched
			}
			seenLink[key] = true
			nl := ProfileRuleSetLink{
				RuleSetID:  sid,
				Enabled:    rawLink.Enabled,
				Action:     strings.ToLower(strings.TrimSpace(rawLink.Action)),
				ServerID:   strings.TrimSpace(rawLink.ServerID),
				ServerName: strings.TrimSpace(rawLink.ServerName),
			}
			if nl.Action == RouteActionServer && nl.ServerID != "" {
				if srv, ok := srvByID[nl.ServerID]; ok {
					nl.ServerName = srv.Name
				}
			}
			normLinks = append(normLinks, nl)
		}
		out.RuleSetLinks = normLinks
	}

	if len(out.RoutingLayers) > 0 {
		normLayers := make([]RoutingLayer, 0, len(out.RoutingLayers))
		seenLayer := make(map[string]bool, len(out.RoutingLayers))
		for _, rawLayer := range out.RoutingLayers {
			lid := strings.TrimSpace(rawLayer.ID)
			if lid == "" {
				lid = strings.TrimSpace(rawLayer.PresetID)
			}
			if lid == "" {
				continue
			}
			lkey := strings.ToLower(lid)
			if seenLayer[lkey] {
				continue
			}
			seenLayer[lkey] = true
			cp := rawLayer.Clone()
			cp.ID = lid
			cp.PresetID = strings.TrimSpace(cp.PresetID)
			cp.Name = SanitizeText(strings.TrimSpace(cp.Name))
			cp.CatchAllMode = cp.NormalizedCatchAllMode()
			cp.DefaultRouteAction = normalizeDefaultRouteActionStr(vpnProfileFallback(cp.DefaultRouteAction))
			cleanLayerSets := make([]string, 0, len(cp.RuleSetIDs))
			seenLS := make(map[string]bool, len(cp.RuleSetIDs))
			for _, sid := range cp.RuleSetIDs {
				sid = strings.TrimSpace(sid)
				if sid == "" || seenLS[strings.ToLower(sid)] {
					continue
				}
				seenLS[strings.ToLower(sid)] = true
				cleanLayerSets = append(cleanLayerSets, sid)
			}
			cp.RuleSetIDs = cleanLayerSets
			normLayers = append(normLayers, cp)
		}
		out.RoutingLayers = normLayers
	}
	out.CatchAllSource = strings.TrimSpace(out.CatchAllSource)

	normRules := make([]RouteRule, 0, len(out.RoutingRules))
	// Exact names win across the library. Prefer an attached server if
	// multiple subscriptions provide the same name.
	attached := config.NewServerNameIndex(serverNames)
	library := config.NewServerNameIndex(libraryNames)
	resolveName := func(name string) (ServerMeta, error) {
		i, err := attached.Lookup(name)
		if err == nil && serverNames[i] == name {
			return srvByID[dedupIDs[i]], nil
		}
		j, err := library.Lookup(name)
		if err != nil {
			return ServerMeta{}, fmt.Errorf("target %w %q", err, name)
		}
		return idx.Servers[j], nil
	}
	for i, r := range out.RoutingRules {
		nr, rerr := validateAndNormalizeRouteRule(r, srvByID, resolveName, ruleSetByID)
		if rerr != nil {
			return ProfileSpec{}, nil, &ValidationError{
				Code:    CodeInvalidConfig,
				Field:   fmt.Sprintf("routing_rules[%d]", i),
				Message: SanitizeText(rerr.Error()),
			}
		}
		if nr.Action == RouteActionServer && nr.ServerID != "" && !seenSrv[nr.ServerID] {
			if srv, ok := srvByID[nr.ServerID]; ok {
				seenSrv[nr.ServerID] = true
				out.ServerIDs = append(out.ServerIDs, nr.ServerID)
				serverNames = append(serverNames, srv.Name)
			}
		}
		normRules = append(normRules, nr)
	}
	out.RoutingRules = normRules

	appMode := out.AppSplit.NormalizedMode()
	switch appMode {
	case AppSplitDisabled, AppSplitExclude, AppSplitInclude:
	default:
		return ProfileSpec{}, nil, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "app_split.mode",
			Message: "app_split.mode must be disabled, exclude, or include",
		}
	}
	normApps := make([]string, 0, len(out.AppSplit.Apps))
	seenApp := make(map[string]bool, len(out.AppSplit.Apps))
	for _, rawApp := range out.AppSplit.Apps {
		if strings.TrimSpace(rawApp) == "" {
			continue
		}
		appID, aerr := normalizeAndValidateAppID(rawApp)
		if aerr != nil {
			return ProfileSpec{}, nil, &ValidationError{
				Code:    CodeInvalidConfig,
				Field:   "app_split.apps",
				Message: SanitizeText(aerr.Error()),
			}
		}
		if !seenApp[appID] {
			seenApp[appID] = true
			normApps = append(normApps, appID)
		}
	}
	if appMode == AppSplitDisabled && len(normApps) == 0 {
		out.AppSplit = AppSplitConfig{}
	} else {
		out.AppSplit = AppSplitConfig{Mode: appMode, Apps: normApps}
	}

	return out, serverNames, nil
}

func validateAndNormalizeRouteRule(
	r RouteRule,
	srvByID map[string]ServerMeta,
	resolveName func(string) (ServerMeta, error),
	ruleSetByID map[string]bool,
) (RouteRule, error) {
	out := r.Clone()
	out.ID = strings.TrimSpace(out.ID)
	if out.ID == "" {
		id, err := newProfileID()
		if err != nil {
			return RouteRule{}, err
		}
		out.ID = id
	}
	out.Comment = SanitizeText(strings.TrimSpace(out.Comment))

	normMT, normVal, nerr := NormalizeRouteRuleInput(out.MatchType, out.Value)
	if nerr != nil {
		return RouteRule{}, nerr
	}
	if normMT == RouteMatchRuleSet {
		if normVal == "" || !ruleSetByID[normVal] {
			return RouteRule{}, fmt.Errorf("unknown rule set %q", SanitizeText(normVal))
		}
	}
	out.MatchType = normMT
	out.Value = normVal

	act := strings.ToLower(strings.TrimSpace(out.Action))
	if strings.HasPrefix(act, "server:") {
		target := strings.TrimSpace(out.Action[len("server:"):])
		act = RouteActionServer
		if out.ServerID == "" && out.ServerName == "" {
			if _, ok := srvByID[target]; ok {
				out.ServerID = target
			} else {
				out.ServerName = target
			}
		}
	}
	switch act {
	case RouteActionDirect, RouteActionProxy, RouteActionBlock:
		out.Action = act
		out.ServerID = ""
		out.ServerName = ""
	case RouteActionServer:
		out.Action = RouteActionServer
		sid := strings.TrimSpace(out.ServerID)
		sname := SanitizeText(strings.TrimSpace(out.ServerName))
		if sid != "" {
			srv, ok := srvByID[sid]
			if !ok {
				return RouteRule{}, fmt.Errorf("target server %q not found", SanitizeText(sid))
			}
			out.ServerID = srv.ID
			out.ServerName = srv.Name
		} else if sname != "" {
			srv, err := resolveName(sname)
			if err != nil {
				return RouteRule{}, err
			}
			out.ServerID = srv.ID
			out.ServerName = srv.Name
		} else {
			return RouteRule{}, errors.New("server action requires server_id or server_name")
		}
	default:
		return RouteRule{}, fmt.Errorf("unsupported rule action %q", SanitizeText(out.Action))
	}

	return out, nil
}

func sampleValidationLink() string {
	var uid [8]byte
	var psk, sec [32]byte
	uid[0] = 1
	psk[0] = 2
	sec[0] = 3
	return (config.Link{
		Name:          "v",
		Server:        "127.0.0.1:443",
		Epoch:         "v1",
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}).String()
}

// CreateProfile validates a complete ProfileSpec draft against the shared Server
// Library and RuleSets and atomically persists the new Connection Profile.
func (s *Store) CreateProfile(spec ProfileSpec) (ProfileMeta, error) {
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

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, merr
	}

	normSpec, serverNames, err := validateAndNormalizeProfileSpec(spec, &next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, err
	}

	id, err := newProfileID()
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, err
	}

	ver := uint64(1)
	var secretRef, blobFile string
	if normSpec.SOCKS5Auth != nil {
		var wref secretBlobRef
		secretRef, blobFile, wref, err = s.writeProfileAuthBlobLocked(id, ver, normSpec.SOCKS5Auth)
		if err != nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return ProfileMeta{}, err
		}
		written = append(written, wref)
	}

	now := time.Now().UTC()
	meta := ProfileMeta{
		ID:                     id,
		Name:                   normSpec.Name,
		SubscriptionID:         normSpec.SubscriptionID,
		ServerCount:            len(normSpec.ServerIDs),
		ServerNames:            serverNames,
		ServerIDs:              normSpec.ServerIDs,
		BalanceMode:            normSpec.BalanceMode,
		BalanceActive:          normSpec.BalanceActive,
		Failover:               cloneBoolPtr(normSpec.Failover),
		SOCKS5:                 normSpec.SOCKS5,
		HTTP:                   normSpec.HTTP,
		BlockQUIC:              cloneBoolPtr(normSpec.BlockQUIC),
		DisableUDP:             normSpec.DisableUDP,
		IdleReapSec:            normSpec.IdleReapSec,
		IdleJunkSec:            normSpec.IdleJunkSec,
		Rotation:               cloneRotationPtr(normSpec.Rotation),
		ModeDefaults:           normSpec.ModeDefaults,
		DefaultRouteAction:     normSpec.DefaultRouteAction,
		DefaultRouteServerID:   normSpec.DefaultRouteServerID,
		DefaultRouteServerName: normSpec.DefaultRouteServerName,
		RoutingRules:           normSpec.RoutingRules,
		RuleSetIDs:             normSpec.RuleSetIDs,
		RuleSetLinks:           normSpec.RuleSetLinks,
		RoutingLayers:          normSpec.RoutingLayers,
		CatchAllSource:         normSpec.CatchAllSource,
		AppSplit:               normSpec.AppSplit,
		HasAuth:                normSpec.SOCKS5Auth != nil,
		SecretRef:              secretRef,
		SecretVer:              ver,
		BlobFile:               blobFile,
		CreatedAt:              now,
		UpdatedAt:              now,
	}

	next.Profiles = append(next.Profiles, meta.Clone())
	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)
	return meta.Clone(), nil
}

func mergeProfileSpecWithExisting(prev ProfileMeta, spec ProfileSpec) ProfileSpec {
	out := spec

	if spec.DetachSubscription {
		out.SubscriptionID = ""
	} else if strings.TrimSpace(spec.SubscriptionID) == "" {
		out.SubscriptionID = prev.SubscriptionID
	}

	if spec.ServerIDs == nil {
		out.ServerIDs = slices.Clone(prev.ServerIDs)
	}

	hasBalanceSection := spec.ServerIDs != nil ||
		strings.TrimSpace(spec.BalanceMode) != "" ||
		spec.Failover != nil ||
		spec.ClearFailover ||
		spec.BalanceActivePtr != nil

	if strings.TrimSpace(spec.BalanceMode) == "" {
		out.BalanceMode = prev.BalanceMode
	}
	if spec.BalanceActivePtr != nil {
		out.BalanceActive = *spec.BalanceActivePtr
	} else if !hasBalanceSection {
		out.BalanceActive = prev.BalanceActive
	}

	if spec.ClearFailover {
		out.Failover = nil
	} else if spec.Failover == nil {
		out.Failover = cloneBoolPtr(prev.Failover)
	}

	if spec.ClearSOCKS5 {
		out.SOCKS5 = ""
	} else if strings.TrimSpace(spec.SOCKS5) == "" {
		out.SOCKS5 = prev.SOCKS5
	}

	if spec.ClearHTTP {
		out.HTTP = ""
	} else if strings.TrimSpace(spec.HTTP) == "" {
		out.HTTP = prev.HTTP
	}

	if spec.ClearBlockQUIC {
		out.BlockQUIC = nil
	} else if spec.BlockQUIC == nil {
		out.BlockQUIC = cloneBoolPtr(prev.BlockQUIC)
	}

	if spec.DisableUDPPtr != nil {
		out.DisableUDP = *spec.DisableUDPPtr
	} else if !spec.DisableUDP && prev.DisableUDP {
		out.DisableUDP = true
	}

	if spec.IdleReapSecPtr != nil {
		out.IdleReapSec = *spec.IdleReapSecPtr
	} else if spec.IdleReapSec == 0 {
		out.IdleReapSec = prev.IdleReapSec
	}

	if spec.IdleJunkSecPtr != nil {
		out.IdleJunkSec = *spec.IdleJunkSecPtr
	} else if spec.IdleJunkSec == 0 {
		out.IdleJunkSec = prev.IdleJunkSec
	}

	if spec.ClearRotation {
		out.Rotation = nil
	} else if spec.Rotation == nil {
		out.Rotation = cloneRotationPtr(prev.Rotation)
	}

	if spec.ModeDefaultsPtr != nil {
		out.ModeDefaults = *spec.ModeDefaultsPtr
	} else if spec.ModeDefaults == (ModeDefaults{}) {
		out.ModeDefaults = prev.ModeDefaults
	}

	if spec.ClearDefaultRouteAction {
		out.DefaultRouteAction = ""
		out.DefaultRouteServerID = ""
		out.DefaultRouteServerName = ""
	} else if strings.TrimSpace(spec.DefaultRouteAction) == "" {
		out.DefaultRouteAction = prev.DefaultRouteAction
		if strings.TrimSpace(spec.DefaultRouteServerID) == "" && strings.TrimSpace(spec.DefaultRouteServerName) == "" {
			out.DefaultRouteServerID = prev.DefaultRouteServerID
			out.DefaultRouteServerName = prev.DefaultRouteServerName
		} else {
			out.DefaultRouteServerID = spec.DefaultRouteServerID
			out.DefaultRouteServerName = spec.DefaultRouteServerName
		}
	} else {
		out.DefaultRouteAction = spec.DefaultRouteAction
		draLow := strings.ToLower(strings.TrimSpace(spec.DefaultRouteAction))
		if draLow == RouteActionServer {
			if strings.TrimSpace(spec.DefaultRouteServerID) == "" && strings.TrimSpace(spec.DefaultRouteServerName) == "" {
				out.DefaultRouteServerID = prev.DefaultRouteServerID
				out.DefaultRouteServerName = prev.DefaultRouteServerName
			} else {
				out.DefaultRouteServerID = spec.DefaultRouteServerID
				out.DefaultRouteServerName = spec.DefaultRouteServerName
			}
		} else if strings.HasPrefix(draLow, "server:") {
			out.DefaultRouteServerID = spec.DefaultRouteServerID
			out.DefaultRouteServerName = spec.DefaultRouteServerName
		} else {
			out.DefaultRouteServerID = ""
			out.DefaultRouteServerName = ""
		}
	}

	if spec.ClearRoutingRules {
		out.RoutingRules = []RouteRule{}
	} else if spec.RoutingRules == nil {
		out.RoutingRules = slices.Clone(prev.RoutingRules)
	} else {
		out.RoutingRules = slices.Clone(spec.RoutingRules)
	}

	if spec.ClearRuleSetIDs {
		out.RuleSetIDs = []string{}
	} else if spec.RuleSetIDs == nil {
		out.RuleSetIDs = slices.Clone(prev.RuleSetIDs)
	} else {
		out.RuleSetIDs = slices.Clone(spec.RuleSetIDs)
	}

	if spec.ClearRuleSetLinks {
		out.RuleSetLinks = []ProfileRuleSetLink{}
	} else if spec.RuleSetLinks == nil {
		out.RuleSetLinks = cloneProfileRuleSetLinks(prev.RuleSetLinks)
	} else {
		out.RuleSetLinks = cloneProfileRuleSetLinks(spec.RuleSetLinks)
	}

	if spec.ClearRoutingLayers {
		out.RoutingLayers = []RoutingLayer{}
	} else if spec.RoutingLayers == nil {
		out.RoutingLayers = cloneRoutingLayers(prev.RoutingLayers)
	} else {
		out.RoutingLayers = cloneRoutingLayers(spec.RoutingLayers)
	}

	if spec.ClearCatchAllSource {
		out.CatchAllSource = ""
	} else if strings.TrimSpace(spec.CatchAllSource) == "" {
		out.CatchAllSource = prev.CatchAllSource
	} else {
		out.CatchAllSource = strings.TrimSpace(spec.CatchAllSource)
	}

	if spec.AppSplitPtr != nil {
		out.AppSplit = spec.AppSplitPtr.Clone()
	} else if spec.AppSplit.Mode == "" && len(spec.AppSplit.Apps) == 0 {
		out.AppSplit = prev.AppSplit.Clone()
	}

	return out
}

func patchToProfileSpec(prev ProfileMeta, patch ProfilePatch) ProfileSpec {
	spec := ProfileSpec{
		ExpectedRevision: patch.ExpectedRevision,
		Name:             prev.Name,
	}
	if patch.Name != nil {
		spec.Name = *patch.Name
	}
	if patch.SubscriptionID != nil {
		sub := strings.TrimSpace(*patch.SubscriptionID)
		if sub == "" {
			spec.DetachSubscription = true
		} else {
			spec.SubscriptionID = sub
		}
	}
	if patch.ServerIDs != nil {
		if len(*patch.ServerIDs) == 0 {
			spec.ServerIDs = []string{}
		} else {
			spec.ServerIDs = slices.Clone(*patch.ServerIDs)
		}
	}
	if patch.BalanceMode != nil {
		spec.BalanceMode = *patch.BalanceMode
	}
	if patch.BalanceActive != nil {
		v := *patch.BalanceActive
		spec.BalanceActive = v
		spec.BalanceActivePtr = &v
	}
	if patch.ClearFailover {
		spec.ClearFailover = true
	} else if patch.Failover != nil {
		spec.Failover = cloneBoolPtr(patch.Failover)
	}
	if patch.SOCKS5 != nil {
		if strings.TrimSpace(*patch.SOCKS5) == "" {
			spec.ClearSOCKS5 = true
		} else {
			spec.SOCKS5 = *patch.SOCKS5
		}
	}
	if patch.HTTP != nil {
		if strings.TrimSpace(*patch.HTTP) == "" {
			spec.ClearHTTP = true
		} else {
			spec.HTTP = *patch.HTTP
		}
	}
	if patch.ClearSOCKS5Auth {
		spec.ClearSOCKS5Auth = true
	} else if patch.SOCKS5Auth != nil {
		cp := *patch.SOCKS5Auth
		spec.SOCKS5Auth = &cp
	}
	if patch.ClearBlockQUIC {
		spec.ClearBlockQUIC = true
	} else if patch.BlockQUIC != nil {
		spec.BlockQUIC = cloneBoolPtr(patch.BlockQUIC)
	}
	if patch.DisableUDP != nil {
		v := *patch.DisableUDP
		spec.DisableUDP = v
		spec.DisableUDPPtr = &v
	}
	if patch.IdleReapSec != nil {
		v := *patch.IdleReapSec
		spec.IdleReapSec = v
		spec.IdleReapSecPtr = &v
	}
	if patch.IdleJunkSec != nil {
		v := *patch.IdleJunkSec
		spec.IdleJunkSec = v
		spec.IdleJunkSecPtr = &v
	}
	if patch.ClearRotation {
		spec.ClearRotation = true
	} else if patch.Rotation != nil {
		spec.Rotation = cloneRotationPtr(patch.Rotation)
	}
	if patch.ModeDefaults != nil {
		cp := *patch.ModeDefaults
		spec.ModeDefaults = cp
		spec.ModeDefaultsPtr = &cp
	}
	if patch.DefaultRouteAction != nil {
		if strings.TrimSpace(*patch.DefaultRouteAction) == "" {
			spec.ClearDefaultRouteAction = true
		} else {
			spec.DefaultRouteAction = *patch.DefaultRouteAction
			if patch.CatchAllSource == nil {
				spec.CatchAllSource = "profile"
			}
		}
	}
	if patch.DefaultRouteServerID != nil {
		spec.DefaultRouteServerID = strings.TrimSpace(*patch.DefaultRouteServerID)
	}
	if patch.DefaultRouteServerName != nil {
		spec.DefaultRouteServerName = strings.TrimSpace(*patch.DefaultRouteServerName)
	}
	if patch.RoutingRules != nil {
		if len(*patch.RoutingRules) == 0 {
			spec.ClearRoutingRules = true
		} else {
			spec.RoutingRules = slices.Clone(*patch.RoutingRules)
		}
	}
	if patch.RuleSetIDs != nil {
		if len(*patch.RuleSetIDs) == 0 {
			spec.ClearRuleSetIDs = true
		} else {
			spec.RuleSetIDs = slices.Clone(*patch.RuleSetIDs)
		}
	}
	if patch.RuleSetLinks != nil {
		if len(*patch.RuleSetLinks) == 0 {
			spec.ClearRuleSetLinks = true
		} else {
			spec.RuleSetLinks = cloneProfileRuleSetLinks(*patch.RuleSetLinks)
		}
	}
	if patch.RoutingLayers != nil {
		if len(*patch.RoutingLayers) == 0 {
			spec.ClearRoutingLayers = true
		} else {
			spec.RoutingLayers = cloneRoutingLayers(*patch.RoutingLayers)
		}
	}
	if patch.CatchAllSource != nil {
		if strings.TrimSpace(*patch.CatchAllSource) == "" {
			spec.ClearCatchAllSource = true
		} else {
			spec.CatchAllSource = strings.TrimSpace(*patch.CatchAllSource)
		}
	}
	if patch.AppSplit != nil {
		cp := patch.AppSplit.Clone()
		spec.AppSplit = cp
		spec.AppSplitPtr = &cp
	}
	return mergeProfileSpecWithExisting(prev, spec)
}

// PatchProfile applies an atomic, revision-checked partial update to an existing
// profile without clobbering any omitted fields, flags, zero-valued settings,
// disabled routing rules, RuleSet order, or encrypted secrets (F02).
func (s *Store) PatchProfile(id string, patch ProfilePatch) (ProfileMeta, error) {
	return s.saveProfileInternal(id, patch.ExpectedRevision, func(prev ProfileMeta) ProfileSpec {
		return patchToProfileSpec(prev, patch)
	})
}

// SaveProfile validates and atomically saves an edited Connection Profile draft
// losslessly, preserving untouched fields and encrypted secrets and honoring
// spec.ExpectedRevision when > 0 to prevent concurrent stale overwrites (F02).
func (s *Store) SaveProfile(id string, spec ProfileSpec) (ProfileMeta, error) {
	return s.saveProfileInternal(id, spec.ExpectedRevision, func(prev ProfileMeta) ProfileSpec {
		return mergeProfileSpecWithExisting(prev, spec)
	})
}

func (s *Store) saveProfileInternal(id string, expectedRev uint64, buildSpec func(prev ProfileMeta) ProfileSpec) (ProfileMeta, error) {
	id = strings.TrimSpace(id)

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

	pIdx := -1
	for i, p := range s.index.Profiles {
		if p.ID == id {
			pIdx = i
			break
		}
	}
	if pIdx < 0 {
		return ProfileMeta{}, ErrProfileNotFound
	}
	actualPreRev := s.index.Profiles[pIdx].Revision()
	if expectedRev > 0 {
		if actualPreRev != expectedRev {
			return ProfileMeta{}, fmt.Errorf("%w: expected version %d, found %d", ErrProfileConflict, expectedRev, actualPreRev)
		}
	} else if hadCached && s.index.Profiles[pIdx].SecretVer != cachedPrev.SecretVer {
		return ProfileMeta{}, fmt.Errorf("%w: expected version %d, found %d", ErrProfileConflict, cachedPrev.SecretVer, s.index.Profiles[pIdx].SecretVer)
	}

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, merr
	}

	prev := next.Profiles[pIdx]
	spec := buildSpec(prev)
	if !spec.ClearSOCKS5Auth && spec.SOCKS5Auth == nil && prev.HasAuth {
		auth, aerr := s.readProfileAuthBlobLocked(prev)
		if aerr != nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return ProfileMeta{}, aerr
		}
		spec.SOCKS5Auth = auth
	}

	normSpec, serverNames, err := validateAndNormalizeProfileSpec(spec, &next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, err
	}

	nextVer := prev.SecretVer + 1
	if nextVer <= actualPreRev {
		nextVer = actualPreRev + 1
	}

	var secretRef, blobFile string
	if normSpec.SOCKS5Auth != nil {
		var wref secretBlobRef
		secretRef, blobFile, wref, err = s.writeProfileAuthBlobLocked(id, nextVer, normSpec.SOCKS5Auth)
		if err != nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return ProfileMeta{}, err
		}
		written = append(written, wref)
	}
	if prev.BlobFile != "" || prev.SecretRef != "" {
		replaced = append(replaced, secretBlobRef{secretRef: prev.SecretRef, blobFile: prev.BlobFile})
	}

	updated := ProfileMeta{
		ID:                     prev.ID,
		Name:                   normSpec.Name,
		SubscriptionID:         normSpec.SubscriptionID,
		ServerCount:            len(normSpec.ServerIDs),
		ServerNames:            serverNames,
		ServerIDs:              normSpec.ServerIDs,
		BalanceMode:            normSpec.BalanceMode,
		BalanceActive:          normSpec.BalanceActive,
		Failover:               cloneBoolPtr(normSpec.Failover),
		SOCKS5:                 normSpec.SOCKS5,
		HTTP:                   normSpec.HTTP,
		BlockQUIC:              cloneBoolPtr(normSpec.BlockQUIC),
		DisableUDP:             normSpec.DisableUDP,
		IdleReapSec:            normSpec.IdleReapSec,
		IdleJunkSec:            normSpec.IdleJunkSec,
		Rotation:               cloneRotationPtr(normSpec.Rotation),
		ModeDefaults:           normSpec.ModeDefaults,
		DefaultRouteAction:     normSpec.DefaultRouteAction,
		DefaultRouteServerID:   normSpec.DefaultRouteServerID,
		DefaultRouteServerName: normSpec.DefaultRouteServerName,
		RoutingRules:           normSpec.RoutingRules,
		RuleSetIDs:             normSpec.RuleSetIDs,
		RuleSetLinks:           normSpec.RuleSetLinks,
		RoutingLayers:          normSpec.RoutingLayers,
		CatchAllSource:         normSpec.CatchAllSource,
		AppSplit:               normSpec.AppSplit,
		HasAuth:                normSpec.SOCKS5Auth != nil,
		SecretRef:              secretRef,
		SecretVer:              nextVer,
		BlobFile:               blobFile,
		CreatedAt:              prev.CreatedAt,
		UpdatedAt:              time.Now().UTC(),
	}

	next.Profiles[pIdx] = updated.Clone()
	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)
	return updated.Clone(), nil
}

// DuplicateProfile clones an existing profile (referencing the same shared library
// servers and copying all routing rules, balance settings, and local proxy auth)
// into a new independent manual profile.
func (s *Store) DuplicateProfile(id, newName string) (ProfileMeta, error) {
	if err := s.EnsureLibrary(); err != nil {
		return ProfileMeta{}, err
	}
	meta, err := s.GetMeta(id)
	if err != nil {
		return ProfileMeta{}, err
	}
	var auth *config.SOCKS5Auth
	if meta.HasAuth {
		loaded, lerr := s.Load(id)
		if lerr != nil {
			return ProfileMeta{}, lerr
		}
		if loaded.Config != nil && loaded.Config.SOCKS5Auth != nil {
			cp := *loaded.Config.SOCKS5Auth
			auth = &cp
		}
	}
	dispName := strings.TrimSpace(newName)
	if dispName == "" {
		dispName = meta.Name + " (copy)"
	}
	rules := make([]RouteRule, len(meta.RoutingRules))
	for i, r := range meta.RoutingRules {
		rCopy := r.Clone()
		rCopy.ID, _ = newProfileID()
		rules[i] = rCopy
	}
	return s.CreateProfile(ProfileSpec{
		Name:                   dispName,
		ServerIDs:              slices.Clone(meta.ServerIDs),
		BalanceMode:            meta.BalanceMode,
		BalanceActive:          meta.BalanceActive,
		Failover:               cloneBoolPtr(meta.Failover),
		SOCKS5:                 meta.SOCKS5,
		HTTP:                   meta.HTTP,
		SOCKS5Auth:             auth,
		BlockQUIC:              cloneBoolPtr(meta.BlockQUIC),
		DisableUDP:             meta.DisableUDP,
		IdleReapSec:            meta.IdleReapSec,
		IdleJunkSec:            meta.IdleJunkSec,
		Rotation:               cloneRotationPtr(meta.Rotation),
		ModeDefaults:           meta.ModeDefaults,
		DefaultRouteAction:     meta.DefaultRouteAction,
		DefaultRouteServerID:   meta.DefaultRouteServerID,
		DefaultRouteServerName: meta.DefaultRouteServerName,
		RoutingRules:           rules,
		RuleSetIDs:             slices.Clone(meta.RuleSetIDs),
		RuleSetLinks:           cloneProfileRuleSetLinks(meta.RuleSetLinks),
		RoutingLayers:          cloneRoutingLayers(meta.RoutingLayers),
		CatchAllSource:         meta.CatchAllSource,
		AppSplit:               meta.AppSplit.Clone(),
	})
}

// Rename updates a profile's display name atomically without losing server references,
// secrets, subscription tags, or routing rules.
func (s *Store) Rename(id, newName string) (ProfileMeta, error) {
	clean := SanitizeText(strings.TrimSpace(newName))
	if clean == "" {
		return ProfileMeta{}, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "name",
			Message: "profile name cannot be empty",
		}
	}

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
	if hadCached && s.index.Profiles[idx].SecretVer != cachedPrev.SecretVer {
		return ProfileMeta{}, fmt.Errorf("%w: expected version %d, found %d", ErrProfileConflict, cachedPrev.SecretVer, s.index.Profiles[idx].SecretVer)
	}

	next := s.cloneIndexLocked()
	next.Profiles[idx].Name = clean
	next.Profiles[idx].SecretVer++
	next.Profiles[idx].UpdatedAt = time.Now().UTC()
	next.Revision++

	data, err := s.commitIndexLocked(next)
	if err != nil {
		return ProfileMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return next.Profiles[idx].Clone(), nil
}

// SyncFeedEntry is a single validated subscription item passed to SyncSubscriptionFeed.
type SyncFeedEntry struct {
	Name string
	Raw  []byte
}

// SubscriptionSyncDiff summarizes server and profile mutations from an atomic subscription sync.
type SubscriptionSyncDiff struct {
	Added        int
	Updated      int
	Changed      int
	Unchanged    int
	Removed      int
	Total        int
	ProfileIDs   []string
	ServerIDs    []string
	AddedNames   []string
	UpdatedNames []string
	RemovedNames []string
}

// SyncSubscriptionFeed atomically synchronizes all servers and profiles owned by
// subID against entries while preserving:
//   - manual servers and manual profiles (SubscriptionID == ""),
//   - servers and profiles belonging to other subscriptions,
//   - stable ServerMeta IDs and ProfileMeta IDs across IP rotations and node renames,
//   - custom user routing rules, RuleSet attachments, AppSplit, and ModeDefaults on matched profiles.
func (s *Store) SyncSubscriptionFeed(subID string, entries []SyncFeedEntry) (SubscriptionSyncDiff, error) {
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return SubscriptionSyncDiff{}, errors.New("profiles: subscription ID is required")
	}

	type parsedFeedItem struct {
		name          string
		imp           *ImportedProfile
		primaryServer string
	}
	parsedItems := make([]parsedFeedItem, 0, len(entries))
	defer func() {
		for _, pi := range parsedItems {
			if pi.imp != nil {
				clear(pi.imp.Canonical)
			}
		}
	}()

	for _, e := range entries {
		imp, err := ImportRaw(e.Raw, ImportOptions{
			Name:           e.Name,
			SubscriptionID: subID,
		})
		if err != nil {
			return SubscriptionSyncDiff{}, err
		}
		prim := ""
		if len(imp.Servers) > 0 {
			prim = imp.Servers[0].Server
		}
		parsedItems = append(parsedItems, parsedFeedItem{
			name:          imp.Name,
			imp:           imp,
			primaryServer: prim,
		})
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return SubscriptionSyncDiff{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return SubscriptionSyncDiff{}, err
	}

	next := s.cloneIndexLocked()
	var written []secretBlobRef
	var replaced []secretBlobRef

	// Snapshot existing profiles belonging ONLY to subID (do NOT touch manual profiles!).
	type ownedProfile struct {
		idx           int
		meta          ProfileMeta
		primaryServer string
		canonical     []byte
		links         []config.Link
		legacyAuth    *config.SOCKS5Auth
	}
	var owned []ownedProfile
	defer func() {
		for i := range owned {
			clear(owned[i].canonical)
		}
	}()

	srvIdxByID := make(map[string]int, len(next.Servers))
	for i, srv := range next.Servers {
		srvIdxByID[srv.ID] = i
	}

	for i, p := range next.Profiles {
		if p.SubscriptionID != subID {
			continue
		}
		op := ownedProfile{idx: i, meta: p.Clone()}
		if len(p.ServerIDs) > 0 {
			var links []config.Link
			for _, sid := range p.ServerIDs {
				if sIdx, ok := srvIdxByID[sid]; ok {
					if l, lerr := s.decryptServerEntryLocked(next.Servers[sIdx]); lerr == nil {
						links = append(links, l)
					}
				}
			}
			op.links = links
			if len(links) > 0 {
				op.primaryServer = links[0].Server
			}
			auth, _ := s.readProfileAuthBlobLocked(p)
			cfg := buildClientConfigFromMeta(p, links, auth)
			op.canonical, _ = json.Marshal(cfg)
		} else if p.BlobFile != "" {
			if ct, rerr := s.readBlobLocked(p.BlobFile); rerr == nil {
				if key, kerr := s.backend.Get(p.SecretRef); kerr == nil {
					if plain, derr := decryptProfileBlob(SchemaVersion, p.ID, p.SecretRef, key, ct); derr == nil {
						var cfg *config.Client
						if p.ModeDefaults.AllowEmptySOCKS5 {
							cfg, _ = config.ParseClientJSONWithOptions(plain, false)
						} else {
							cfg, _ = config.ParseClientJSON(plain)
						}
						if cfg != nil {
							if links, lerr := cfg.Servers(); lerr == nil {
								op.links = links
								if len(links) > 0 {
									op.primaryServer = links[0].Server
								}
							}
							if cfg.SOCKS5Auth != nil {
								cpAuth := *cfg.SOCKS5Auth
								op.legacyAuth = &cpAuth
							}
							op.canonical, _ = json.Marshal(cfg)
						}
						clear(plain)
					}
					clear(key)
				}
			}
		}
		owned = append(owned, op)
	}

	normKey := func(v string) string { return strings.ToLower(strings.TrimSpace(v)) }

	matchedOwned := make([]bool, len(owned))
	matchedFeed := make([]int, len(parsedItems))
	for i := range matchedFeed {
		matchedFeed[i] = -1
	}

	// Pass 1: exact (name + primary server).
	for fi, fp := range parsedItems {
		fn, fs := normKey(fp.name), normKey(fp.primaryServer)
		if fn == "" || fs == "" {
			continue
		}
		for oi, op := range owned {
			if !matchedOwned[oi] && normKey(op.meta.Name) == fn && normKey(op.primaryServer) == fs {
				matchedFeed[fi] = oi
				matchedOwned[oi] = true
				break
			}
		}
	}
	// Pass 2: primary server address (preserves ID across node renames).
	for fi, fp := range parsedItems {
		if matchedFeed[fi] >= 0 {
			continue
		}
		fs := normKey(fp.primaryServer)
		if fs == "" {
			continue
		}
		for oi, op := range owned {
			if !matchedOwned[oi] && normKey(op.primaryServer) == fs {
				matchedFeed[fi] = oi
				matchedOwned[oi] = true
				break
			}
		}
	}
	// Pass 3: profile name (preserves ID across IP rotations).
	for fi, fp := range parsedItems {
		if matchedFeed[fi] >= 0 {
			continue
		}
		fn := normKey(fp.name)
		if fn == "" {
			continue
		}
		for oi, op := range owned {
			if !matchedOwned[oi] && normKey(op.meta.Name) == fn {
				matchedFeed[fi] = oi
				matchedOwned[oi] = true
				break
			}
		}
	}

	// Match or allocate shared ServerMeta records for subID.
	type ownedSrv struct {
		idx  int
		meta ServerMeta
		link config.Link
		used bool
	}
	var subServers []ownedSrv
	for i, srv := range next.Servers {
		if srv.SubscriptionID != subID {
			continue
		}
		l, _ := s.decryptServerEntryLocked(srv)
		subServers = append(subServers, ownedSrv{idx: i, meta: srv, link: l})
	}

	now := time.Now().UTC()
	resolveOrWriteSubServer := func(link config.Link, preferredID, dispName string) (ServerMeta, bool, error) {
		cleanName := sanitizeServerDisplayName(dispName, link.Server)
		// Prefer existing server ID already linked to the matched profile if free.
		for si := range subServers {
			if !subServers[si].used && preferredID != "" && subServers[si].meta.ID == preferredID {
				subServers[si].used = true
				sameLink := serverIdentityKey(subServers[si].link) == serverIdentityKey(link) && subServers[si].meta.Name == cleanName
				if sameLink {
					return subServers[si].meta, false, nil
				}
				upd, wref, rref, uerr := s.writeUpdatedServerEntryLocked(subServers[si].meta, link, cleanName, subServers[si].meta.Tags, now)
				if uerr != nil {
					return ServerMeta{}, false, uerr
				}
				written = append(written, wref)
				replaced = append(replaced, rref)
				next.Servers[subServers[si].idx] = upd
				subServers[si].meta = upd
				return upd, true, nil
			}
		}
		// Match by (name + address), then address, then name among remaining subID servers.
		matchIdx := -1
		for si := range subServers {
			if !subServers[si].used && normKey(subServers[si].meta.Name) == normKey(cleanName) && normKey(subServers[si].meta.Address) == normKey(link.Server) {
				matchIdx = si
				break
			}
		}
		if matchIdx < 0 {
			for si := range subServers {
				if !subServers[si].used && normKey(subServers[si].meta.Address) == normKey(link.Server) {
					matchIdx = si
					break
				}
			}
		}
		if matchIdx < 0 {
			for si := range subServers {
				if !subServers[si].used && normKey(subServers[si].meta.Name) == normKey(cleanName) {
					matchIdx = si
					break
				}
			}
		}
		if matchIdx >= 0 {
			subServers[matchIdx].used = true
			sameLink := serverIdentityKey(subServers[matchIdx].link) == serverIdentityKey(link) && subServers[matchIdx].meta.Name == cleanName
			if sameLink {
				return subServers[matchIdx].meta, false, nil
			}
			upd, wref, rref, uerr := s.writeUpdatedServerEntryLocked(subServers[matchIdx].meta, link, cleanName, subServers[matchIdx].meta.Tags, now)
			if uerr != nil {
				return ServerMeta{}, false, uerr
			}
			written = append(written, wref)
			replaced = append(replaced, rref)
			next.Servers[subServers[matchIdx].idx] = upd
			subServers[matchIdx].meta = upd
			return upd, true, nil
		}

		created, wref, cerr := s.writeNewServerEntryLocked(link, cleanName, subID, nil, now)
		if cerr != nil {
			return ServerMeta{}, false, cerr
		}
		written = append(written, wref)
		next.Servers = append(next.Servers, created)
		return created, true, nil
	}

	var diff SubscriptionSyncDiff
	diff.ProfileIDs = make([]string, 0, len(parsedItems))
	seenServerIDs := make(map[string]bool)

	for fi, fp := range parsedItems {
		imp := fp.imp
		cfg := imp.Config

		if oi := matchedFeed[fi]; oi >= 0 {
			prev := owned[oi].meta
			serverIDs := make([]string, 0, len(imp.Servers))
			serverNames := make([]string, 0, len(imp.Servers))
			anyServerChanged := false

			for li, link := range imp.Servers {
				prefID := ""
				if li < len(prev.ServerIDs) {
					prefID = prev.ServerIDs[li]
				}
				disp := link.Name
				if len(imp.Servers) == 1 && disp == "" {
					disp = fp.name
				}
				srvMeta, srvChanged, serr := resolveOrWriteSubServer(link, prefID, disp)
				if serr != nil {
					s.rollbackSecretsAndBlobsLocked(written)
					return SubscriptionSyncDiff{}, serr
				}
				if srvChanged {
					anyServerChanged = true
				}
				serverIDs = append(serverIDs, srvMeta.ID)
				serverNames = append(serverNames, srvMeta.Name)
				if !seenServerIDs[srvMeta.ID] {
					seenServerIDs[srvMeta.ID] = true
					diff.ServerIDs = append(diff.ServerIDs, srvMeta.ID)
				}
			}

			actuallyChanged := anyServerChanged ||
				prev.Name != fp.name ||
				len(prev.ServerIDs) != len(serverIDs) ||
				(imp.Format == "json" && !bytes.Equal(owned[oi].canonical, imp.Canonical))

			nextVer := prev.SecretVer
			if actuallyChanged || len(prev.ServerIDs) == 0 {
				nextVer = prev.SecretVer + 1
				if nextVer == 0 {
					nextVer = 1
				}
			}

			// Preserve user-configured local proxy auth across link-based subscription refreshes!
			effectiveAuth := cfg.SOCKS5Auth
			keepExistingLibraryAuthBlob := false
			if imp.Format != "json" && effectiveAuth == nil {
				if len(prev.ServerIDs) > 0 && prev.HasAuth && prev.BlobFile != "" && prev.SecretRef != "" {
					keepExistingLibraryAuthBlob = true
				} else if owned[oi].legacyAuth != nil {
					effectiveAuth = owned[oi].legacyAuth
				}
			}

			var secretRef, blobFile string
			hasAuth := false
			if keepExistingLibraryAuthBlob {
				hasAuth = true
				secretRef = prev.SecretRef
				blobFile = prev.BlobFile
			} else {
				if effectiveAuth != nil {
					if nextVer == prev.SecretVer {
						nextVer = prev.SecretVer + 1
						if nextVer == 0 {
							nextVer = 1
						}
					}
					var wref secretBlobRef
					secretRef, blobFile, wref, err = s.writeProfileAuthBlobLocked(prev.ID, nextVer, effectiveAuth)
					if err != nil {
						s.rollbackSecretsAndBlobsLocked(written)
						return SubscriptionSyncDiff{}, err
					}
					written = append(written, wref)
					hasAuth = true
				}
				if prev.BlobFile != "" || prev.SecretRef != "" {
					replaced = append(replaced, secretBlobRef{secretRef: prev.SecretRef, blobFile: prev.BlobFile})
				}
			}

			// Preserve user-customized balance/rules/appSplit on single-link refreshes!
			balMode := prev.BalanceMode
			balActive := prev.BalanceActive
			failover := cloneBoolPtr(prev.Failover)
			if imp.Format == "json" || (balMode == "" && len(serverIDs) == 1) {
				if cfg.Balance.Mode != "" {
					balMode = cfg.Balance.Mode
				} else if balMode == "" && len(serverIDs) == 1 {
					balMode = "single"
				}
				if imp.Format == "json" {
					balActive = cfg.Balance.Active
					failover = cloneBoolPtr(cfg.Balance.Failover)
				}
			}

			socks5Addr := prev.SOCKS5
			if socks5Addr == "" {
				socks5Addr = cfg.SOCKS5
			}
			httpAddr := prev.HTTP
			if imp.Format == "json" {
				if cfg.SOCKS5 != "" {
					socks5Addr = cfg.SOCKS5
				}
				httpAddr = cfg.HTTP
			}

			updated := prev.Clone()
			updated.Name = fp.name
			updated.SubscriptionID = subID
			updated.ServerIDs = serverIDs
			updated.ServerCount = len(serverIDs)
			updated.ServerNames = serverNames
			updated.BalanceMode = balMode
			updated.BalanceActive = balActive
			updated.Failover = failover
			updated.SOCKS5 = socks5Addr
			updated.HTTP = httpAddr
			if imp.Format == "json" {
				updated.BlockQUIC = cloneBoolPtr(cfg.BlockQUIC)
				updated.DisableUDP = cfg.DisableUDP
				updated.IdleReapSec = cfg.IdleReapSec
				updated.IdleJunkSec = cfg.IdleJunkSec
				if cfg.Rotation != (config.Rotation{}) {
					r := cfg.Rotation
					updated.Rotation = &r
				} else {
					updated.Rotation = nil
				}
			}
			updated.HasAuth = hasAuth
			updated.SecretRef = secretRef
			updated.SecretVer = nextVer
			updated.BlobFile = blobFile
			if actuallyChanged || len(prev.ServerIDs) == 0 {
				updated.UpdatedAt = now
			}

			next.Profiles[owned[oi].idx] = updated
			diff.Updated++
			if actuallyChanged {
				diff.Changed++
				diff.UpdatedNames = append(diff.UpdatedNames, SanitizeText(fp.name))
			} else {
				diff.Unchanged++
			}
			diff.ProfileIDs = append(diff.ProfileIDs, updated.ID)
		} else {
			serverIDs := make([]string, 0, len(imp.Servers))
			serverNames := make([]string, 0, len(imp.Servers))
			for _, link := range imp.Servers {
				disp := link.Name
				if len(imp.Servers) == 1 && disp == "" {
					disp = fp.name
				}
				srvMeta, _, serr := resolveOrWriteSubServer(link, "", disp)
				if serr != nil {
					s.rollbackSecretsAndBlobsLocked(written)
					return SubscriptionSyncDiff{}, serr
				}
				serverIDs = append(serverIDs, srvMeta.ID)
				serverNames = append(serverNames, srvMeta.Name)
				if !seenServerIDs[srvMeta.ID] {
					seenServerIDs[srvMeta.ID] = true
					diff.ServerIDs = append(diff.ServerIDs, srvMeta.ID)
				}
			}

			profID, gerr := newProfileID()
			if gerr != nil {
				s.rollbackSecretsAndBlobsLocked(written)
				return SubscriptionSyncDiff{}, gerr
			}
			ver := uint64(1)
			var secretRef, blobFile string
			if cfg.SOCKS5Auth != nil {
				var wref secretBlobRef
				secretRef, blobFile, wref, err = s.writeProfileAuthBlobLocked(profID, ver, cfg.SOCKS5Auth)
				if err != nil {
					s.rollbackSecretsAndBlobsLocked(written)
					return SubscriptionSyncDiff{}, err
				}
				written = append(written, wref)
			}

			balMode := cfg.Balance.Mode
			if balMode == "" && len(serverIDs) == 1 {
				balMode = "single"
			}
			var rotPtr *config.Rotation
			if cfg.Rotation != (config.Rotation{}) {
				r := cfg.Rotation
				rotPtr = &r
			}

			created := ProfileMeta{
				ID:             profID,
				Name:           fp.name,
				SubscriptionID: subID,
				ServerCount:    len(serverIDs),
				ServerNames:    serverNames,
				ServerIDs:      serverIDs,
				BalanceMode:    balMode,
				BalanceActive:  cfg.Balance.Active,
				Failover:       cloneBoolPtr(cfg.Balance.Failover),
				SOCKS5:         cfg.SOCKS5,
				HTTP:           cfg.HTTP,
				BlockQUIC:      cloneBoolPtr(cfg.BlockQUIC),
				DisableUDP:     cfg.DisableUDP,
				IdleReapSec:    cfg.IdleReapSec,
				IdleJunkSec:    cfg.IdleJunkSec,
				Rotation:       rotPtr,
				HasAuth:        cfg.SOCKS5Auth != nil,
				SecretRef:      secretRef,
				SecretVer:      ver,
				BlobFile:       blobFile,
				CreatedAt:      now,
				UpdatedAt:      now,
			}
			next.Profiles = append(next.Profiles, created)
			diff.Added++
			diff.AddedNames = append(diff.AddedNames, SanitizeText(fp.name))
			diff.ProfileIDs = append(diff.ProfileIDs, created.ID)
		}
	}

	// Remove stale profiles owned by subID.
	removeProfileIDs := make(map[string]bool)
	for oi, op := range owned {
		if matchedOwned[oi] {
			continue
		}
		removeProfileIDs[op.meta.ID] = true
		if op.meta.BlobFile != "" || op.meta.SecretRef != "" {
			replaced = append(replaced, secretBlobRef{secretRef: op.meta.SecretRef, blobFile: op.meta.BlobFile})
		}
		diff.Removed++
		diff.RemovedNames = append(diff.RemovedNames, SanitizeText(op.meta.Name))
	}
	if len(removeProfileIDs) > 0 {
		kept := make([]ProfileMeta, 0, len(next.Profiles))
		for _, p := range next.Profiles {
			if !removeProfileIDs[p.ID] {
				kept = append(kept, p)
			}
		}
		next.Profiles = kept
	}

	// Remove stale servers owned by subID that are NOT referenced by any surviving profile
	// (e.g., if a manual profile explicitly references a subscription server, detach that
	// server to manual or keep it alive so the user's manual profile never breaks!).
	referencedServers := make(map[string]bool)
	for _, p := range next.Profiles {
		for _, sid := range p.ServerIDs {
			referencedServers[sid] = true
		}
		for _, r := range p.RoutingRules {
			if r.ServerID != "" {
				referencedServers[r.ServerID] = true
			}
		}
	}

	keptServers := make([]ServerMeta, 0, len(next.Servers))
	for _, srv := range next.Servers {
		if srv.SubscriptionID == subID && !seenServerIDs[srv.ID] {
			if referencedServers[srv.ID] {
				// Referenced by a manual/other profile: keep it intact!
				keptServers = append(keptServers, srv)
				continue
			}
			replaced = append(replaced, secretBlobRef{secretRef: srv.SecretRef, blobFile: srv.BlobFile})
			continue
		}
		keptServers = append(keptServers, srv)
	}
	next.Servers = keptServers

	// Refresh ServerNames on any manual profiles referencing updated subID servers.
	for sid := range seenServerIDs {
		refreshReferencingProfilesServerMeta(&next, sid, now)
	}

	diff.Total = diff.Added + diff.Updated

	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return SubscriptionSyncDiff{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)
	return diff, nil
}
