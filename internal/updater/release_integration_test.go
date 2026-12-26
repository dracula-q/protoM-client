package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// workflowReleasePayloads mirrors the artifact names produced by
// scripts/build-clients.sh + scripts/ci-release.sh stage.
func workflowReleasePayloads(t *testing.T) (map[string][]byte, []byte) {
	t.Helper()
	linux := makeTestTarGz(t, map[string][]byte{
		"protom-desktop-linux-amd64/protom-gui":     []byte("#!/bin/sh\necho gui-1.0.43\n"),
		"protom-desktop-linux-amd64/protom-desktop": []byte("#!/bin/sh\necho desktop-1.0.43\n"),
	})
	win := makeTestZip(t, map[string][]byte{
		"protom-desktop-win-amd64/protom-gui.exe":     []byte("MZ-gui-1.0.43"),
		"protom-desktop-win-amd64/protom-desktop.exe": []byte("MZ-desktop-1.0.43"),
	})
	apk := []byte("PK\x03\x04signed-release-apk-1.0.43")
	cli := []byte("cli-archive-placeholder")
	aar := []byte("aar-placeholder")

	payloads := map[string][]byte{
		"protom-client-linux-amd64.tar.gz":  cli,
		"protom-client-linux-arm64.tar.gz":  cli,
		"protom-client-win-amd64.zip":       cli,
		"protom-client-win-arm64.zip":       cli,
		"protom-client-android-arm64.zip":   cli,
		"protom-desktop-linux-amd64.tar.gz": linux,
		"protom-desktop-win-amd64.zip":      win,
		"protom-android-arm64.aar":          aar,
		"protom-android-arm64-release.apk":  apk,
	}
	var sums strings.Builder
	for _, name := range []string{
		"protom-client-android-arm64.zip",
		"protom-client-linux-amd64.tar.gz",
		"protom-client-linux-arm64.tar.gz",
		"protom-client-win-amd64.zip",
		"protom-client-win-arm64.zip",
		"protom-android-arm64-release.apk",
		"protom-android-arm64.aar",
		"protom-desktop-linux-amd64.tar.gz",
		"protom-desktop-win-amd64.zip",
	} {
		h := sha256.Sum256(payloads[name])
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), name)
	}
	payloads["SHA256SUMS"] = []byte(sums.String())
	return payloads, []byte(sums.String())
}

