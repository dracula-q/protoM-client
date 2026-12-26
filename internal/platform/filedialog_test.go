package platform

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDecodeFileURISpacesCyrillicAndSecurity(t *testing.T) {
	cyrillicPath := "/home/user/Загрузки/Профиль Шорох 1+2 #test.json"
	encodedURI := "file://" + (&url.URL{Path: cyrillicPath}).EscapedPath()

	gotLinux, err := decodeFileURIForOS(encodedURI, "linux")
	if err != nil {
		t.Fatalf("decodeFileURIForOS linux(%q) failed: %v", encodedURI, err)
	}
	if gotLinux != cyrillicPath {
		t.Fatalf("decoded linux path = %q, want %q", gotLinux, cyrillicPath)
	}

	// Windows drive letter URI decoding.
	winURI := "file:///C:/Users/%D0%AE%D0%B7%D0%B5%D1%80/Documents/My%20Profile.json"
	gotWin, err := decodeFileURIForOS(winURI, "windows")
	if err != nil {
		t.Fatalf("decodeFileURIForOS windows failed: %v", err)
	}
	wantWin := `C:\Users\Юзер\Documents\My Profile.json`
	if gotWin != wantWin {
		t.Fatalf("decoded windows path = %q, want %q", gotWin, wantWin)
	}

	// localhost authority allowed per RFC 8089.
	gotLocalhost, err := decodeFileURIForOS("file://localhost/tmp/test%20file.json", "linux")
	if err != nil || gotLocalhost != "/tmp/test file.json" {
		t.Fatalf("localhost file URI failed: got=%q err=%v", gotLocalhost, err)
	}

	// Reject remote hosts, wrong schemes, NUL bytes, and query/fragment tricks.
	for _, bad := range []string{
		"",
		"https://example.com/profile.json",
		"file://evil.attacker.invalid/share/profile.json",
		"file:///tmp/bad%00null.json",
		"file:///tmp/file.json?token=secret",
		"file:///tmp/file.json#frag",
	} {
		if _, err := decodeFileURIForOS(bad, "linux"); err == nil {
			t.Fatalf("expected decodeFileURIForOS(%q) to fail", bad)
		}
	}
}

func TestReadBoundedSelectedFileLimitsAndPathRedaction(t *testing.T) {
	dir := t.TempDir()

	// 1. Valid Cyrillic + space filename under limit.
	validName := "Мой профиль 01.json"
	validPath := filepath.Join(dir, validName)
	content := []byte(`{"socks5":"127.0.0.1:1080","links":[]}`)
	if err := os.WriteFile(validPath, content, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	data, base, err := readBoundedSelectedFile(validPath, 1024)
	if err != nil {
		t.Fatalf("readBoundedSelectedFile valid: %v", err)
	}
	if !bytes.Equal(data, content) || base != validName {
		t.Fatalf("got data=%q base=%q, want %q / %q", data, base, content, validName)
	}

	// 2. Oversized file rejected with ErrFileTooLarge and NEVER leaks directory path or secret content.
	secretDir := filepath.Join(dir, "PRIVATE_DIR_CANARY_991")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	bigPath := filepath.Join(secretDir, "oversized.json")
	bigPayload := bytes.Repeat([]byte("SECRET_FILE_CONTENT_CANARY_"), 128) // > 2048 bytes
	if err := os.WriteFile(bigPath, bigPayload, 0o600); err != nil {
		t.Fatalf("WriteFile big: %v", err)
	}
	_, _, err = readBoundedSelectedFile(bigPath, 1024)
	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge, got %v", err)
	}
	if strings.Contains(err.Error(), "PRIVATE_DIR_CANARY_991") || strings.Contains(err.Error(), "SECRET_FILE_CONTENT_CANARY_") {
		t.Fatalf("path or secret content leaked in error: %s", err.Error())
	}

	// 3. Directory rejected cleanly without leaking path.
	if _, _, err := readBoundedSelectedFile(secretDir, 1024); err == nil || strings.Contains(err.Error(), "PRIVATE_DIR_CANARY_991") {
		t.Fatalf("expected sanitized directory error, got %v", err)
	}

	// 4. Pre-cancelled context returns ErrDialogCancelled.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := OpenProfileFileDialog(ctx, FileDialogOptions{}); !errors.Is(err, ErrDialogCancelled) {
		t.Fatalf("expected ErrDialogCancelled on cancelled context, got %v", err)
	}
}

