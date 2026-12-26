package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
	"github.com/dracula-q/protoM-client/internal/updater"
)

func TestCLISubscriptionsLifecycle(t *testing.T) {
	_, _, _, _, user, sec := makeCanaryCredentials()
	l1 := config.Link{
		Name:          "sub-node-1",
		Server:        "198.51.100.11:443",
		Epoch:         currentEpoch(),
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: sec,
	}
	l2 := config.Link{
		Name:          "sub-node-2",
		Server:        "198.51.100.12:443",
		Epoch:         currentEpoch(),
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: sec,
	}

	payload := base64.StdEncoding.EncodeToString([]byte(l1.String() + "\n"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Profile-Title", "Test Feed")
		w.Header().Set("Subscription-Userinfo", "upload=100; download=200; total=1000; expire=1999999999")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	secStore := newTestPersistentSecretBackend()
	fetcher := subscriptions.NewFetcher(srv.Client())

	runSub := func(args ...string) (int, string, string) {
		var out, errBuf syncBuffer
		r := &appRunner{
			stdin:         strings.NewReader(""),
			stdout:        &out,
			stderr:        &errBuf,
			secretBackend: secStore,
			subFetcher:    fetcher,
		}
		code := r.run(context.Background(), args)
		return code, out.String(), errBuf.String()
	}

	// 1. Add subscription
	code, stdout, stderr := runSub("sub", "add", "--url", srv.URL, "--name", "MySub", "--auto-update", "--interval", "12", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("sub add failed (%d): %s", code, stderr)
	}
	var addOut struct {
		Subscription settings.SubscriptionMeta `json:"subscription"`
		Sync         subscriptions.SyncResult  `json:"sync"`
	}
	if err := json.Unmarshal([]byte(stdout), &addOut); err != nil {
		t.Fatalf("decode sub add output: %v (%s)", err, stdout)
	}
	if addOut.Subscription.ID == "" || !addOut.Subscription.AutoUpdate || addOut.Subscription.IntervalHours != 12 {
		t.Fatalf("unexpected subscription meta: %+v", addOut.Subscription)
	}
	if addOut.Sync.Added != 1 || addOut.Sync.Total != 1 {
		t.Fatalf("unexpected sync result: %+v", addOut.Sync)
	}

	// 2. List subscriptions
	code, stdout, stderr = runSub("sub", "list", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("sub list failed (%d): %s", code, stderr)
	}
	var listed []settings.SubscriptionMeta
	if err := json.Unmarshal([]byte(stdout), &listed); err != nil {
		t.Fatalf("decode sub list: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != addOut.Subscription.ID {
		t.Fatalf("unexpected sub list: %+v", listed)
	}

	// 3. Update feed to add second node and run `sub update --id ...`
	payload = base64.StdEncoding.EncodeToString([]byte(l1.String() + "\n" + l2.String() + "\n"))
	code, stdout, stderr = runSub("sub", "update", "--id", addOut.Subscription.ID, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("sub update failed (%d): %s", code, stderr)
	}
	var updOut struct {
		Subscription settings.SubscriptionMeta `json:"subscription"`
		Sync         subscriptions.SyncResult  `json:"sync"`
	}
	if err := json.Unmarshal([]byte(stdout), &updOut); err != nil {
		t.Fatalf("decode sub update: %v", err)
	}
	if updOut.Sync.Total != 2 || updOut.Sync.Added != 1 {
		t.Fatalf("expected 2 total / 1 added on update, got %+v", updOut.Sync)
	}

	// 4. Remove subscription with --delete-profiles
	code, stdout, stderr = runSub("sub", "remove", "--id", addOut.Subscription.ID, "--delete-profiles", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("sub remove failed (%d): %s", code, stderr)
	}
	var remOut struct {
		Removed         string `json:"removed"`
		DeletedProfiles int    `json:"deleted_profiles"`
	}
	if err := json.Unmarshal([]byte(stdout), &remOut); err != nil {
		t.Fatalf("decode sub remove: %v", err)
	}
	if remOut.Removed != addOut.Subscription.ID || remOut.DeletedProfiles != 2 {
		t.Fatalf("unexpected remove output: %+v", remOut)
	}

	// Profiles store should now be empty.
	listRes := execCLI(context.Background(), secStore, "", "profiles", "list", "--state-dir", stateDir)
	if listRes.code != 0 {
		t.Fatalf("profiles list failed: %s", listRes.stderr)
	}
	var profs []profileMetadataView
	_ = json.Unmarshal([]byte(listRes.stdout), &profs)
	if len(profs) != 0 {
		t.Fatalf("expected 0 profiles after sub remove --delete-profiles, got %d", len(profs))
	}
}

func TestCLISettingsShowSetAndMemoryOnlyDoesNotPersist(t *testing.T) {
	stateDir := t.TempDir()
	var autostartCalled bool
	var autostartVal bool

	runSettings := func(args ...string) (int, string, string) {
		var out, errBuf syncBuffer
		r := &appRunner{
			stdin:  strings.NewReader(""),
			stdout: &out,
			stderr: &errBuf,
			setAutostartFn: func(_ platform.AutostartOptions, enabled bool) error {
				autostartCalled = true
				autostartVal = enabled
				return nil
			},
		}
		code := r.run(context.Background(), args)
		return code, out.String(), errBuf.String()
	}

	// Set multiple preferences via `settings set`.
	code, stdout, stderr := runSettings(
		"settings", "set",
		"--state-dir", stateDir,
		"--autostart=true",
		"--auto-connect=true",
		"--kill-switch=true",
		"--language", "ru",
		"--split-mode", "exclude",
		"--split-domain", "example.com, *.local",
		"--split-cidr", "10.0.0.0/8,192.168.0.0/16",
	)
	if code != 0 {
		t.Fatalf("settings set failed (%d): %s", code, stderr)
	}
	if !autostartCalled || !autostartVal {
		t.Fatalf("expected setAutostartFn(true) to be called")
	}

	var got settings.Settings
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode settings set output: %v", err)
	}
	if !got.Autostart || !got.AutoConnect || !got.KillSwitch || got.Language != "ru" {
		t.Fatalf("unexpected settings after set: %+v", got)
	}
	if got.SplitTunnel.Mode != settings.SplitTunnelExclude || len(got.SplitTunnel.Domains) != 2 || len(got.SplitTunnel.CIDRs) != 2 {
		t.Fatalf("unexpected split tunnel settings: %+v", got.SplitTunnel)
	}

	// Verify `settings show` reads back persisted values.
	code, stdout, stderr = runSettings("settings", "show", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("settings show failed (%d): %s", code, stderr)
	}
	var shown settings.Settings
	if err := json.Unmarshal([]byte(stdout), &shown); err != nil {
		t.Fatalf("decode settings show: %v", err)
	}
	if shown.Language != "ru" || !shown.KillSwitch || shown.SplitTunnel.Mode != settings.SplitTunnelExclude {
		t.Fatalf("settings show mismatch: %+v", shown)
	}
	if shown.Theme != settings.ThemeDark {
		t.Fatalf("default CLI theme = %q, want %q", shown.Theme, settings.ThemeDark)
	}

	// Partial `settings set --theme light` must update theme without clobbering language/kill-switch/split-tunnel.
	code, stdout, stderr = runSettings("settings", "set", "--state-dir", stateDir, "--theme", "light")
	if code != 0 {
		t.Fatalf("settings set --theme light failed (%d): %s", code, stderr)
	}
	var afterTheme settings.Settings
	if err := json.Unmarshal([]byte(stdout), &afterTheme); err != nil {
		t.Fatalf("decode settings set --theme output: %v", err)
	}
	if afterTheme.Theme != settings.ThemeLight || afterTheme.Language != "ru" || !afterTheme.KillSwitch || afterTheme.SplitTunnel.Mode != settings.SplitTunnelExclude {
		t.Fatalf("partial --theme light clobbered settings: %+v", afterTheme)
	}

	// Invalid `--theme` value must return exit code 2 without mutating persisted ThemeLight.
	code, _, _ = runSettings("settings", "set", "--state-dir", stateDir, "--theme", "neon")
	if code != 2 {
		t.Fatalf("expected exit code 2 for invalid --theme, got %d", code)
	}
	code, stdout, _ = runSettings("settings", "show", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("settings show after invalid theme failed (%d)", code)
	}
	var afterBadTheme settings.Settings
	_ = json.Unmarshal([]byte(stdout), &afterBadTheme)
	if afterBadTheme.Theme != settings.ThemeLight {
		t.Fatalf("persisted theme mutated on invalid --theme: got %q, want %q", afterBadTheme.Theme, settings.ThemeLight)
	}

	// `--memory-only` with `--theme light` must never write settings.json on disk.
	noDiskThemeDir := filepath.Join(t.TempDir(), "mem-only-theme")
	code, stdout, stderr = runSettings("settings", "set", "--memory-only", "--state-dir", noDiskThemeDir, "--theme", "light")
	if code != 0 {
		t.Fatalf("memory-only settings set --theme failed (%d): %s", code, stderr)
	}
	if _, err := os.Stat(noDiskThemeDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory-only --theme touched disk: %v", err)
	}

	// Verify start --memory-only NEVER creates profiles.json or settings.json in a fresh dir!
	memDir := t.TempDir()
	_, _, _, _, user, sec := makeCanaryCredentials()
	link := config.Link{
		Name:          "mem-node",
		Server:        "127.0.0.1:443",
		Epoch:         currentEpoch(),
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: sec,
	}
	cfgJSON := fmt.Sprintf(`{"socks5":"127.0.0.1:0","links":[%q]}`, link.String())
	ctlSock := filepath.Join(t.TempDir(), "mem.sock")
	ready := make(chan string, 1)
	var sOut, sErr syncBuffer
	sCtx, sCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer sCancel()

	sr := &appRunner{
		stdin:      strings.NewReader(cfgJSON),
		stdout:     &sOut,
		stderr:     &sErr,
		onIPCReady: func(ep string) { ready <- ep },
	}
	sDone := make(chan int, 1)
	go func() {
		sDone <- sr.run(sCtx, []string{
			"start",
			"--memory-only",
			"--state-dir", memDir,
			"--mode", "local",
			"--split-mode", "exclude",
			"--split-domain", "direct.example.com",
			"--split-cidr", "10.0.0.0/8",
			"--ipc-path", ctlSock,
		})
	}()

	select {
	case <-ready:
	case c := <-sDone:
		t.Fatalf("start --memory-only exited prematurely (%d): %s", c, sErr.String())
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for start --memory-only")
	}
	_ = execCLI(context.Background(), nil, "", "stop", "--ipc-path", ctlSock)
	if c := <-sDone; c != 0 {
		t.Fatalf("start --memory-only exit = %d, want 0 (stderr=%s)", c, sErr.String())
	}

	if _, err := os.Stat(filepath.Join(memDir, "profiles.json")); !os.IsNotExist(err) {
		t.Fatalf("memory-only start created profiles.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(memDir, "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("memory-only start created settings.json: %v", err)
	}
}

func TestCLIUpdateCheckAndApply(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho protoM-v2\n")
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
				"tag_name": "v2.5.0",
				"body":     "Bug fixes",
				"html_url": srv.URL + "/html",
				"assets": []map[string]any{
					{
						"name":                 assetName,
						"browser_download_url": srv.URL + "/bin/" + assetName,
						"size":                 len(newBin),
					},
					{
						"name":                 "SHA256SUMS",
						"browser_download_url": srv.URL + "/SHA256SUMS",
						"size":                 128,
					},
				},
			})
		case "/bin/" + assetName:
			_, _ = w.Write(newBin)
		case "/SHA256SUMS":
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

	runUpd := func(args ...string) (int, string, string) {
		var out, errBuf syncBuffer
		r := &appRunner{
			stdin:          strings.NewReader(""),
			stdout:         &out,
			stderr:         &errBuf,
			updateChecker:  checker,
			currentVersion: "v1.0.0",
			executablePath: fakeExe,
		}
		code := r.run(context.Background(), args)
		return code, out.String(), errBuf.String()
	}

	// 1. update check
	code, stdout, stderr := runUpd("update", "check", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("update check failed (%d): %s", code, stderr)
	}
	var info updater.ReleaseInfo
	if err := json.Unmarshal([]byte(stdout), &info); err != nil {
		t.Fatalf("decode update check: %v", err)
	}
	if !info.UpdateAvailable || info.Version != "v2.5.0" {
		t.Fatalf("unexpected release info: %+v", info)
	}

	// 2. update apply
	code, stdout, stderr = runUpd("update", "apply", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("update apply failed (%d): %s", code, stderr)
	}
	gotBin, err := os.ReadFile(fakeExe)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBin) != string(newBin) {
		t.Fatalf("executable not replaced: got %q, want %q", gotBin, newBin)
	}
	oldBackup, err := os.ReadFile(fakeExe + ".old")
	if err != nil || string(oldBackup) != "old-binary" {
		t.Fatalf("expected .old backup with 'old-binary', got %q (err=%v)", oldBackup, err)
	}
}

