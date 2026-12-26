//go:build !unix && !windows

package profiles

type storeFileLock struct{}

func acquireStoreFileLock(string, bool) (*storeFileLock, error) {
	return &storeFileLock{}, nil
}

func (l *storeFileLock) Close() error { return nil }
