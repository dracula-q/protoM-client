//go:build !unix && !windows

package platform

import "os"

type fileLock struct {
	f *os.File
}

func acquireFileLock(string) (*fileLock, error) {
	return &fileLock{}, nil
}

func (l *fileLock) Close() error { return nil }
