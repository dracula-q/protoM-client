package profiles

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	config "github.com/dracula-q/protoM/apis/profile"
)

// fakePersistentBackend is an in-memory SecretBackend that reports Persistent() == true
// so we can test on-disk profiles.json + encrypted blobs without requiring a host keyring.
type fakePersistentBackend struct {
	mu   sync.Mutex
	keys map[string][]byte
}

func newFakePersistentBackend() *fakePersistentBackend {
	return &fakePersistentBackend{keys: make(map[string][]byte)}
}

func (f *fakePersistentBackend) Name() string     { return "fake-persistent" }
func (f *fakePersistentBackend) Persistent() bool { return true }

func (f *fakePersistentBackend) Get(ref string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.keys[ref]
	if !ok {
		return nil, ErrSecretNotFound
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func (f *fakePersistentBackend) Set(ref string, secret []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]byte, len(secret))
	copy(cp, secret)
	f.keys[ref] = cp
	return nil
}

func (f *fakePersistentBackend) Delete(ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.keys, ref)
	return nil
}

func (f *fakePersistentBackend) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.keys)
}

func (f *fakePersistentBackend) has(ref string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.keys[ref]
	return ok
}

func sampleLink(name, server string, seed byte) config.Link {
	var uid [8]byte
	var psk, sec [32]byte
	for i := range uid {
		uid[i] = seed + byte(i)
	}
	for i := range psk {
		psk[i] = seed + 0x20 + byte(i)
	}
	for i := range sec {
		sec[i] = seed + 0x60 + byte(i)
	}
	return config.Link{
		Name:          name,
		Server:        server,
		PortLow:       20000,
		PortHigh:      20050,
		Epoch:         "2026-12",
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
		Via:           []string{"10.0.0.1:443", "10.0.0.2:8443"},
		EpochDays:     30,
		NoShield:      true,
	}
}

func TestImportSingleAndMultiLink(t *testing.T) {
	l1 := sampleLink("eu-west", "198.51.100.10:443", 0x11)
	l2 := sampleLink("us-east", "203.0.113.20:8443", 0x22)

	// Single link defaults socks5 to 127.0.0.1:1080 and preserves all fields.
	imp, err := ImportRaw([]byte("  "+l1.String()+"\n"), ImportOptions{})
	if err != nil {
		t.Fatalf("ImportRaw single link failed: %v", err)
	}
	if imp.Format != "link" {
		t.Fatalf("format = %q, want link", imp.Format)
	}
	if imp.Config.SOCKS5 != DefaultSOCKS5Listen {
		t.Fatalf("socks5 = %q, want %q", imp.Config.SOCKS5, DefaultSOCKS5Listen)
	}
	if len(imp.Servers) != 1 || imp.Servers[0].Name != "eu-west" || !imp.Servers[0].NoShield || imp.Servers[0].EpochDays != 30 || len(imp.Servers[0].Via) != 2 {
		t.Fatalf("server fields not preserved: %+v", imp.Servers)
	}
	if !imp.Config.QUICBlocked() {
		t.Fatalf("expected block_quic default true")
	}

	// Single link for TUN-only allows omitting socks5.
	tunImp, err := ImportRaw([]byte(l1.String()), ImportOptions{AllowEmptySOCKS5: true})
	if err != nil {
		t.Fatalf("ImportRaw TUN-only failed: %v", err)
	}
	if tunImp.Config.SOCKS5 != "" {
		t.Fatalf("expected empty socks5 for TUN-only link import, got %q", tunImp.Config.SOCKS5)
	}

	// Multi-line links ignoring blank lines and CRLF.
	multi := "\r\n  \n" + l1.String() + "\r\n\n  " + l2.String() + "  \n\n"
	mImp, err := ImportRaw([]byte(multi), ImportOptions{DefaultSOCKS5: "127.0.0.1:1089"})
	if err != nil {
		t.Fatalf("ImportRaw multi-line failed: %v", err)
	}
	if mImp.Format != "links" {
		t.Fatalf("format = %q, want links", mImp.Format)
	}
	if mImp.Config.SOCKS5 != "127.0.0.1:1089" {
		t.Fatalf("socks5 = %q, want 127.0.0.1:1089", mImp.Config.SOCKS5)
	}
	if len(mImp.Servers) != 2 || mImp.Servers[0].Name != "eu-west" || mImp.Servers[1].Name != "us-east" {
		t.Fatalf("server order not preserved: %+v", mImp.Servers)
	}
}