func TestWorkflowReleaseAssetsSelectAndVerify(t *testing.T) {
	payloads, _ := workflowReleasePayloads(t)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/dracula-q/protoM-client/releases/latest" {
			assets := make([]map[string]any, 0, len(payloads))
			for name, body := range payloads {
				assets = append(assets, map[string]any{
					"name":                 name,
					"browser_download_url": srv.URL + "/download/" + name,
					"url":                  srv.URL + "/api-asset/" + name,
					"size":                 len(body),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v1.0.43",
				"body":         "Real release layout",
				"html_url":     "https://github.com/dracula-q/protoM-client/releases/tag/v1.0.43",
				"published_at": "2026-12-26T12:00:00Z",
				"assets":       assets,
			})
			return
		}
		const prefix = "/download/"
		if strings.HasPrefix(r.URL.Path, prefix) {
			name := strings.TrimPrefix(r.URL.Path, prefix)
			if body, ok := payloads[name]; ok {
				_, _ = w.Write(body)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cases := []struct {
		name      string
		osName    string
		arch      string
		kind      string
		assetName string
	}{
		{"desktop-linux", "linux", "amd64", "desktop", "protom-desktop-linux-amd64.tar.gz"},
		{"desktop-windows", "windows", "amd64", "desktop", "protom-desktop-win-amd64.zip"},
		{"gui-linux", "linux", "amd64", "gui", "protom-desktop-linux-amd64.tar.gz"},
		{"gui-windows", "windows", "amd64", "gui", "protom-desktop-win-amd64.zip"},
		{"android", "android", "arm64", "android", "protom-android-arm64-release.apk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewChecker("dracula-q/protoM-client", srv.URL+"/repos/dracula-q/protoM-client/releases/latest", srv.Client())
			c.TargetOS = tc.osName
			c.TargetArch = tc.arch
			c.AssetKind = tc.kind

			info, err := c.Check(context.Background(), "1.0.42")
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if !info.UpdateAvailable || info.Version != "v1.0.43" {
				t.Fatalf("unexpected release: %+v", info)
			}
			if info.AssetName != tc.assetName {
				t.Fatalf("AssetName = %q, want %q", info.AssetName, tc.assetName)
			}
			if info.ChecksumsURL != srv.URL+"/download/SHA256SUMS" {
				t.Fatalf("ChecksumsURL = %q", info.ChecksumsURL)
			}
			if !info.Installable() {
				t.Fatalf("release should be installable: %+v", info)
			}

			// Running the just-released version (tag is v1.0.43, injected
			// appversion is 1.0.43) must not re-offer the update.
			same, err := c.Check(context.Background(), "1.0.43")
			if err != nil {
				t.Fatalf("Check same version: %v", err)
			}
			if same.UpdateAvailable || same.Installable() {
				t.Fatalf("installed release re-offered: %+v", same)
			}

			staged, err := c.DownloadAndVerify(context.Background(), info, t.TempDir(), nil)
			if err != nil {
				t.Fatalf("DownloadAndVerify: %v", err)
			}
			got, err := os.ReadFile(staged)
			if err != nil {
				t.Fatalf("read staged: %v", err)
			}
			want := payloads[tc.assetName]
			if string(got) != string(want) {
				t.Fatalf("staged content mismatch for %s", tc.assetName)
			}
		})
	}
}

func TestAndroidSelectionRejectsUnsignedAndDebugAPKs(t *testing.T) {
	assets := []rawAsset{
		{Name: "protom-android-arm64-release-unsigned.apk", BrowserDownloadURL: "https://example.invalid/unsigned"},
		{Name: "protom-android-arm64-debug.apk", BrowserDownloadURL: "https://example.invalid/debug"},
		{Name: "protom-android-arm64.aar", BrowserDownloadURL: "https://example.invalid/aar"},
		{Name: "protom-client-android-arm64.zip", BrowserDownloadURL: "https://example.invalid/zip"},
		{Name: "protom-android-arm64-release.apk", BrowserDownloadURL: "https://example.invalid/signed"},
	}
	got, ok := selectPlatformAsset(assets, "android", "arm64", "android")
	if !ok || got.Name != "protom-android-arm64-release.apk" {
		t.Fatalf("selected %+v ok=%v, want signed release APK", got, ok)
	}
	if _, ok := selectPlatformAsset(assets[:4], "android", "arm64", "android"); ok {
		t.Fatalf("unsigned/debug/non-APK assets must not be selected")
	}
}

func TestGitHubReleaseRedirectsLoopback(t *testing.T) {
	payload := makeTestTarGz(t, map[string][]byte{
		"protom-desktop-linux-amd64/protom-gui": []byte("new-gui-via-redirect"),
	})
	sum := sha256.Sum256(payload)
	sums := fmt.Sprintf("%s  protom-desktop-linux-amd64.tar.gz\n", hex.EncodeToString(sum[:]))

	var assetHits, sumHits atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("redirect leaked headers: referer=%q auth=%q", r.Referer(), r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/asset":
			if r.URL.Query().Get("sig") != "ok" {
				http.Error(w, "bad sig", http.StatusForbidden)
				return
			}
			assetHits.Add(1)
			_, _ = w.Write(payload)
		case "/sums":
			if r.URL.Query().Get("sig") != "ok" {
				http.Error(w, "bad sig", http.StatusForbidden)
				return
			}
			sumHits.Add(1)
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdn.Close()

	var origin *httptest.Server
	origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/dracula-q/protoM-client/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.0.43",
				"assets": []map[string]any{
					{
						"name":                 "protom-desktop-linux-amd64.tar.gz",
						"browser_download_url": origin.URL + "/dracula-q/protoM-client/releases/download/v1.0.43/protom-desktop-linux-amd64.tar.gz",
						"size":                 len(payload),
					},
					{
						"name":                 "SHA256SUMS",
						"browser_download_url": origin.URL + "/dracula-q/protoM-client/releases/download/v1.0.43/SHA256SUMS",
						"size":                 len(sums),
					},
				},
			})
		case "/dracula-q/protoM-client/releases/download/v1.0.43/protom-desktop-linux-amd64.tar.gz":
			http.Redirect(w, r, cdn.URL+"/asset?sig=ok", http.StatusFound)
		case "/dracula-q/protoM-client/releases/download/v1.0.43/SHA256SUMS":
			http.Redirect(w, r, cdn.URL+"/sums?sig=ok", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()

	c := NewChecker("dracula-q/protoM-client", origin.URL+"/repos/dracula-q/protoM-client/releases/latest", origin.Client())
	c.TargetOS = "linux"
	c.TargetArch = "amd64"
	c.AssetKind = "desktop"
	info, err := c.Check(context.Background(), "1.0.42")
	if err != nil || !info.UpdateAvailable {
		t.Fatalf("Check via loopback GitHub-style endpoint: info=%+v err=%v", info, err)
	}
	staged, err := c.DownloadAndVerify(context.Background(), info, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("DownloadAndVerify via redirects: %v", err)
	}
	got, err := os.ReadFile(staged)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("redirected content mismatch: err=%v len=%d", err, len(got))
	}
	if assetHits.Load() != 1 || sumHits.Load() != 1 {
		t.Fatalf("redirect hits asset=%d sums=%d, want 1/1", assetHits.Load(), sumHits.Load())
	}
}

