package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dracula-q/protoM-client/internal/appversion"
	"github.com/dracula-q/protoM-client/internal/updater"
)

func TestCLIUpdateUsesInjectedAppVersion(t *testing.T) {
	orig := appversion.Version
	t.Cleanup(func() { appversion.Version = orig })
	appversion.Version = "1.0.43"

	var downloadHits atomic.Int32
	newBin := []byte("new-binary-not-downloaded")
	sum := sha256.Sum256(newBin)
	assetName := fmt.Sprintf("protom-desktop-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.43",
				"body":     "current release",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/bin/" + assetName, "size": len(newBin)},
					{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/SHA256SUMS", "size": 128},
				},
			})
		case "/bin/" + assetName:
			downloadHits.Add(1)
			_, _ = w.Write(newBin)
		case "/SHA256SUMS":
			downloadHits.Add(1)
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	fakeExe := filepath.Join(t.TempDir(), "protom-desktop")
	if err := os.WriteFile(fakeExe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	checker := updater.NewChecker("test/repo", srv.URL+"/release", srv.Client())
	checker.AssetKind = "desktop"
	run := func(args ...string) (int, string, string) {
		var out, errBuf syncBuffer
		r := &appRunner{
			stdin:          strings.NewReader(""),
			stdout:         &out,
			stderr:         &errBuf,
			updateChecker:  checker,
			executablePath: fakeExe,
		}
		code := r.run(context.Background(), args)
		return code, out.String(), errBuf.String()
	}

	code, stdout, stderr := run("update", "check", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("update check failed (%d): %s", code, stderr)
	}
	var info updater.ReleaseInfo
	if err := json.Unmarshal([]byte(stdout), &info); err != nil {
		t.Fatalf("decode update check: %v", err)
	}
	if info.UpdateAvailable {
		t.Fatalf("installed 1.0.43 was re-offered: %+v", info)
	}
	if info.CurrentVersion != "1.0.43" {
		t.Fatalf("CurrentVersion = %q, want 1.0.43", info.CurrentVersion)
	}

	code, stdout, stderr = run("update", "apply", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("update apply no-op failed (%d): %s", code, stderr)
	}
	var applied map[string]any
	if err := json.Unmarshal([]byte(stdout), &applied); err != nil {
		t.Fatalf("decode apply output: %v", err)
	}
	if applied["applied"] != false {
		t.Fatalf("expected applied=false, got %+v", applied)
	}
	if downloadHits.Load() != 0 {
		t.Fatalf("downloads attempted for installed release: %d", downloadHits.Load())
	}
	gotExe, _ := os.ReadFile(fakeExe)
	if string(gotExe) != "old-binary" {
		t.Fatalf("executable changed on no-op: %q", gotExe)
	}

	code, stdout, stderr = run("version")
	if code != 0 || strings.TrimSpace(stdout) != "protoM 1.0.43" {
		t.Fatalf("version = %q code=%d stderr=%s", strings.TrimSpace(stdout), code, stderr)
	}

	// An older injected version still detects the published release.
	appversion.Version = "1.0.42"
	code, stdout, stderr = run("update", "check", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("update check older failed (%d): %s", code, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &info); err != nil {
		t.Fatalf("decode update check: %v", err)
	}
	if !info.UpdateAvailable {
		t.Fatalf("expected update for 1.0.42 -> v1.0.43: %+v", info)
	}
}

func TestCLIUpdateFailureDoesNotInstallOrModifyExecutable(t *testing.T) {
	assetName := fmt.Sprintf("protom-desktop-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}
	payload := []byte("new-binary")
	sum := sha256.Sum256(payload)
	goodSum := hex.EncodeToString(sum[:])

	cases := []struct {
		name string
		mode string
	}{
		{"manifest-404", "manifest404"},
		{"checksums-404", "sums404"},
		{"asset-404", "asset404"},
		{"checksum-mismatch", "badsum"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode := tc.mode
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/release" {
					if mode == "manifest404" {
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name": "v2.0.0",
						"assets": []map[string]any{
							{"name": assetName, "browser_download_url": srv.URL + "/bin/" + assetName, "size": len(payload)},
							{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/SHA256SUMS", "size": 128},
						},
					})
					return
				}
				if r.URL.Path == "/SHA256SUMS" {
					if mode == "sums404" {
						http.NotFound(w, r)
						return
					}
					digest := goodSum
					if mode == "badsum" {
						digest = strings.Repeat("0", 64)
					}
					fmt.Fprintf(w, "%s  %s\n", digest, assetName)
					return
				}
				if r.URL.Path == "/bin/"+assetName {
					if mode == "asset404" {
						http.NotFound(w, r)
						return
					}
					_, _ = w.Write(payload)
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()

			stateDir := t.TempDir()
			fakeExe := filepath.Join(t.TempDir(), "protom-desktop")
			if err := os.WriteFile(fakeExe, []byte("old-binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			checker := updater.NewChecker("test/repo", srv.URL+"/release", srv.Client())
			checker.AssetKind = "desktop"
			var out, errBuf syncBuffer
			r := &appRunner{
				stdin:          strings.NewReader(""),
				stdout:         &out,
				stderr:         &errBuf,
				updateChecker:  checker,
				currentVersion: "v1.0.0",
				executablePath: fakeExe,
			}
			code := r.run(context.Background(), []string{"update", "apply", "--state-dir", stateDir})
			if code == 0 {
				t.Fatalf("expected update failure exit, stdout=%s stderr=%s", out.String(), errBuf.String())
			}
			gotExe, err := os.ReadFile(fakeExe)
			if err != nil || string(gotExe) != "old-binary" {
				t.Fatalf("executable modified on failed update: %q err=%v", gotExe, err)
			}
			if _, err := os.Stat(fakeExe + ".old"); !os.IsNotExist(err) {
				t.Fatalf("backup created on failed update: %v", err)
			}
			updatesDir := filepath.Join(stateDir, "updates")
			if entries, err := os.ReadDir(updatesDir); err == nil && len(entries) != 0 {
				t.Fatalf("staged leftovers after failed update: %d", len(entries))
			}
		})
	}
}