func TestImportJSONValidationAndGuards(t *testing.T) {
	l1 := sampleLink("primary", "198.51.100.10:443", 0x33)
	l2 := sampleLink("backup", "203.0.113.20:443", 0x44)

	validJSON := `{
		"socks5": "127.0.0.1:1080",
		"http": "127.0.0.1:8080",
		"socks5_auth": {"username": "alice", "password": "top-secret-password"},
		"links": ["` + l1.String() + `", "` + l2.String() + `"],
		"balance": {"mode": "site", "active": 2, "failover": false, "pin": {"example.com": "primary"}},
		"block_quic": false,
		"disable_udp": true,
		"idle_reap_sec": 90,
		"idle_junk_sec": 30,
		"rotation": {"bytes": 1048576, "sec": 600, "streams": 32, "hold_ms": 20, "grace_sec": 15}
	}`
	imp, err := ImportRaw([]byte(validJSON), ImportOptions{Name: "Work"})
	if err != nil {
		t.Fatalf("valid JSON import failed: %v", err)
	}
	if imp.Format != "json" || imp.Name != "Work" || !imp.HasAuth {
		t.Fatalf("unexpected metadata: format=%q name=%q hasAuth=%v", imp.Format, imp.Name, imp.HasAuth)
	}
	if imp.Config.QUICBlocked() {
		t.Fatalf("expected block_quic=false preserved")
	}
	if !imp.Config.DisableUDP {
		t.Fatalf("expected disable_udp=true preserved")
	}
	if imp.Config.Balance.FailoverOn() {
		t.Fatalf("expected failover=false preserved")
	}

	// Duplicate JSON key rejected identically to CLI.
	dupJSON := `{"socks5":"127.0.0.1:1080","SOCKS5":"127.0.0.1:1081","links":["` + l1.String() + `"]}`
	_, err = ImportRaw([]byte(dupJSON), ImportOptions{})
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Code != CodeDuplicateKey {
		t.Fatalf("duplicate key error = %v, want ValidationError(CodeDuplicateKey)", err)
	}

	// Unknown JSON field rejected.
	unkJSON := `{"socks5":"127.0.0.1:1080","unknown_opt":1,"links":["` + l1.String() + `"]}`
	_, err = ImportRaw([]byte(unkJSON), ImportOptions{})
	if !errors.As(err, &ve) || ve.Code != CodeUnknownField {
		t.Fatalf("unknown field error = %v, want ValidationError(CodeUnknownField)", err)
	}

	// Bad PSK / link rejected.
	badLink := "protom://0102030405060708:not-a-valid-psk@198.51.100.10:443?secret=" + strings.Repeat("aa", 32) + "&epoch=2026-12"
	_, err = ImportRaw([]byte(badLink), ImportOptions{})
	if !errors.As(err, &ve) || ve.Code != CodeInvalidLink {
		t.Fatalf("bad link error = %v, want ValidationError(CodeInvalidLink)", err)
	}

	// External listen guard (SOCKS5 and HTTP).
	extSOCKS := `{"socks5":"0.0.0.0:1080","links":["` + l1.String() + `"]}`
	_, err = ImportRaw([]byte(extSOCKS), ImportOptions{})
	if !errors.As(err, &ve) || ve.Code != CodeExternalListen || ve.Field != "socks5" {
		t.Fatalf("external socks5 error = %v, want CodeExternalListen on socks5", err)
	}
	if _, err := ImportRaw([]byte(extSOCKS), ImportOptions{AllowExternalListen: true}); err != nil {
		t.Fatalf("external socks5 with explicit allow failed: %v", err)
	}

	extHTTP := `{"socks5":"127.0.0.1:1080","http":"192.168.1.50:8080","links":["` + l1.String() + `"]}`
	_, err = ImportRaw([]byte(extHTTP), ImportOptions{})
	if !errors.As(err, &ve) || ve.Code != CodeExternalListen || ve.Field != "http" {
		t.Fatalf("external http error = %v, want CodeExternalListen on http", err)
	}
}

