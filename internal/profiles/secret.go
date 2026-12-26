package profiles

import (
	"errors"
	"fmt"
	"sync"
)

var (
	// ErrSecretStoreUnavailable is returned when the OS secret store cannot be
	// reached and the caller has not explicitly opted into in-memory mode.
	ErrSecretStoreUnavailable = errors.New("profiles: OS secret store is unavailable")

	// ErrSecretNotFound is returned when a requested secret reference does not exist.
	ErrSecretNotFound = errors.New("profiles: secret not found")
)

// SecretBackend stores per-profile 32-byte encryption keys outside profiles.json.
type SecretBackend interface {
	Get(ref string) ([]byte, error)
	Set(ref string, secret []byte) error
	Delete(ref string) error
	Name() string
	Persistent() bool
}

// MemorySecretBackend is an explicit opt-in volatile secret backend used when
// no OS secret store is available. Secrets are wiped on Delete and never touch disk.
type MemorySecretBackend struct {
	mu   sync.RWMutex
	keys map[string][]byte
}

// NewMemorySecretBackend creates an explicit in-memory SecretBackend.
func NewMemorySecretBackend() *MemorySecretBackend {
	return &MemorySecretBackend{keys: make(map[string][]byte)}
}

func (m *MemorySecretBackend) Name() string     { return "memory" }
func (m *MemorySecretBackend) Persistent() bool { return false }

func (m *MemorySecretBackend) Get(ref string) ([]byte, error) {
	if err := validateSecretRef(ref); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.keys[ref]
	if !ok {
		return nil, ErrSecretNotFound
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func (m *MemorySecretBackend) Set(ref string, secret []byte) error {
	if err := validateSecretRef(ref); err != nil {
		return err
	}
	if len(secret) == 0 {
		return errors.New("profiles: empty secret")
	}
	cp := make([]byte, len(secret))
	copy(cp, secret)
	m.mu.Lock()
	if old, ok := m.keys[ref]; ok {
		clear(old)
	}
	m.keys[ref] = cp
	m.mu.Unlock()
	return nil
}

func (m *MemorySecretBackend) Delete(ref string) error {
	if err := validateSecretRef(ref); err != nil {
		return err
	}
	m.mu.Lock()
	if old, ok := m.keys[ref]; ok {
		clear(old)
		delete(m.keys, ref)
	}
	m.mu.Unlock()
	return nil
}

func validateSecretRef(ref string) error {
	if ref == "" || len(ref) > 128 {
		return fmt.Errorf("profiles: invalid secret reference length")
	}
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return fmt.Errorf("profiles: invalid character in secret reference")
		}
	}
	return nil
}
