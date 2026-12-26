package profiles

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

const storeLockFileName = ".profiles.lock"

var (
	dirLocksMu sync.Mutex
	dirLocks   = make(map[string]*sync.RWMutex)
)

func getDirMutex(dir string) *sync.RWMutex {
	key := canonicalDirKey(dir)
	dirLocksMu.Lock()
	defer dirLocksMu.Unlock()
	mu, ok := dirLocks[key]
	if !ok {
		mu = &sync.RWMutex{}
		dirLocks[key] = mu
	}
	return mu
}

func canonicalDirKey(dir string) string {
	clean := filepath.Clean(dir)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

// lockShared acquires an in-process and cross-process shared lock for persistent stores.
// In memory-only mode, it is a no-op and never touches disk.
func (s *Store) lockShared() (func(), error) {
	if s.inMemoryOnly {
		return func() {}, nil
	}
	mu := getDirMutex(s.dir)
	mu.RLock()
	if _, err := os.Stat(s.dir); errors.Is(err, os.ErrNotExist) {
		return func() { mu.RUnlock() }, nil
	}
	fl, err := acquireStoreFileLock(filepath.Join(s.dir, storeLockFileName), false)
	if err != nil {
		mu.RUnlock()
		return nil, err
	}
	return func() {
		_ = fl.Close()
		mu.RUnlock()
	}, nil
}

// lockExclusive acquires an in-process and cross-process exclusive lock for persistent stores.
// In memory-only mode, it is a no-op and never touches disk.
func (s *Store) lockExclusive() (func(), error) {
	if s.inMemoryOnly {
		return func() {}, nil
	}
	mu := getDirMutex(s.dir)
	mu.Lock()
	fl, err := acquireStoreFileLock(filepath.Join(s.dir, storeLockFileName), true)
	if err != nil {
		mu.Unlock()
		return nil, err
	}
	return func() {
		_ = fl.Close()
		mu.Unlock()
	}, nil
}