func TestSecretStoreUnavailableRefusalVsOptInMemory(t *testing.T) {
	// Force secret-tool discovery to fail via empty PATH so Linux tests are deterministic
	// even if the developer machine has secret-tool installed.
	t.Setenv("PATH", "")

	dir := t.TempDir()
	_, err := OpenStore(StoreOptions{Dir: dir})
	if !errors.Is(err, ErrSecretStoreUnavailable) {
		t.Fatalf("OpenStore without opt-in = %v, want ErrSecretStoreUnavailable", err)
	}
	// Ensure no plaintext files were created on disk.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty dir when secret store unavailable, got %d entries", len(entries))
	}

	// Explicit opt-in memory-only mode succeeds and warns via InMemoryOnly().
	store, err := OpenStore(StoreOptions{Dir: dir, AllowInMemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore with AllowInMemoryOnly failed: %v", err)
	}
	if !store.InMemoryOnly() {
		t.Fatalf("expected InMemoryOnly() == true")
	}
	l1 := sampleLink("mem-srv", "198.51.100.10:443", 0x55)
	meta, err := store.ImportAndSave([]byte(l1.String()), ImportOptions{}, ModeDefaults{DefaultMode: "local"})
	if err != nil {
		t.Fatalf("ImportAndSave in memory-only mode failed: %v", err)
	}
	loaded, err := store.Load(meta.ID)
	if err != nil {
		t.Fatalf("Load in memory-only mode failed: %v", err)
	}
	if len(loaded.Servers) != 1 || loaded.Servers[0].Name != "mem-srv" {
		t.Fatalf("loaded server mismatch: %+v", loaded.Servers)
	}
	// Still nothing written to disk in memory-only mode.
	entries, _ = os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("expected zero files on disk in memory-only mode, got %d", len(entries))
	}
}