func TestRedirectPolicyRemainsStrict(t *testing.T) {
	// HTTPS -> HTTP downgrade is refused and target is never contacted.
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainHits.Add(1)
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
	}))
	defer plain.Close()

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/manifest?token=DOWNGRADE_SECRET", http.StatusFound)
	}))
	defer tlsSrv.Close()

	c := NewChecker("", tlsSrv.URL+"/manifest?token=ORIGIN_SECRET", tlsSrv.Client())
	_, err := c.Check(context.Background(), "1.0.0")
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL for https->http downgrade, got %v", err)
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("error leaked URL token: %v", err)
	}
	if plainHits.Load() != 0 {
		t.Fatalf("downgraded target was contacted %d times", plainHits.Load())
	}

	// Non-loopback origin must not redirect to a private/local host.
	client := (&Checker{}).httpClient(2 * time.Second)
	req, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1/asset", nil)
	viaReq, _ := http.NewRequest(http.MethodGet, "https://github.com/dracula-q/protoM-client/releases/download/v1.0.43/SHA256SUMS", nil)
	if err := client.CheckRedirect(req, []*http.Request{viaReq}); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL for public->private redirect, got %v", err)
	}

	// Disallowed schemes remain refused.
	if err := validateHTTPURL("file:///etc/passwd"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("file:// must be rejected, got %v", err)
	}
	if err := validateHTTPURL("http://github.com/dracula-q/protoM-client"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("non-loopback http must be rejected, got %v", err)
	}
}

func TestCustomEndpointDoesNotBypassURLTrust(t *testing.T) {
	// Non-loopback plain HTTP custom endpoint remains forbidden.
	c := NewChecker("", "http://updates.example/manifest.json", nil)
	if _, err := c.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL for non-loopback custom endpoint, got %v", err)
	}

	// Loopback custom manifest may be consulted, but a plain-HTTP non-loopback
	// asset/checksum URL must fail before downloading.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":       "v2.0.0",
			"asset_name":    "protom-desktop-linux-amd64.tar.gz",
			"asset_url":     "http://mirror.example/protom-desktop-linux-amd64.tar.gz",
			"checksums_url": "http://mirror.example/SHA256SUMS",
		})
	}))
	defer srv.Close()
	lc := NewChecker("", srv.URL, srv.Client())
	lc.TargetOS = "linux"
	lc.TargetArch = "amd64"
	lc.AssetKind = "desktop"
	info, err := lc.Check(context.Background(), "1.0.0")
	if err != nil || !info.UpdateAvailable {
		t.Fatalf("loopback custom manifest failed: info=%+v err=%v", info, err)
	}
	if _, err := lc.DownloadAndVerify(context.Background(), info, t.TempDir(), nil); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL for insecure custom asset URL, got %v", err)
	}

	// Explicitly allowing insecure HTTP is still opt-in only; the default
	// Checker must not have it enabled.
	if (&Checker{}).AllowInsecureHTTP {
		t.Fatal("AllowInsecureHTTP must default to false")
	}
}

