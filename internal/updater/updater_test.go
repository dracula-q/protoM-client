package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCompareVersionsSemverEdgeCases(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.0.0", "v1.0.0", 0},
		{"1.0.0", "v1.0.0", 0},
		{"v1.0.0+build1", "v1.0.0+build999", 0},
		{"v1.0.0", "v1.0.1", -1},
		{"v1.0.1", "v1.0.0", 1},
		{"v1.2.0", "v1.10.0", -1},
		{"v1.2", "v1.2.0", 0},
		{"v1.2", "v1.2.1", -1},
		{"v1.0.0-rc.1", "v1.0.0", -1},
		{"v1.0.0", "v1.0.0-rc.1", 1},
		{"v1.0.0-rc.2", "v1.0.0-rc.10", -1},
		{"v1.0.0-alpha", "v1.0.0-beta", -1},
		{"v1.0.0-alpha.1", "v1.0.0-alpha.beta", -1},
		{"v1.0.0-dev", "v1.0.0", -1},
		{"v1.0.0-rc.1", "v1.0.0-rc.1.1", -1},
		{"dev", "v0.1.0", -1},
		{"dev", "v0.0.1-rc.1", -1},
		{"v2.0.0-rc.1", "v1.9.9", 1},
	}

	for _, tc := range cases {
		got := CompareVersions(tc.a, tc.b)
		if got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func makeTestTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(content)),
		}); err != nil {
			t.Fatalf("tar write header: %v", err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("tar write body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func makeTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestCheckerGitHubReleaseAndDownloadVerification(t *testing.T) {
	linuxPayload := makeTestTarGz(t, map[string][]byte{
		"protom-desktop-linux-amd64/protom-gui":     []byte("#!/bin/sh\necho new-linux-gui\n"),
		"protom-desktop-linux-amd64/protom-desktop": []byte("#!/bin/sh\necho new-linux-cli\n"),
	})
	winPayload := makeTestZip(t, map[string][]byte{
		"protom-desktop-win-amd64/protom-gui.exe": []byte("MZ-new-windows-gui"),
	})
	androidPayload := []byte("PK-fake-android-apk-v2.0.0")

	var tamperChecksum atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v2.0.0",
				"body":         "Added subscriptions and auto-updater",
				"html_url":     "https://github.com/dracula-q/protoM-client/releases/tag/v2.0.0",
				"published_at": "2026-12-17T12:00:00Z",
				"assets": []map[string]any{
					{"name": "protom-server-linux-amd64.tar.gz", "browser_download_url": srv.URL + "/dl/server.tar.gz", "size": 100},
					{"name": "protom-desktop-linux-amd64.tar.gz", "browser_download_url": srv.URL + "/dl/protom-desktop-linux-amd64.tar.gz", "size": len(linuxPayload)},
					{"name": "protom-desktop-win-amd64.zip", "browser_download_url": srv.URL + "/dl/protom-desktop-win-amd64.zip", "size": len(winPayload)},
					{"name": "protom-android-arm64.apk", "browser_download_url": srv.URL + "/dl/protom-android-arm64.apk", "size": len(androidPayload)},
					{"name": "protom-android-arm64.aar", "browser_download_url": srv.URL + "/dl/protom-android-arm64.aar", "size": 10},
					{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/dl/SHA256SUMS", "size": 256},
				},
			})
		case "/dl/protom-desktop-linux-amd64.tar.gz":
			_, _ = w.Write(linuxPayload)
		case "/dl/protom-desktop-win-amd64.zip":
			_, _ = w.Write(winPayload)
		case "/dl/protom-android-arm64.apk":
			_, _ = w.Write(androidPayload)
		case "/dl/SHA256SUMS":
			linuxHash := sha256Hex(linuxPayload)
			if tamperChecksum.Load() {
				linuxHash = strings.Repeat("0", 64)
			}
			fmt.Fprintf(w, "%s  protom-desktop-linux-amd64.tar.gz\n%s  protom-desktop-win-amd64.zip\n%s  protom-android-arm64.apk\n",
				linuxHash, sha256Hex(winPayload), sha256Hex(androidPayload))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Newer release detected for Linux amd64.
	linuxChecker := NewChecker("dracula-q/protoM-client", srv.URL+"/releases/latest", srv.Client())
	linuxChecker.TargetOS = "linux"
	linuxChecker.TargetArch = "amd64"

	info, err := linuxChecker.Check(context.Background(), "v1.5.0")
	if err != nil {
		t.Fatalf("Check newer: %v", err)
	}
	if !info.UpdateAvailable || info.Version != "v2.0.0" {
		t.Fatalf("unexpected ReleaseInfo: %+v", info)
	}
	if info.AssetName != "protom-desktop-linux-amd64.tar.gz" {
		t.Fatalf("AssetName = %q, want protom-desktop-linux-amd64.tar.gz", info.AssetName)
	}
	if info.ChecksumsURL == "" || info.HTMLURL == "" || info.PublishedAt.IsZero() {
		t.Fatalf("missing release metadata fields: %+v", info)
	}

	// 2. Up-to-date check returns UpdateAvailable == false.
	upToDate, err := linuxChecker.Check(context.Background(), "v2.0.0")
	if err != nil {
		t.Fatalf("Check up-to-date: %v", err)
	}
	if upToDate.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable == false for v2.0.0, got true")
	}

	// 3. Explicit TargetOS/TargetArch override works for Windows and Android (not matching darwin!).
	winChecker := NewChecker("dracula-q/protoM-client", srv.URL+"/releases/latest", srv.Client())
	winChecker.TargetOS = "windows"
	winChecker.TargetArch = "amd64"
	winInfo, err := winChecker.Check(context.Background(), "v1.0.0")
	if err != nil || winInfo.AssetName != "protom-desktop-win-amd64.zip" {
		t.Fatalf("windows check failed: info=%+v err=%v", winInfo, err)
	}

	androidChecker := NewChecker("dracula-q/protoM-client", srv.URL+"/releases/latest", srv.Client())
	androidChecker.TargetOS = "android"
	androidChecker.TargetArch = "arm64"
	androidInfo, err := androidChecker.Check(context.Background(), "v1.0.0")
	if err != nil || androidInfo.AssetName != "protom-android-arm64.apk" {
		t.Fatalf("android check failed: info=%+v err=%v", androidInfo, err)
	}

	// 4. DownloadAndVerify succeeds with valid SHA-256 and invokes progress callback.
	stageDir := t.TempDir()
	var lastDownloaded int64
	stagedPath, err := linuxChecker.DownloadAndVerify(context.Background(), info, stageDir, func(downloaded, total int64) {
		lastDownloaded = downloaded
	})
	if err != nil {
		t.Fatalf("DownloadAndVerify valid: %v", err)
	}
	if lastDownloaded != int64(len(linuxPayload)) {
		t.Fatalf("progress downloaded = %d, want %d", lastDownloaded, len(linuxPayload))
	}
	gotBytes, err := os.ReadFile(stagedPath)
	if err != nil || !bytes.Equal(gotBytes, linuxPayload) {
		t.Fatalf("staged file mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// 5. Tampered checksum MUST fail with ErrChecksumMismatch and leave NO staged/temp files behind!
	tamperChecksum.Store(true)
	tamperDir := t.TempDir()
	if _, err := linuxChecker.DownloadAndVerify(context.Background(), info, tamperDir, nil); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
	entries, err := os.ReadDir(tamperDir)
	if err != nil {
		t.Fatalf("ReadDir tamperDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("tampered file was not deleted, remaining entries: %d", len(entries))
	}
}

func TestCustomManifestNamesFromURL(t *testing.T) {
	const linux = "protom-desktop-linux-amd64.tar.gz"
	const windows = "protom-gui-windows-amd64.exe"
	const base = "https://mirror.example.invalid/releases/"
	for _, tc := range []struct {
		name       string
		assets     any
		wantName   string
		wantChecks bool
	}{
		{"map-correct", map[string]any{"linux/amd64": rawAsset{URL: base + linux + "?download=1"}}, linux, false},
		{"map-mislabeled", map[string]any{"linux/amd64": rawAsset{URL: base + windows}}, "", false},
		{"list", []rawAsset{{URL: base + windows}, {URL: base + linux}, {URL: base + "SHA256SUMS"}}, linux, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"version": "2.0.0", "assets": tc.assets})
			}))
			defer srv.Close()
			c := NewChecker("", srv.URL, srv.Client())
			c.TargetOS, c.TargetArch = "linux", "amd64"
			info, err := c.Check(context.Background(), "1.0.0")
			if err != nil {
				t.Fatal(err)
			}
			if info.AssetName != tc.wantName || (info.AssetURL != "") != (tc.wantName != "") {
				t.Errorf("asset=%q URL=%q; want %q", info.AssetName, info.AssetURL, tc.wantName)
			}
			if tc.wantChecks && info.ChecksumsURL != base+"SHA256SUMS" {
				t.Errorf("checksums=%q", info.ChecksumsURL)
			}
		})
	}
}

func TestCustomManifestEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":       "v3.1.0",
			"release_notes": "Mirror release",
			"checksums_url": "https://mirror.example/SHA256SUMS",
			"assets": map[string]any{
				"linux/amd64": map[string]any{
					"name": "protom-desktop-linux-amd64.tar.gz",
					"url":  "https://mirror.example/protom-desktop-linux-amd64.tar.gz",
					"size": 123456,
				},
			},
		})
	}))
	defer srv.Close()

	c := NewChecker("", srv.URL, srv.Client())
	c.TargetOS = "linux"
	c.TargetArch = "amd64"
	info, err := c.Check(context.Background(), "v3.0.0")
	if err != nil {
		t.Fatalf("Check custom manifest: %v", err)
	}
	if !info.UpdateAvailable || info.Version != "v3.1.0" || info.AssetURL != "https://mirror.example/protom-desktop-linux-amd64.tar.gz" {
		t.Fatalf("unexpected custom manifest info: %+v", info)
	}
}

func TestApplyDesktopBinaryTarGzZipAndRaw(t *testing.T) {
	// 1. Apply from .tar.gz archive (Linux style).
	dir := t.TempDir()
	exePath := filepath.Join(dir, "protom-gui")
	if err := os.WriteFile(exePath, []byte("old-linux-binary"), 0o755); err != nil {
		t.Fatalf("write old exe: %v", err)
	}
	archivePath := filepath.Join(t.TempDir(), "protom-desktop-linux-amd64.tar.gz")
	archiveBytes := makeTestTarGz(t, map[string][]byte{
		"protom-desktop-linux-amd64/protom-gui": []byte("new-linux-binary-v2"),
	})
	if err := os.WriteFile(archivePath, archiveBytes, 0o600); err != nil {
		t.Fatalf("write tar.gz: %v", err)
	}

	if err := ApplyDesktopBinary(archivePath, exePath); err != nil {
		t.Fatalf("ApplyDesktopBinary tar.gz: %v", err)
	}
	gotNew, err := os.ReadFile(exePath)
	if err != nil || string(gotNew) != "new-linux-binary-v2" {
		t.Fatalf("replaced binary mismatch: %q err=%v", string(gotNew), err)
	}
	gotOld, err := os.ReadFile(exePath + ".old")
	if err != nil || string(gotOld) != "old-linux-binary" {
		t.Fatalf(".old backup mismatch: %q err=%v", string(gotOld), err)
	}
	if err := CleanupOldBackup(exePath); err != nil {
		t.Fatalf("CleanupOldBackup: %v", err)
	}
	if _, err := os.Stat(exePath + ".old"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".old backup still exists after cleanup")
	}

	// 2. Apply from .zip archive (Windows style).
	winDir := t.TempDir()
	winExe := filepath.Join(winDir, "protom-gui.exe")
	if err := os.WriteFile(winExe, []byte("old-win-exe"), 0o755); err != nil {
		t.Fatalf("write old win exe: %v", err)
	}
	zipPath := filepath.Join(t.TempDir(), "protom-desktop-win-amd64.zip")
	zipBytes := makeTestZip(t, map[string][]byte{
		"protom-desktop-win-amd64/protom-gui.exe": []byte("new-win-exe-v2"),
	})
	if err := os.WriteFile(zipPath, zipBytes, 0o600); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	if err := ApplyDesktopBinary(zipPath, winExe); err != nil {
		t.Fatalf("ApplyDesktopBinary zip: %v", err)
	}
	gotWinNew, _ := os.ReadFile(winExe)
	gotWinOld, _ := os.ReadFile(winExe + ".old")
	if string(gotWinNew) != "new-win-exe-v2" || string(gotWinOld) != "old-win-exe" {
		t.Fatalf("zip apply mismatch: new=%q old=%q", string(gotWinNew), string(gotWinOld))
	}

	// 3. Apply raw binary directly.
	rawStage := filepath.Join(t.TempDir(), "protom-gui-raw")
	if err := os.WriteFile(rawStage, []byte("raw-binary-v3"), 0o600); err != nil {
		t.Fatalf("write raw binary: %v", err)
	}
	if err := ApplyDesktopBinary(rawStage, exePath); err != nil {
		t.Fatalf("ApplyDesktopBinary raw: %v", err)
	}
	gotRawNew, _ := os.ReadFile(exePath)
	gotRawOld, _ := os.ReadFile(exePath + ".old")
	if string(gotRawNew) != "raw-binary-v3" || string(gotRawOld) != "new-linux-binary-v2" {
		t.Fatalf("raw apply mismatch: new=%q old=%q", string(gotRawNew), string(gotRawOld))
	}

	// 4. Archive missing target binary returns ErrBinaryNotFoundInArchive without clobbering exePath.
	badZip := filepath.Join(t.TempDir(), "wrong.zip")
	if err := os.WriteFile(badZip, makeTestZip(t, map[string][]byte{"unrelated.txt": []byte("hi")}), 0o600); err != nil {
		t.Fatalf("write bad zip: %v", err)
	}
	if err := ApplyDesktopBinary(badZip, exePath); !errors.Is(err, ErrBinaryNotFoundInArchive) {
		t.Fatalf("expected ErrBinaryNotFoundInArchive, got %v", err)
	}
	stillThere, _ := os.ReadFile(exePath)
	if string(stillThere) != "raw-binary-v3" {
		t.Fatalf("exePath corrupted after failed apply: %q", string(stillThere))
	}

	// 5. Incompatible standalone raw files must be rejected without touching exePath.
	wrongProd := filepath.Join(t.TempDir(), "protom-client-linux-amd64")
	if err := os.WriteFile(wrongProd, []byte("wrong-product"), 0o600); err != nil {
		t.Fatalf("write wrongProd: %v", err)
	}
	if err := ApplyDesktopBinary(wrongProd, exePath); !errors.Is(err, ErrIncompatibleAsset) {
		t.Fatalf("expected ErrIncompatibleAsset for wrong product, got %v", err)
	}

	peFile := filepath.Join(t.TempDir(), "protom-gui-raw")
	if err := os.WriteFile(peFile, []byte("MZ\x90\x00pe-binary"), 0o600); err != nil {
		t.Fatalf("write peFile: %v", err)
	}
	if err := ApplyDesktopBinary(peFile, exePath); !errors.Is(err, ErrIncompatibleAsset) {
		t.Fatalf("expected ErrIncompatibleAsset for PE on non-exe, got %v", err)
	}

	elfFile := filepath.Join(t.TempDir(), "protom-gui.exe")
	if err := os.WriteFile(elfFile, []byte("\x7fELF\x02\x01\x01\x00"), 0o600); err != nil {
		t.Fatalf("write elfFile: %v", err)
	}
	if err := ApplyDesktopBinary(elfFile, winExe); !errors.Is(err, ErrIncompatibleAsset) {
		t.Fatalf("expected ErrIncompatibleAsset for ELF on .exe, got %v", err)
	}

	rpmFile := filepath.Join(t.TempDir(), "protom-gui-linux-amd64")
	if err := os.WriteFile(rpmFile, []byte{0xed, 0xab, 0xee, 0xdb, 0x03, 0x00, 0x00, 0x00}, 0o600); err != nil {
		t.Fatalf("write rpmFile: %v", err)
	}
	if err := ApplyDesktopBinary(rpmFile, exePath); !errors.Is(err, ErrIncompatibleAsset) {
		t.Fatalf("expected ErrIncompatibleAsset for RPM magic, got %v", err)
	}

	stillThere2, _ := os.ReadFile(exePath)
	if string(stillThere2) != "raw-binary-v3" {
		t.Fatalf("exePath corrupted after incompatible raw apply: %q", string(stillThere2))
	}
}