func TestStoreAtomicUpdateRollbackAndDelete(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()

	failNextWrite := false
	store, err := OpenStore(StoreOptions{
		Dir:     dir,
		Backend: backend,
		beforeIndexWrite: func(string, []byte) error {
			if failNextWrite {
				return errors.New("simulated disk full during atomic rename")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	if store.InMemoryOnly() {
		t.Fatalf("expected persistent store")
	}

	l1 := sampleLink("v1-node", "198.51.100.10:443", 0x10)
	meta1, err := store.ImportAndSave([]byte(l1.String()), ImportOptions{Name: "Main"}, ModeDefaults{DefaultMode: "local"})
	if err != nil {
		t.Fatalf("ImportAndSave: %v", err)
	}
	if meta1.SecretVer != 1 || backend.count() != 1 {
		t.Fatalf("unexpected v1 state: ver=%d backendCount=%d", meta1.SecretVer, backend.count())
	}

	// Simulate an interrupted write during Update: previous profile must remain intact and openable!
	l2 := sampleLink("v2-node", "203.0.113.20:443", 0x20)
	failNextWrite = true
	if _, err := store.Update(meta1.ID, []byte(l2.String()), ImportOptions{}, nil); err == nil {
		t.Fatalf("expected Update to fail on simulated write error")
	}
	failNextWrite = false

	// Only v1 secret should remain (v2 rolled back cleanly).
	if backend.count() != 1 || !backend.has(meta1.SecretRef) {
		t.Fatalf("rollback leaked secret: count=%d hasV1=%v", backend.count(), backend.has(meta1.SecretRef))
	}
	loaded1, err := store.Load(meta1.ID)
	if err != nil {
		t.Fatalf("Load after failed update failed: %v", err)
	}
	if loaded1.Servers[0].Name != "v1-node" {
		t.Fatalf("expected v1-node after rollback, got %q", loaded1.Servers[0].Name)
	}

	// Now perform a real Update: v2 commits, v1 secret & blob are removed.
	meta2, err := store.Update(meta1.ID, []byte(l2.String()), ImportOptions{}, nil)
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if meta2.SecretVer != 2 || meta2.SecretRef == meta1.SecretRef {
		t.Fatalf("expected SecretVer=2 and new SecretRef, got %+v", meta2)
	}
	if backend.count() != 1 || backend.has(meta1.SecretRef) || !backend.has(meta2.SecretRef) {
		t.Fatalf("expected old secret deleted and new secret present: count=%d", backend.count())
	}
	if _, err := os.Stat(filepath.Join(dir, "blobs", meta1.BlobFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected old blob %s removed, stat err=%v", meta1.BlobFile, err)
	}

	// Reopen store from disk and verify persistence + schema version.
	reopened, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	loaded2, err := reopened.Load(meta1.ID)
	if err != nil {
		t.Fatalf("Load from reopened store: %v", err)
	}
	if loaded2.Servers[0].Name != "v2-node" {
		t.Fatalf("reopened server = %q, want v2-node", loaded2.Servers[0].Name)
	}

	// Verify blob tampering fails AEAD authentication.
	blobPath := filepath.Join(dir, "blobs", meta2.BlobFile)
	blobRaw, err := os.ReadFile(blobPath)
	if err != nil {
		t.Fatalf("read blob: %v", err)
	}
	tampered := append([]byte(nil), blobRaw...)
	tampered[len(tampered)-1] ^= 0xff
	if err := os.WriteFile(blobPath, tampered, 0o600); err != nil {
		t.Fatalf("write tampered blob: %v", err)
	}
	if _, err := reopened.Load(meta1.ID); err == nil {
		t.Fatalf("expected tampered blob to fail AEAD decryption")
	}
	// Restore valid blob and test Delete cleanup.
	if err := os.WriteFile(blobPath, blobRaw, 0o600); err != nil {
		t.Fatalf("restore blob: %v", err)
	}
	if err := reopened.Delete(meta1.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if backend.count() != 0 {
		t.Fatalf("expected secret deleted, backend count=%d", backend.count())
	}
	if _, err := os.Stat(blobPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected blob removed on Delete, stat err=%v", err)
	}
	if _, err := reopened.Load(meta1.ID); !errors.Is(err, ErrProfileNotFound) {
		t.Fatalf("expected ErrProfileNotFound after Delete, got %v", err)
	}
}

func TestCanarySecretRedaction(t *testing.T) {
	// Distinct, unique hex canaries for ID (16-hex), PSK (64-hex), dialect secret (64-hex),
	// and a unique auth password canary.
	canaryID := "deadbeefcafebabe"
	canaryPSK := "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90"
	canaryDialect := "102030405060708090a0b0c0d0e0f00112233445566778899aabbccddeeff001"
	canaryPass := "CANARY_AUTH_PASS_9f8e7d6c_UNIQUE"

	uid, _ := hex.DecodeString(canaryID)
	psk, _ := hex.DecodeString(canaryPSK)
	sec, _ := hex.DecodeString(canaryDialect)
	link := config.Link{
		Name:          "canary-node",
		Server:        "198.51.100.42:443",
		Epoch:         "2026-12",
		UserID:        [8]byte(uid),
		PSK:           [32]byte(psk),
		DialectSecret: [32]byte(sec),
	}
	linkStr := link.String()
	canaries := []string{canaryID, canaryPSK, canaryDialect, canaryPass, linkStr}

	assertNoCanary := func(where, text string) {
		t.Helper()
		for _, c := range canaries {
			if strings.Contains(text, c) {
				t.Fatalf("SECRET LEAK in %s: canary %q found in %q", where, c, text)
			}
		}
	}

	// 1. Direct SanitizeText / RedactError checks.
	rawErr := errors.New("failed parsing " + linkStr + " password=" + canaryPass + " psk=" + canaryPSK + " secret=" + canaryDialect + " user=" + canaryID + " Authorization: Basic dXNlcjpwYXNz")
	sanitized := RedactError(rawErr)
	assertNoCanary("RedactError", sanitized)
	if strings.Contains(sanitized, "dXNlcjpwYXNz") {
		t.Fatalf("Basic auth token leaked: %q", sanitized)
	}

	// 2. ImportRaw error paths with embedded canaries.
	badInputs := []string{
		strings.Replace(linkStr, "epoch=2026-12", "epoch=", 1),
		`{"socks5":"0.0.0.0:1080","socks5_auth":{"username":"u","password":"` + canaryPass + `"},"links":["` + linkStr + `"]}`,
		`{"socks5":"127.0.0.1:1080","socks5":"127.0.0.1:1081","socks5_auth":{"username":"u","password":"` + canaryPass + `"},"links":["` + linkStr + `"]}`,
		`{"socks5":"127.0.0.1:1080","socks5_auth":{"username":"bad:user","password":"` + canaryPass + `"},"links":["` + linkStr + `"]}`,
	}
	for i, in := range badInputs {
		_, err := ImportRaw([]byte(in), ImportOptions{})
		if err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
		assertNoCanary("ImportRaw error", err.Error())
	}

	// 3. Persistent storage: neither profiles.json nor encrypted blob may contain any canary in plaintext!
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	goodJSON := `{"socks5":"127.0.0.1:1080","socks5_auth":{"username":"alice","password":"` + canaryPass + `"},"links":["` + linkStr + `"]}`
	meta, err := store.ImportAndSave([]byte(goodJSON), ImportOptions{Name: "CanaryProfile"}, ModeDefaults{})
	if err != nil {
		t.Fatalf("ImportAndSave: %v", err)
	}

	metaJSON, _ := json.Marshal(meta)
	assertNoCanary("ProfileMeta JSON", string(metaJSON))

	indexBytes, err := os.ReadFile(store.IndexPath())
	if err != nil {
		t.Fatalf("read profiles.json: %v", err)
	}
	assertNoCanary("profiles.json", string(indexBytes))

	blobBytes, err := os.ReadFile(filepath.Join(dir, "blobs", meta.BlobFile))
	if err != nil {
		t.Fatalf("read encrypted blob: %v", err)
	}
	for _, c := range canaries {
		if bytes.Contains(blobBytes, []byte(c)) {
			t.Fatalf("SECRET LEAK in encrypted blob: canary %q appeared in plaintext", c)
		}
	}
}

func TestSubscriptionIDPreservedAcrossLifecycle(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	l1 := sampleLink("sub-node-1", "198.51.100.11:443", 0x31)
	l2 := sampleLink("sub-node-2", "198.51.100.12:443", 0x32)
	manualLink := sampleLink("manual-node", "203.0.113.55:443", 0x33)

	subMeta, err := store.ImportAndSave([]byte(l1.String()), ImportOptions{
		Name:           "Sub Node",
		SubscriptionID: "sub-alpha",
	}, ModeDefaults{})
	if err != nil {
		t.Fatalf("ImportAndSave sub: %v", err)
	}
	if subMeta.SubscriptionID != "sub-alpha" {
		t.Fatalf("SubscriptionID = %q, want sub-alpha", subMeta.SubscriptionID)
	}

	manualMeta, err := store.ImportAndSave([]byte(manualLink.String()), ImportOptions{
		Name: "Manual Node",
	}, ModeDefaults{})
	if err != nil {
		t.Fatalf("ImportAndSave manual: %v", err)
	}
	if manualMeta.SubscriptionID != "" {
		t.Fatalf("manual SubscriptionID = %q, want empty", manualMeta.SubscriptionID)
	}
	manualJSON, err := json.Marshal(manualMeta)
	if err != nil {
		t.Fatalf("marshal manualMeta: %v", err)
	}
	if strings.Contains(string(manualJSON), "subscription_id") {
		t.Fatalf("expected subscription_id omitted when empty, got %s", manualJSON)
	}

	// Update without specifying SubscriptionID preserves existing SubscriptionID.
	updated, err := store.Update(subMeta.ID, []byte(l2.String()), ImportOptions{Name: "Sub Node Updated"}, nil)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.SubscriptionID != "sub-alpha" {
		t.Fatalf("after Update SubscriptionID = %q, want sub-alpha", updated.SubscriptionID)
	}

	// Reload from disk preserves SubscriptionID.
	reopened, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	gotMeta, err := reopened.GetMeta(subMeta.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if gotMeta.SubscriptionID != "sub-alpha" {
		t.Fatalf("reopened SubscriptionID = %q, want sub-alpha", gotMeta.SubscriptionID)
	}

	// MigrateFrom preserves SubscriptionID.
	dstDir := t.TempDir()
	dstStore, err := OpenStore(StoreOptions{Dir: dstDir, Backend: newFakePersistentBackend()})
	if err != nil {
		t.Fatalf("open dst store: %v", err)
	}
	if err := dstStore.MigrateFrom(reopened); err != nil {
		t.Fatalf("MigrateFrom: %v", err)
	}
	migratedSub, err := dstStore.GetMeta(subMeta.ID)
	if err != nil {
		t.Fatalf("dst GetMeta sub: %v", err)
	}
	if migratedSub.SubscriptionID != "sub-alpha" {
		t.Fatalf("migrated SubscriptionID = %q, want sub-alpha", migratedSub.SubscriptionID)
	}
	migratedManual, err := dstStore.GetMeta(manualMeta.ID)
	if err != nil {
		t.Fatalf("dst GetMeta manual: %v", err)
	}
	if migratedManual.SubscriptionID != "" {
		t.Fatalf("migrated manual SubscriptionID = %q, want empty", migratedManual.SubscriptionID)
	}
}