func TestCLISubAndSettingsRedactSubscriptionURLSecrets(t *testing.T) {
	_, _, _, _, user, sec := makeCanaryCredentials()
	l1 := config.Link{
		Name:          "redact-node",
		Server:        "198.51.100.33:443",
		Epoch:         currentEpoch(),
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: sec,
	}
	payload := base64.StdEncoding.EncodeToString([]byte(l1.String() + "\n"))
	const (
		secretPass  = "SuperSecretSubPass987"
		secretPath  = "demoPrivatePath82"
		secretToken = "UltraSecretSubToken123456"
		secretCode  = "demoPrivateCode53"
	)
	var sawToken bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sub/"+secretPath && r.URL.Query().Get("token") == secretToken && r.URL.Query().Get("code") == secretCode {
			sawToken = true
		}
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	secretURL := strings.Replace(srv.URL, "http://", "http://alice:"+secretPass+"@", 1) + "/sub/" + secretPath + "?token=" + secretToken + "&code=" + secretCode
	stateDir := t.TempDir()
	secStore := newTestPersistentSecretBackend()
	fetcher := subscriptions.NewFetcher(srv.Client())

	runCLI := func(args ...string) (int, string, string) {
		var out, errBuf syncBuffer
		r := &appRunner{
			stdin:         strings.NewReader(""),
			stdout:        &out,
			stderr:        &errBuf,
			secretBackend: secStore,
			subFetcher:    fetcher,
		}
		code := r.run(context.Background(), args)
		return code, out.String(), errBuf.String()
	}

	assertNoSecret := func(cmd, stdout, stderr string) {
		t.Helper()
		for _, secret := range []string{secretPass, secretPath, secretToken, secretCode} {
			if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
				t.Fatalf("%s leaked subscription URL secret %q (stdout=%s stderr=%s)", cmd, secret, stdout, stderr)
			}
		}
	}

	// sub add
	code, stdout, stderr := runCLI("sub", "add", "--url", secretURL, "--name", "SecretFeed", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("sub add failed (%d): %s", code, stderr)
	}
	assertNoSecret("sub add", stdout, stderr)
	var addOut struct {
		Subscription settings.SubscriptionMeta `json:"subscription"`
	}
	if err := json.Unmarshal([]byte(stdout), &addOut); err != nil {
		t.Fatal(err)
	}

	// sub list
	code, stdout, stderr = runCLI("sub", "list", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("sub list failed (%d): %s", code, stderr)
	}
	assertNoSecret("sub list", stdout, stderr)

	// sub update --id (verifies real unredacted URL remained stored on disk and fetched with token)
	sawToken = false
	code, stdout, stderr = runCLI("sub", "update", "--id", addOut.Subscription.ID, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("sub update --id failed (%d): %s", code, stderr)
	}
	if !sawToken {
		t.Fatalf("expected sub update to fetch using unredacted stored URL token")
	}
	assertNoSecret("sub update --id", stdout, stderr)

	// sub update (all)
	code, stdout, stderr = runCLI("sub", "update", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("sub update all failed (%d): %s", code, stderr)
	}
	assertNoSecret("sub update all", stdout, stderr)

	// settings show
	code, stdout, stderr = runCLI("settings", "show", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("settings show failed (%d): %s", code, stderr)
	}
	assertNoSecret("settings show", stdout, stderr)

	// settings set
	code, stdout, stderr = runCLI("settings", "set", "--language", "en", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("settings set failed (%d): %s", code, stderr)
	}
	assertNoSecret("settings set", stdout, stderr)
}