func TestSelectPlatformAssetStrictProductFormatAndArch(t *testing.T) {
	// Incompatible product or format must not be selected even when it is the only asset.
	rejected := []struct {
		name, osName, arch, kind string
	}{
		{"protom-client-linux-amd64", "linux", "amd64", "gui"},
		{"protom-client-linux-amd64.tar.gz", "linux", "amd64", "gui"},
		{"protom-desktop-linux-amd64", "linux", "amd64", "gui"},
		{"protom-android-arm64.aar", "android", "arm64", "android"},
		{"protom-android-arm64.zip", "android", "arm64", "android"},
		{"protom-gui-linux-x86_64", "linux", "386", "gui"},
		{"protom-gui-linux-x86-64", "linux", "386", "gui"},
		{"protom-desktop-win-amd64.tar.gz", "windows", "amd64", "gui"},
		{"protom-gui-linux-amd64.rpm", "linux", "amd64", "gui"},
		{"protom-gui-linux-amd64.deb", "linux", "amd64", "gui"},
		{"protom-gui-linux-amd64.AppImage", "linux", "amd64", "gui"},
		{"protom-gui-linux-amd64.tar.xz", "linux", "amd64", "gui"},
	}
	for _, tc := range rejected {
		if got, ok := selectPlatformAsset([]rawAsset{{Name: tc.name, BrowserDownloadURL: "https://example.invalid/a"}}, tc.osName, tc.arch, tc.kind); ok {
			t.Errorf("selectPlatformAsset(%q, %s/%s, kind=%s) selected %q, want reject", tc.name, tc.osName, tc.arch, tc.kind, got.Name)
		}
	}

	// Compatible assets (including x86_64 alias and desktop archives for gui) must match.
	accepted := []struct {
		name, osName, arch, kind string
	}{
		{"protom-gui-linux-x86_64", "linux", "amd64", "gui"},
		{"protom-gui-linux-x86-64.tar.gz", "linux", "amd64", "gui"},
		{"protom-desktop-linux-amd64.tar.gz", "linux", "amd64", "gui"},
		{"protom-desktop-win-amd64.zip", "windows", "amd64", "gui"},
		{"protom-desktop-linux-amd64", "linux", "amd64", "desktop"},
		{"protom-android-arm64.apk", "android", "arm64", "android"},
	}
	for _, tc := range accepted {
		if _, ok := selectPlatformAsset([]rawAsset{{Name: tc.name, BrowserDownloadURL: "https://example.invalid/a"}}, tc.osName, tc.arch, tc.kind); !ok {
			t.Errorf("selectPlatformAsset(%q, %s/%s, kind=%s) rejected, want accept", tc.name, tc.osName, tc.arch, tc.kind)
		}
	}
}
