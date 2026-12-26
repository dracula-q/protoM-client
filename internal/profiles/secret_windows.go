//go:build windows

package profiles

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const cryptProtectUIForbidden = 0x1

// windowsDPAPIBackend protects per-profile AEAD keys using current-user DPAPI
// (CryptProtectData / CryptUnprotectData) and stores encrypted blobs under
// %LOCALAPPDATA%\protoM\secrets\ (or <baseDir>\secrets\).
type windowsDPAPIBackend struct {
	dir string
}

// DefaultSecretBackend returns the current-user Windows DPAPI secret backend.
func DefaultSecretBackend(baseDir string) (SecretBackend, error) {
	dir := ""
	if baseDir != "" {
		dir = filepath.Join(baseDir, "secrets")
	} else {
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			return nil, fmt.Errorf("%w: LOCALAPPDATA is not set", ErrSecretStoreUnavailable)
		}
		dir = filepath.Join(localAppData, "protoM", "secrets")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSecretStoreUnavailable, err)
	}
	return &windowsDPAPIBackend{dir: dir}, nil
}

func (b *windowsDPAPIBackend) Name() string     { return "windows-dpapi" }
func (b *windowsDPAPIBackend) Persistent() bool { return true }

func (b *windowsDPAPIBackend) keyPath(ref string) string {
	return filepath.Join(b.dir, ref+".dpapi")
}

func (b *windowsDPAPIBackend) Get(ref string) ([]byte, error) {
	if err := validateSecretRef(ref); err != nil {
		return nil, err
	}
	enc, err := os.ReadFile(b.keyPath(ref))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrSecretNotFound
		}
		return nil, err
	}
	if len(enc) == 0 {
		return nil, errors.New("profiles: empty DPAPI key blob")
	}
	return dpapiUnprotect(enc)
}

func (b *windowsDPAPIBackend) Set(ref string, secret []byte) error {
	if err := validateSecretRef(ref); err != nil {
		return err
	}
	if len(secret) == 0 {
		return errors.New("profiles: empty secret")
	}
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return err
	}
	enc, err := dpapiProtect(secret, "protoM:"+ref)
	if err != nil {
		return err
	}
	return writeFileAtomic(b.keyPath(ref), enc, 0o600)
}

func (b *windowsDPAPIBackend) Delete(ref string) error {
	if err := validateSecretRef(ref); err != nil {
		return err
	}
	err := os.Remove(b.keyPath(ref))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func dpapiProtect(plain []byte, desc string) ([]byte, error) {
	in := windows.DataBlob{
		Size: uint32(len(plain)),
		Data: &plain[0],
	}
	var descPtr *uint16
	if desc != "" {
		p, err := windows.UTF16PtrFromString(desc)
		if err != nil {
			return nil, err
		}
		descPtr = p
	}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, descPtr, nil, 0, nil, cryptProtectUIForbidden, &out); err != nil {
		return nil, fmt.Errorf("profiles: CryptProtectData failed: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	res := make([]byte, out.Size)
	copy(res, unsafe.Slice(out.Data, out.Size))
	return res, nil
}

func dpapiUnprotect(enc []byte) ([]byte, error) {
	in := windows.DataBlob{
		Size: uint32(len(enc)),
		Data: &enc[0],
	}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, cryptProtectUIForbidden, &out); err != nil {
		return nil, fmt.Errorf("profiles: CryptUnprotectData failed: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	res := make([]byte, out.Size)
	copy(res, unsafe.Slice(out.Data, out.Size))
	return res, nil
}