func TestCLIAutostartPrefersSiblingGUIOrPassesStartArg(t *testing.T) {
	binDir := t.TempDir()
	desktopName := "protom-desktop"
	guiName := "protom-gui"
	if runtime.GOOS == "windows" {
		desktopName += ".exe"
		guiName += ".exe"
	}
	fakeDesktop := filepath.Join(binDir, desktopName)
	if err := os.WriteFile(fakeDesktop, []byte("desktop"), 0o755); err != nil {
		t.Fatal(err)
	}

	var gotOpts platform.AutostartOptions
	runSet := func() int {
		var out, errBuf syncBuffer
		r := &appRunner{
			stdin:          strings.NewReader(""),
			stdout:         &out,
			stderr:         &errBuf,
			executablePath: fakeDesktop,
			setAutostartFn: func(opts platform.AutostartOptions, _ bool) error {
				gotOpts = opts
				return nil
			},
		}
		return r.run(context.Background(), []string{"settings", "set", "--memory-only", "--autostart=true"})
	}

	// 1. Without sibling protom-gui, must invoke protom-desktop with ["start"] (never empty args).
	if code := runSet(); code != 0 {
		t.Fatalf("settings set --autostart=true (CLI fallback) failed: %d", code)
	}
	if gotOpts.ExecPath != fakeDesktop || !slices.Equal(gotOpts.Args, []string{"start"}) {
		t.Fatalf("CLI autostart target = (%q, %v), want (%q, [start])", gotOpts.ExecPath, gotOpts.Args, fakeDesktop)
	}

	// 2. With sibling protom-gui present, must prefer protom-gui with ["-minimized"].
	fakeGUI := filepath.Join(binDir, guiName)
	if err := os.WriteFile(fakeGUI, []byte("gui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := runSet(); code != 0 {
		t.Fatalf("settings set --autostart=true (sibling GUI) failed: %d", code)
	}
	if gotOpts.ExecPath != fakeGUI || !slices.Equal(gotOpts.Args, []string{"-minimized"}) {
		t.Fatalf("GUI autostart target = (%q, %v), want (%q, [-minimized])", gotOpts.ExecPath, gotOpts.Args, fakeGUI)
	}
}

func TestCLIDeadResolvGuardRemoved(t *testing.T) {
	var out, errBuf syncBuffer
	r := &appRunner{
		stdin:  strings.NewReader(""),
		stdout: &out,
		stderr: &errBuf,
	}
	if code := r.run(context.Background(), []string{"_resolv-guard"}); code != 2 {
		t.Fatalf("expected _resolv-guard subcommand to be rejected with exit 2, got %d (stderr=%s)", code, errBuf.String())
	}
}

func TestCLIRootProcessNeverRecoversKillSwitchFromUserStateDir(t *testing.T) {
	origRootDir := defaultRootKillSwitchStateDir
	origRecover := recoverKillSwitchFn
	t.Cleanup(func() {
		defaultRootKillSwitchStateDir = origRootDir
		recoverKillSwitchFn = origRecover
	})

	userDir := t.TempDir()
	rootDir := "/run/protom"
	var recovered []string
	recoverKillSwitchFn = func(dir string) error {
		recovered = append(recovered, dir)
		return nil
	}

	// When running as root, user stateDir must NEVER be recovered or selected.
	defaultRootKillSwitchStateDir = func() string { return rootDir }
	recoverKillSwitchForStateDir(userDir, false)
	recoverKillSwitchForStateDir(userDir, true)
	if !slices.Equal(recovered, []string{rootDir, rootDir}) {
		t.Fatalf("root recovery dirs = %v, want [%s %s]", recovered, rootDir, rootDir)
	}
	if got := effectiveKillSwitchStateDir(userDir, false); got != rootDir {
		t.Fatalf("effectiveKillSwitchStateDir as root = %q, want %q", got, rootDir)
	}

	// When running as non-root, user stateDir is used unless memoryOnly is true.
	recovered = nil
	defaultRootKillSwitchStateDir = func() string { return "" }
	recoverKillSwitchForStateDir(userDir, false)
	recoverKillSwitchForStateDir(userDir, true)
	if !slices.Equal(recovered, []string{userDir}) {
		t.Fatalf("non-root recovery dirs = %v, want [%s]", recovered, userDir)
	}
	if got := effectiveKillSwitchStateDir(userDir, false); got != userDir {
		t.Fatalf("effectiveKillSwitchStateDir as non-root = %q, want %q", got, userDir)
	}
}

func TestCLISettingsMirrorFlagAndRoutingCompilerParity(t *testing.T) {
	stateDir := t.TempDir()
	runCLI := func(args ...string) (int, string, string) {
		var out, errBuf syncBuffer
		r := &appRunner{
			stdin:  strings.NewReader(""),
			stdout: &out,
			stderr: &errBuf,
		}
		code := r.run(context.Background(), args)
		return code, out.String(), errBuf.String()
	}

	// 1. Set --mirror jsdelivr_fastly and verify persisted settings show.
	code, out, errOut := runCLI("settings", "set", "--state-dir", stateDir, "--mirror", "jsdelivr_fastly")
	if code != 0 {
		t.Fatalf("settings set --mirror jsdelivr_fastly failed (code=%d): %s", code, errOut)
	}
	var got settings.Settings
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal settings set output: %v (%s)", err, out)
	}
	if got.RuleSetMirror != settings.RuleSetMirrorJSDelivrFastly {
		t.Fatalf("RuleSetMirror = %q, want %q", got.RuleSetMirror, settings.RuleSetMirrorJSDelivrFastly)
	}

	// 2. Invalid --mirror returns exit 2 and leaves persisted value intact.
	code, _, _ = runCLI("settings", "set", "--state-dir", stateDir, "--mirror", "invalid-mirror")
	if code != 2 {
		t.Fatalf("invalid --mirror exit code = %d, want 2", code)
	}
	code, out, errOut = runCLI("settings", "show", "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("settings show failed: %s", errOut)
	}
	var shown settings.Settings
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("unmarshal settings show: %v", err)
	}
	if shown.RuleSetMirror != settings.RuleSetMirrorJSDelivrFastly {
		t.Fatalf("persisted RuleSetMirror after invalid set = %q, want %q", shown.RuleSetMirror, settings.RuleSetMirrorJSDelivrFastly)
	}

	// 3. CLI buildDesktopRoutingConfig Bug 1 & Bug 2 parity:
	//    - bypass.example in split-tunnel exclude -> Direct
	//    - disabled builtin-bypass-iran attached to profile -> example.ir MUST remain Proxy!
	//    - enabled builtin-bypass-iran -> example.ir routes Direct!
	sets := profiles.BuiltinRuleSetTemplates()
	meta := profiles.ProfileMeta{
		ID:          "p-cli",
		Name:        "CLI Profile",
		ServerCount: 1,
		ServerNames: []string{"Warsaw"},
		RuleSetIDs:  []string{profiles.BuiltinRuleSetBypassLANID, profiles.BuiltinRuleSetBypassIranID},
	}
	splitCfg := core.SplitTunnelConfig{
		Mode:    core.SplitTunnelExclude,
		Domains: []string{"bypass.example"},
	}
	rc := buildDesktopRoutingConfig(meta, sets, splitCfg)
	if rc == nil {
		t.Fatal("expected non-nil core.RoutingConfig")
	}
	if dec, err := core.EvaluateRoute(*rc, core.RouteTarget{Network: "tcp", Host: "bypass.example"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("CLI Bug 1 parity failed: bypass.example -> (%+v, %v), want direct", dec, err)
	}
	if dec, err := core.EvaluateRoute(*rc, core.RouteTarget{Network: "tcp", Host: "example.ir"}); err != nil || dec.Action != core.RouteActionProxy {
		t.Fatalf("CLI Bug 2 parity failed: disabled Bypass Iran routed example.ir -> (%+v, %v), want proxy", dec, err)
	}

	for i := range sets {
		if sets[i].ID == profiles.BuiltinRuleSetBypassIranID {
			sets[i].Enabled = true
		}
	}
	rcEnabled := buildDesktopRoutingConfig(meta, sets, splitCfg)
	if dec, err := core.EvaluateRoute(*rcEnabled, core.RouteTarget{Network: "tcp", Host: "example.ir"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("CLI enabled Bypass Iran routed example.ir -> (%+v, %v), want direct", dec, err)
	}
}