func TestPerAppSplitSupportHonestReporting(t *testing.T) {
	cap := PerAppSplitSupport()
	if cap.Platform == "" || cap.Mechanism == "" || cap.SummaryEN == "" || cap.SummaryRU == "" || cap.Detail == "" {
		t.Fatalf("incomplete PerAppSplitCapability: %+v", cap)
	}
	if cap.SummaryForLang("ru") != cap.SummaryRU || cap.SummaryForLang("en") != cap.SummaryEN {
		t.Fatalf("SummaryForLang mismatch: ru=%q en=%q", cap.SummaryForLang("ru"), cap.SummaryForLang("en"))
	}
	switch runtime.GOOS {
	case "android", "linux", "windows":
		if !cap.Supported {
			t.Fatalf("expected Supported=true on %s, got %+v", runtime.GOOS, cap)
		}
		if cap.DetailRU == "" {
			t.Fatalf("expected non-empty DetailRU on %s, got %+v", runtime.GOOS, cap)
		}
	}
}

func TestWriteFileAtomicSecureAndCancellation(t *testing.T) {
	// 1. Pre-cancelled SaveFileDialog returns ErrDialogCancelled immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SaveFileDialog(ctx, SaveFileDialogOptions{}); !errors.Is(err, ErrDialogCancelled) {
		t.Fatalf("cancelled SaveFileDialog = %v, want ErrDialogCancelled", err)
	}

	// 2. Atomic secure write with Unicode Cyrillic filename & 0600 permissions.
	dir := t.TempDir()
	target := filepath.Join(dir, "отчёт-протоМ 2026.json")
	payload1 := []byte(`{"version":1,"status":"old"}` + "\n")
	if err := WriteFileAtomicSecure(target, payload1); err != nil {
		t.Fatalf("WriteFileAtomicSecure initial: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}

	// 3. Overwrite atomically replaces contents and leaves no temp files behind.
	payload2 := []byte(`{"version":2,"status":"new"}` + "\n")
	if err := WriteFileAtomicSecure(target, payload2); err != nil {
		t.Fatalf("WriteFileAtomicSecure overwrite: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, payload2) {
		t.Fatalf("read overwritten file: got=%q err=%v", string(got), err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 file in dir (no leftover temp files), got %d err=%v", len(entries), err)
	}

	// 4. Read-only directory preserves existing file and returns ErrExportPermission without leaking path.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roDir := filepath.Join(t.TempDir(), "PRIVATE_RO_CANARY_773")
		if err := os.MkdirAll(roDir, 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		existing := filepath.Join(roDir, "keep-me.json")
		if err := os.WriteFile(existing, []byte("original-content"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if err := os.Chmod(roDir, 0o500); err != nil {
			t.Fatalf("Chmod roDir: %v", err)
		}
		defer os.Chmod(roDir, 0o700)

		err := WriteFileAtomicSecure(existing, []byte("should-not-overwrite"))
		if !errors.Is(err, ErrExportPermission) {
			t.Fatalf("expected ErrExportPermission in read-only dir, got %v", err)
		}
		if strings.Contains(err.Error(), "PRIVATE_RO_CANARY_773") {
			t.Fatalf("path leaked in write error: %v", err)
		}
		kept, rerr := os.ReadFile(existing)
		if rerr != nil || string(kept) != "original-content" {
			t.Fatalf("existing file must remain intact on failed write: got=%q err=%v", string(kept), rerr)
		}
	}
}