func TestUpdateErrorsDoNotStageOrLeakTokens(t *testing.T) {
	// 404 release manifest.
	srv404 := httptest.NewServer(http.NotFoundHandler())
	defer srv404.Close()
	c404 := NewChecker("", srv404.URL+"/repos/dracula-q/protoM-client/releases/latest", srv404.Client())
	if info, err := c404.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrHTTPStatus) || info != nil {
		t.Fatalf("404 Check: info=%+v err=%v", info, err)
	}

	// 404 SHA256SUMS and 404 asset leave no staged files behind.
	payload := makeTestTarGz(t, map[string][]byte{
		"protom-desktop-linux-amd64/protom-gui": []byte("payload"),
	})
	sum := sha256.Sum256(payload)
	var failSums, failAsset atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v2.0.0",
				"assets": []map[string]any{
					{"name": "protom-desktop-linux-amd64.tar.gz", "browser_download_url": srv.URL + "/asset", "size": len(payload)},
					{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/sums", "size": 128},
				},
			})
		case "/sums":
			if failSums.Load() {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, "%s  protom-desktop-linux-amd64.tar.gz\n", hex.EncodeToString(sum[:]))
		case "/asset":
			if failAsset.Load() {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewChecker("", srv.URL+"/manifest", srv.Client())
	c.TargetOS = "linux"
	c.TargetArch = "amd64"
	c.AssetKind = "desktop"
	info, err := c.Check(context.Background(), "1.0.0")
	if err != nil || !info.Installable() {
		t.Fatalf("Check: info=%+v err=%v", info, err)
	}
	failSums.Store(true)
	dir1 := t.TempDir()
	if _, err := c.DownloadAndVerify(context.Background(), info, dir1, nil); !errors.Is(err, ErrHTTPStatus) {
		t.Fatalf("404 SHA256SUMS: %v", err)
	}
	if entries, _ := os.ReadDir(dir1); len(entries) != 0 {
		t.Fatalf("staged files after 404 checksums: %d", len(entries))
	}
	failSums.Store(false)
	failAsset.Store(true)
	dir2 := t.TempDir()
	if _, err := c.DownloadAndVerify(context.Background(), info, dir2, nil); !errors.Is(err, ErrHTTPStatus) {
		t.Fatalf("404 asset: %v", err)
	}
	if entries, _ := os.ReadDir(dir2); len(entries) != 0 {
		t.Fatalf("staged files after 404 asset: %d", len(entries))
	}

	// Offline manifest error must not echo URL tokens.
	offline := httptest.NewServer(http.NotFoundHandler())
	offlineURL := offline.URL + "/manifest?token=OFFLINE_SECRET_TOKEN"
	offline.Close()
	cOff := NewChecker("", offlineURL, nil)
	if _, err := cOff.Check(context.Background(), "1.0.0"); err == nil {
		t.Fatal("expected offline Check error")
	} else if strings.Contains(err.Error(), "OFFLINE_SECRET_TOKEN") {
		t.Fatalf("offline error leaked token: %v", err)
	}

	// Offline asset error must not echo URL tokens and must stage nothing.
	closedAsset := httptest.NewServer(http.NotFoundHandler())
	closedAssetURL := closedAsset.URL + "/asset?token=ASSET_SECRET_TOKEN"
	closedAsset.Close()
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  protom-desktop-linux-amd64.tar.gz\n", hex.EncodeToString(sum[:]))
	}))
	defer live.Close()
	rel := &ReleaseInfo{
		UpdateAvailable: true,
		Version:         "v2.0.0",
		AssetName:       "protom-desktop-linux-amd64.tar.gz",
		AssetURL:        closedAssetURL,
		ChecksumsURL:    live.URL + "/SHA256SUMS",
	}
	dir3 := t.TempDir()
	if _, err := c.DownloadAndVerify(context.Background(), rel, dir3, nil); err == nil {
		t.Fatal("expected offline asset error")
	} else if strings.Contains(err.Error(), "ASSET_SECRET_TOKEN") {
		t.Fatalf("asset error leaked token: %v", err)
	}
	if entries, _ := os.ReadDir(dir3); len(entries) != 0 {
		t.Fatalf("staged files after offline asset: %d", len(entries))
	}
}

func TestIsVersionSkipped(t *testing.T) {
	cases := []struct {
		skipped, latest string
		want            bool
	}{
		{"", "v2.0.0", false},
		{"v2.0.0", "2.0.0", true},
		{"2.0.0", "v2.0.0", true},
		{"v2.0", "2.0.0", true},
		{"2.0.0+build.1", "v2.0.0+build.2", true},
		{"v2.0.0-rc.1", "2.0.0-rc.1", true},
		{"v2.0.0-rc.1", "2.0.0", false},
		{"v2.0.0", "v2.0.1", false},
		{"", "", false},
	}
	for _, tc := range cases {
		if got := IsVersionSkipped(tc.skipped, tc.latest); got != tc.want {
			t.Errorf("IsVersionSkipped(%q, %q) = %v, want %v", tc.skipped, tc.latest, got, tc.want)
		}
	}
}

func TestSemverAdditionalBranches(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0-beta.2", "1.0.0-beta.11", -1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0+build.1", "1.0.0+build.2", 0},
		{"v1.0", "1.0.0", 0},
		{"v1.10.0", "v1.9.9", 1},
		{"not-a-version", "v1.0.0", -1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestReleaseInfoInstallableRequiresAssetAndChecksums(t *testing.T) {
	if (&ReleaseInfo{UpdateAvailable: true, AssetURL: "https://x/a", ChecksumsURL: "https://x/SHA256SUMS"}).Installable() == false {
		t.Fatal("complete release should be installable")
	}
	if (&ReleaseInfo{UpdateAvailable: false, AssetURL: "https://x/a", ChecksumsURL: "https://x/SHA256SUMS"}).Installable() {
		t.Fatal("up-to-date release must not be installable")
	}
	if (&ReleaseInfo{UpdateAvailable: true, AssetURL: "https://x/a"}).Installable() {
		t.Fatal("missing checksums URL must not be installable")
	}
	if (*ReleaseInfo)(nil).Installable() {
		t.Fatal("nil release must not be installable")
	}
}
