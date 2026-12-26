package profiles

import (
	"os"
	"path/filepath"
	"testing"
)

type auditMemBackend struct {
	keys map[string][]byte
}

func (b *auditMemBackend) Name() string     { return "audit-mem" }
func (b *auditMemBackend) Persistent() bool { return true }
func (b *auditMemBackend) Get(ref string) ([]byte, error) {
	v, ok := b.keys[ref]
	if !ok {
		return nil, ErrSecretNotFound
	}
	return append([]byte(nil), v...), nil
}
func (b *auditMemBackend) Set(ref string, val []byte) error {
	if b.keys == nil {
		b.keys = make(map[string][]byte)
	}
	b.keys[ref] = append([]byte(nil), val...)
	return nil
}
func (b *auditMemBackend) Delete(ref string) error {
	delete(b.keys, ref)
	return nil
}

func TestValidateBlobFileRejectsTraversal(t *testing.T) {
	bad := []string{
		"",
		".",
		"..",
		"../secret.bin",
		"sub/file.bin",
		`sub\file.bin`,
		"/etc/passwd",
	}
	for _, name := range bad {
		if err := validateBlobFile(name); err == nil {
			t.Fatalf("validateBlobFile(%q) unexpectedly succeeded", name)
		}
	}
	if err := validateBlobFile("p-1234.bin"); err != nil {
		t.Fatalf("validateBlobFile valid filename failed: %v", err)
	}
}

func TestOpenStoreDoesNotCreateMissingDirUntilWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "does-not-exist-yet")
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: &auditMemBackend{}})
	if err != nil {
		t.Fatalf("OpenStore on missing dir failed: %v", err)
	}
	if got := store.List(); len(got) != 0 {
		t.Fatalf("expected empty list, got %d", len(got))
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("read-only OpenStore/List must not create missing directory %q (stat err=%v)", dir, err)
	}
}
