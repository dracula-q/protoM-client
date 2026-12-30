package mobile

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/internal/settings"
)

func TestSettingsPersistenceAndMemoryOnlyMode(t *testing.T) {
	// 1. Memory-only controller must never write settings.json to disk.
	memDir := t.TempDir()
	memCtrl, err := NewController(memDir, nil, &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController(mem): %v", err)
	}
	if err := memCtrl.UpdateSettingsJSON(`{"language":"ru","autostart":true,"auto_connect":true,"kill_switch":true}`); err != nil {
		t.Fatalf("UpdateSettingsJSON(mem): %v", err)
	}
	if _, err := os.Stat(filepath.Join(memDir, settings.FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no settings.json in memory-only mode, stat err=%v", err)
	}
	// RebindSecrets to persistent storage migrates in-memory settings cleanly.
	if err := memCtrl.SetSplitTunnelJSON(`{"mode":"disabled","domain_mode":"include"}`); err != nil {
		t.Fatal(err)
	}
	if err := memCtrl.RebindSecrets(newMemSecretBridge(true)); err != nil {
		t.Fatalf("RebindSecrets: %v", err)
	}
	var migrated settings.Settings
	if err := json.Unmarshal([]byte(memCtrl.GetSettingsJSON()), &migrated); err != nil {
		t.Fatalf("GetSettingsJSON after rebind: %v", err)
	}
	if migrated.Language != "ru" || !migrated.Autostart || !migrated.AutoConnect || !migrated.KillSwitch {
		t.Fatalf("migrated settings mismatch: %+v", migrated)
	}
	if migrated.SplitTunnel.Mode != "disabled" || migrated.SplitTunnel.DomainMode != "include" {
		t.Fatalf("empty explicit domain allowlist lost on rebind: %+v", migrated.SplitTunnel)
	}
	_ = memCtrl.Close()

	// 2. Persistent controller saves & reloads across restarts, rejecting invalid fields.
	dir := t.TempDir()
	secrets := newMemSecretBridge(true)
	ctrl, err := NewController(dir, secrets, &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}

	if err := ctrl.SetSelectedProfile("prof-123"); err != nil {
		t.Fatalf("SetSelectedProfile: %v", err)
	}
	if err := ctrl.UpdateSettingsJSON(`{
		"autostart": true,
		"auto_connect": true,
		"kill_switch": true,
		"language": "ru",
		"auto_update_check": false,
		"skipped_version": "1.2.3",
		"update_repo": "example/protom"
	}`); err != nil {
		t.Fatalf("UpdateSettingsJSON: %v", err)
	}

	// Invalid language must be rejected and leave persisted state intact.
	if err := ctrl.UpdateSettingsJSON(`{"language":"klingon"}`); err == nil {
		t.Fatal("expected error for invalid language")
	}

	_ = ctrl.Close()

	// Reopen controller on same directory and verify every persisted field.
	ctrl2, err := NewController(dir, secrets, &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("reopen NewController: %v", err)
	}
	defer ctrl2.Close()

	var loaded settings.Settings
	if err := json.Unmarshal([]byte(ctrl2.GetSettingsJSON()), &loaded); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if loaded.SelectedProfileID != "prof-123" ||
		!loaded.Autostart ||
		!loaded.AutoConnect ||
		!loaded.KillSwitch ||
		loaded.Language != "ru" ||
		loaded.AutoUpdateCheck ||
		loaded.SkippedVersion != "1.2.3" ||
		loaded.UpdateRepo != "example/protom" {
		t.Fatalf("reopened settings mismatch: %+v", loaded)
	}
}

func TestSplitTunnelValidationAndStartVPNWiring(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := NewController(dir, newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	// Invalid CIDR must be rejected.
	if err := ctrl.SetSplitTunnelJSON(`{"mode":"exclude","cidrs":["not-a-cidr"]}`); err == nil {
		t.Fatal("expected invalid CIDR error")
	}
	// Invalid mode must be rejected.
	if err := ctrl.SetSplitTunnelJSON(`{"mode":"teleport"}`); err == nil {
		t.Fatal("expected invalid mode error")
	}

	// Valid exclude rule with alias ("bypass" -> "exclude") and duplicate trimming.
	if err := ctrl.SetSplitTunnelJSON(`{
		"mode": "bypass",
		"domains": ["local.test", " *.corp.internal ", "local.test"],
		"cidrs": ["10.0.0.0/8", "192.168.0.0/16"],
		"apps": ["com.example.bank", "com.example.bank"]
	}`); err != nil {
		t.Fatalf("SetSplitTunnelJSON: %v", err)
	}

	var got settings.Settings
	if err := json.Unmarshal([]byte(ctrl.GetSettingsJSON()), &got); err != nil {
		t.Fatalf("GetSettingsJSON: %v", err)
	}
	if got.SplitTunnel.Mode != settings.SplitTunnelExclude {
		t.Fatalf("expected normalized mode exclude, got %q", got.SplitTunnel.Mode)
	}
	if len(got.SplitTunnel.Domains) != 2 || len(got.SplitTunnel.CIDRs) != 2 || len(got.SplitTunnel.Apps) != 1 {
		t.Fatalf("unexpected cleaned split tunnel rules: %+v", got.SplitTunnel)
	}

	// StartVPN with split tunnel enabled + HijackDNS active must start & stop cleanly.
	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "split-node")
	var imp importResult
	_ = json.Unmarshal([]byte(ctrl.ImportProfile("Split", []byte(link))), &imp)
	if !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed: %+v", imp)
	}

	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN with split tunnel failed: %v", err)
	}
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestKillSwitchEngagesOnFatalErrorAndDisengagesCleanly(t *testing.T) {
	ksEventCh := make(chan mobileEvent, 8)
	listener := &callbackListener{
		fn: func(eventJSON string) {
			var ev mobileEvent
			if err := json.Unmarshal([]byte(eventJSON), &ev); err == nil {
				if ev.State == "failed" && ev.KillSwitchActive {
					select {
					case ksEventCh <- ev:
					default:
					}
				}
			}
		},
	}

	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, listener)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	if err := ctrl.SetKillSwitch(true); err != nil {
		t.Fatalf("SetKillSwitch(true): %v", err)
	}

	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "ks-node")
	var imp importResult
	_ = json.Unmarshal([]byte(ctrl.ImportProfile("KS", []byte(link))), &imp)

	rfd, wfd := makePipeFD(t)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		closeFD(wfd)
		t.Fatalf("StartVPN: %v", err)
	}

	// Trigger fatal TUN EOF -> Kill Switch must engage immediately.
	_ = closeFD(wfd)

	select {
	case ev := <-ksEventCh:
		if !ev.KillSwitchActive || ev.State != "failed" {
			t.Fatalf("expected failed event with kill_switch_active=true, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for kill-switch event; snap=%s", ctrl.SnapshotJSON())
	}

	var snap mobileSnapshot
	_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &snap)
	if !snap.KillSwitchActive {
		t.Fatalf("expected SnapshotJSON kill_switch_active=true, got %+v", snap)
	}

	// Manual DisengageKillSwitch clears active kill-switch state.
	if err := ctrl.DisengageKillSwitch(); err != nil {
		t.Fatalf("DisengageKillSwitch: %v", err)
	}
	_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &snap)
	if snap.KillSwitchActive {
		t.Fatalf("expected kill_switch_active=false after disengage, got %+v", snap)
	}

	// Re-trigger fatal error and verify SetKillSwitch(false) also disengages it.
	rfd2, wfd2 := makePipeFD(t)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd2), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		closeFD(wfd2)
		t.Fatalf("second StartVPN: %v", err)
	}
	_ = closeFD(wfd2)
	select {
	case <-ksEventCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for second kill-switch event")
	}

	if err := ctrl.SetKillSwitch(false); err != nil {
		t.Fatalf("SetKillSwitch(false): %v", err)
	}
	_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &snap)
	if snap.KillSwitchActive {
		t.Fatalf("expected kill_switch_active=false after SetKillSwitch(false)")
	}
}

func TestSubscriptionsLifecycleAndRedaction(t *testing.T) {
	link1, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "nl-1")
	link2, _, _, _ := makeTestLink(t, "127.0.0.1:4434", "de-2")

	var serveV2 atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Profile-Title", "TestProvider")
		w.Header().Set("Subscription-Userinfo", "upload=1024; download=2048; total=10000; expire=1900000000")
		payload := link1 + "\n"
		if serveV2.Load() {
			payload += link2 + "\n"
		}
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(payload))))
	}))
	defer srv.Close()

	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()
	if err := ctrl.setHTTPClientForTest(srv.Client()); err != nil {
		t.Fatalf("setHTTPClientForTest: %v", err)
	}

	// Disallowed URL scheme must fail without adding anything.
	badResRaw := ctrl.AddSubscriptionJSON("Bad", "file:///etc/passwd", true, 12)
	var badRes subscriptionOpResult
	_ = json.Unmarshal([]byte(badResRaw), &badRes)
	if badRes.OK {
		t.Fatalf("expected file:// subscription to fail: %s", badResRaw)
	}
	if ctrl.ListSubscriptionsJSON() != "[]" {
		t.Fatalf("expected empty subscriptions after rejected URL, got %s", ctrl.ListSubscriptionsJSON())
	}

	// Valid subscription add & immediate sync.
	addRaw := ctrl.AddSubscriptionJSON("", srv.URL+"/sub", true, 12)
	var addRes subscriptionOpResult
	if err := json.Unmarshal([]byte(addRaw), &addRes); err != nil || !addRes.OK || addRes.Subscription == nil || addRes.Sync == nil {
		t.Fatalf("AddSubscriptionJSON failed: %s (err=%v)", addRaw, err)
	}
	if addRes.Subscription.Name != "TestProvider" {
		t.Fatalf("expected title from header, got %q", addRes.Subscription.Name)
	}
	if addRes.Subscription.Upload != 1024 || addRes.Subscription.Download != 2048 || addRes.Subscription.Total != 10000 {
		t.Fatalf("unexpected userinfo: %+v", addRes.Subscription)
	}
	if addRes.Sync.Added != 1 || addRes.Sync.Total != 1 {
		t.Fatalf("unexpected sync summary: %+v", addRes.Sync)
	}

	// Verify profile carries subscription_id.
	var profilesList []profileItem
	_ = json.Unmarshal([]byte(ctrl.ListProfiles()), &profilesList)
	if len(profilesList) != 1 || profilesList[0].SubscriptionID != addRes.Subscription.ID {
		t.Fatalf("expected 1 profile linked to sub %s, got %+v", addRes.Subscription.ID, profilesList)
	}

	// Update subscription with a second server added to the feed.
	serveV2.Store(true)
	updRaw := ctrl.UpdateSubscriptionJSON(addRes.Subscription.ID)
	var updRes subscriptionOpResult
	if err := json.Unmarshal([]byte(updRaw), &updRes); err != nil || !updRes.OK || updRes.Sync == nil {
		t.Fatalf("UpdateSubscriptionJSON failed: %s", updRaw)
	}
	if updRes.Sync.Added != 1 || updRes.Sync.Updated != 1 || updRes.Sync.Total != 2 {
		t.Fatalf("expected 1 added + 1 updated, got %+v", updRes.Sync)
	}

	// UpdateAllSubscriptionsJSON succeeds.
	allRaw := ctrl.UpdateAllSubscriptionsJSON()
	var allRes subscriptionOpResult
	if err := json.Unmarshal([]byte(allRaw), &allRes); err != nil || !allRes.OK {
		t.Fatalf("UpdateAllSubscriptionsJSON failed: %s", allRaw)
	}

	// Failing subscription URL with secret token in query must redact token in error.
	secretTok := "SuperSecretSubToken_88123"
	failRaw := ctrl.AddSubscriptionJSON("FailSub", srv.URL+"/fail?token="+secretTok, false, 24)
	if strings.Contains(failRaw, secretTok) {
		t.Fatalf("SECURITY LEAK: subscription token leaked in response: %s", failRaw)
	}
	var failRes subscriptionOpResult
	_ = json.Unmarshal([]byte(failRaw), &failRes)
	if failRes.OK || failRes.Subscription == nil {
		t.Fatalf("expected failed add with saved error meta, got: %s", failRaw)
	}
	if err := ctrl.RemoveSubscription(failRes.Subscription.ID, true); err != nil {
		t.Fatalf("RemoveSubscription(fail): %v", err)
	}

	// RemoveSubscription(deleteProfiles=true) removes both subscription & its profiles.
	if err := ctrl.RemoveSubscription(addRes.Subscription.ID, true); err != nil {
		t.Fatalf("RemoveSubscription: %v", err)
	}
	if ctrl.ListSubscriptionsJSON() != "[]" {
		t.Fatalf("expected empty subscriptions after remove, got %s", ctrl.ListSubscriptionsJSON())
	}
	if ctrl.ListProfiles() != "[]" {
		t.Fatalf("expected empty profiles after RemoveSubscription(deleteProfiles=true), got %s", ctrl.ListProfiles())
	}
}

func TestSubscriptionRegistrationReceiptSurvivesSchedulerFailure(t *testing.T) {
	ctrl := newTestController(t)
	// Close the synthetic scheduler before registration: TriggerNow must return
	// without loading the entry or making a request. The store write still succeeds.
	if err := ctrl.scheduler.Close(); err != nil {
		t.Fatal(err)
	}
	var result subscriptionOpResult
	if err := json.Unmarshal([]byte(ctrl.AddSubscriptionJSON("Fixture", "https://example.test/receipt", false, 24)), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Subscription == nil || result.Subscription.ID == "" || result.Error == "" {
		t.Fatalf("expected a registered identity and failed initial sync: %+v", result)
	}
	var stored []settings.SubscriptionMeta
	if err := json.Unmarshal([]byte(ctrl.ListSubscriptionsJSON()), &stored); err != nil || len(stored) != 1 || stored[0].ID != result.Subscription.ID {
		t.Fatalf("registration receipt disagrees with store: %+v; %v", stored, err)
	}
}

func TestUpdaterCheckAndStrictSHA256Download(t *testing.T) {
	apkBytes := []byte("PK\x03\x04fake-android-arm64-apk-payload")
	goodSum := sha256.Sum256(apkBytes)
	goodHex := hex.EncodeToString(goodSum[:])

	var serveBadChecksum atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{
				"tag_name": "v2.1.0",
				"body": "Android release notes",
				"html_url": "%s/releases/v2.1.0",
				"assets": [
					{"name": "protom-android-arm64-release-unsigned.apk", "browser_download_url": "%s/protom-android-arm64-release-unsigned.apk", "size": %d},
					{"name": "protom-android-arm64-release.apk", "browser_download_url": "%s/protom-android-arm64-release.apk", "size": %d},
					{"name": "protom-android-arm64.aar", "browser_download_url": "%s/protom-android-arm64.aar", "size": 64},
					{"name": "protom-client-android-arm64.zip", "browser_download_url": "%s/protom-client-android-arm64.zip", "size": 100},
					{"name": "protom-linux-amd64.tar.gz", "browser_download_url": "%s/linux.tar.gz", "size": 100},
					{"name": "SHA256SUMS", "browser_download_url": "%s/SHA256SUMS", "size": 128}
				]
			}`, srv.URL, srv.URL, len(apkBytes), srv.URL, len(apkBytes), srv.URL, srv.URL, srv.URL, srv.URL)
		case "/protom-android-arm64-release.apk":
			_, _ = w.Write(apkBytes)
		case "/SHA256SUMS":
			sum := goodHex
			if serveBadChecksum.Load() {
				sum = strings.Repeat("0", 64)
			}
			fmt.Fprintf(w, "%s  protom-android-arm64-release.apk\n", sum)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()
	if err := ctrl.setHTTPClientForTest(srv.Client()); err != nil {
		t.Fatalf("setHTTPClientForTest: %v", err)
	}

	patch := fmt.Sprintf(`{"update_endpoint":%q}`, srv.URL+"/manifest")
	if err := ctrl.UpdateSettingsJSON(patch); err != nil {
		t.Fatalf("UpdateSettingsJSON: %v", err)
	}

	chkRaw := ctrl.CheckForUpdateJSON("1.0.0")
	var chk updateCheckResult
	if err := json.Unmarshal([]byte(chkRaw), &chk); err != nil || !chk.OK || chk.Release == nil {
		t.Fatalf("CheckForUpdateJSON failed: %s", chkRaw)
	}
	if !chk.Release.UpdateAvailable || chk.Release.Version != "v2.1.0" || chk.Release.AssetName != "protom-android-arm64-release.apk" {
		t.Fatalf("unexpected release info: %+v", chk.Release)
	}

	// Valid SHA-256 download succeeds.
	destDir := t.TempDir()
	relBytes, _ := json.Marshal(chk.Release)
	dlRaw := ctrl.DownloadUpdateJSON(string(relBytes), destDir)
	var dl updateDownloadResult
	if err := json.Unmarshal([]byte(dlRaw), &dl); err != nil || !dl.OK || dl.Path == "" {
		t.Fatalf("DownloadUpdateJSON failed: %s", dlRaw)
	}
	gotBytes, err := os.ReadFile(dl.Path)
	if err != nil || string(gotBytes) != string(apkBytes) {
		t.Fatalf("downloaded APK content mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// Tampered/mismatched SHA-256 MUST fail.
	serveBadChecksum.Store(true)
	badRaw := ctrl.DownloadUpdateJSON(string(relBytes), t.TempDir())
	var badDL updateDownloadResult
	_ = json.Unmarshal([]byte(badRaw), &badDL)
	if badDL.OK || !strings.Contains(strings.ToLower(badDL.Error), "checksum") {
		t.Fatalf("expected checksum mismatch failure, got: %s", badRaw)
	}
}

func TestUpdaterCheckErrorsReturnNoReleaseWithoutTokens(t *testing.T) {
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	// 404 (e.g. private repo before release is public) returns no release and
	// does not leak endpoint query credentials.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if err := ctrl.setHTTPClientForTest(srv.Client()); err != nil {
		t.Fatalf("setHTTPClientForTest: %v", err)
	}
	if err := ctrl.UpdateSettingsJSON(fmt.Sprintf(`{"update_endpoint":%q}`, srv.URL+"/releases/latest?token=PRIVATE_SECRET")); err != nil {
		t.Fatalf("UpdateSettingsJSON: %v", err)
	}
	raw := ctrl.CheckForUpdateJSON("1.0.42")
	var chk updateCheckResult
	if err := json.Unmarshal([]byte(raw), &chk); err != nil {
		t.Fatalf("decode 404 check: %v (%s)", err, raw)
	}
	if chk.OK || chk.Release != nil || chk.Error == "" {
		t.Fatalf("404 must return ok=false without release: %s", raw)
	}
	if strings.Contains(raw, "PRIVATE_SECRET") {
		t.Fatalf("404 response leaked endpoint token: %s", raw)
	}

	// Offline endpoint returns a sanitized error and no fake release.
	closed := httptest.NewServer(http.NotFoundHandler())
	offlineURL := closed.URL + "/releases/latest?token=OFFLINE_SECRET"
	closed.Close()
	if err := ctrl.UpdateSettingsJSON(fmt.Sprintf(`{"update_endpoint":%q}`, offlineURL)); err != nil {
		t.Fatalf("UpdateSettingsJSON offline: %v", err)
	}
	raw = ctrl.CheckForUpdateJSON("1.0.42")
	chk = updateCheckResult{}
	if err := json.Unmarshal([]byte(raw), &chk); err != nil {
		t.Fatalf("decode offline check: %v (%s)", err, raw)
	}
	if chk.OK || chk.Release != nil || chk.Error == "" {
		t.Fatalf("offline must return ok=false without release: %s", raw)
	}
	if strings.Contains(raw, "OFFLINE_SECRET") {
		t.Fatalf("offline response leaked endpoint token: %s", raw)
	}
}

func TestNotifyPowerResumeResetsSocketsAndEmitsNotice(t *testing.T) {
	noticeCh := make(chan string, 8)
	listener := &callbackListener{
		fn: func(eventJSON string) {
			var ev mobileEvent
			if err := json.Unmarshal([]byte(eventJSON), &ev); err == nil && ev.Notice != "" {
				select {
				case noticeCh <- ev.Notice:
				default:
				}
			}
		},
	}

	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, listener)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	// Safe no-op while idle.
	ctrl.NotifyPowerResume()
	if ctrl.powerResumeCount != 0 {
		t.Fatalf("expected 0 power resumes while idle, got %d", ctrl.powerResumeCount)
	}

	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "power-node")
	var imp importResult
	_ = json.Unmarshal([]byte(ctrl.ImportProfile("Power", []byte(link))), &imp)

	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}

	c1, c2 := net.Pipe()
	defer c2.Close()
	ctrl.mu.Lock()
	ctrl.powerMinInterval = 150 * time.Millisecond
	tracked := ctrl.activeTracker.trackTCP(c1)
	ctrl.mu.Unlock()
	defer tracked.Close()

	// Burst of calls should be debounced to 1 reset.
	ctrl.NotifyPowerResume()
	ctrl.NotifyPowerResume()
	ctrl.NotifyPowerResume()

	ctrl.mu.Lock()
	cnt := ctrl.powerResumeCount
	ctrl.mu.Unlock()
	if cnt != 1 {
		t.Fatalf("expected debounced powerResumeCount=1, got %d", cnt)
	}
	if _, err := c2.Write([]byte("ping")); err == nil {
		t.Fatal("expected tracked socket closed by NotifyPowerResume")
	}

	select {
	case notice := <-noticeCh:
		if !strings.Contains(strings.ToLower(notice), "reset") {
			t.Fatalf("unexpected power resume notice: %q", notice)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnNetworkOrPowerChange notice event")
	}

	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestMobileTrafficHistoryLogsAndBundleExport(t *testing.T) {
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	link, uidHex, pskHex, secretHex := makeTestLink(t, "198.51.100.55:4433", "telemetry-node")
	var imp importResult
	if err := json.Unmarshal([]byte(ctrl.ImportProfile("Telemetry", []byte(link))), &imp); err != nil || !imp.OK {
		t.Fatalf("ImportProfile failed: err=%v imp=%+v", err, imp)
	}

	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}

	// Wait at least 1.2s so the 1s sampler records a second sample alongside the initial anchor.
	deadline := time.Now().Add(2500 * time.Millisecond)
	var samples []mobileTrafficSample
	for time.Now().Before(deadline) {
		raw := ctrl.GetTrafficHistoryJSON()
		_ = json.Unmarshal([]byte(raw), &samples)
		if len(samples) >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(samples) < 2 {
		t.Fatalf("expected >= 2 traffic history samples while running, got %d (%+v)", len(samples), samples)
	}
	if samples[0].TimestampMs <= 0 || samples[1].TimestampMs < samples[0].TimestampMs {
		t.Fatalf("unexpected sample timestamps: %+v", samples)
	}

	// Verify filtered logs capture session startup and never leak secrets.
	var logs []mobileLogEntry
	if err := json.Unmarshal([]byte(ctrl.GetLogsJSON("info", "Telemetry")), &logs); err != nil {
		t.Fatalf("unmarshal logs: %v", err)
	}
	if len(logs) == 0 {
		t.Fatalf("expected info log mentioning Telemetry, got all=%s", ctrl.GetLogsJSON("", ""))
	}

	// Export diagnostic bundle with sensitive text and verify strict redaction.
	bundleRaw := ctrl.ExportDiagnosticBundleJSON("diag link=" + link + " sub=https://u:pw@host.test/sub/tokensecret42")
	for _, forbidden := range []string{uidHex, pskHex, secretHex, "tokensecret42", "198.51.100.55:4433"} {
		if strings.Contains(bundleRaw, forbidden) {
			t.Fatalf("secret %q leaked into mobile diagnostic bundle:\n%s", forbidden, bundleRaw)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(bundleRaw), &parsed); err != nil {
		t.Fatalf("invalid bundle JSON: %v", err)
	}
	if parsed["schema_version"] != float64(1) {
		t.Fatalf("unexpected schema_version: %v", parsed["schema_version"])
	}

	// ClearLogs empties log ring.
	ctrl.ClearLogs()
	if got := ctrl.GetLogsJSON("", ""); got != "[]" {
		t.Fatalf("expected empty logs after ClearLogs, got %s", got)
	}

	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestSetKillSwitchMidSessionUpdatesActivePolicyAndReportFailure(t *testing.T) {
	for _, initial := range []bool{false, true} {
		ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
		if err != nil {
			t.Fatalf("NewController: %v", err)
		}
		if err := ctrl.SetKillSwitch(initial); err != nil {
			ctrl.Close()
			t.Fatalf("SetKillSwitch(%v): %v", initial, err)
		}
		link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "ks-live-toggle")
		var imp importResult
		if err := json.Unmarshal([]byte(ctrl.ImportProfile("KS", []byte(link))), &imp); err != nil || !imp.OK {
			ctrl.Close()
			t.Fatalf("ImportProfile failed: %+v %v", imp, err)
		}
		r, w := makePipeFD(t)
		if err := ctrl.StartVPN(imp.Profile.ID, int32(r), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
			ctrl.Close()
			t.Fatalf("StartVPN: %v", err)
		}

		// Toggle Kill Switch while session is running.
		if err := ctrl.SetKillSwitch(!initial); err != nil {
			ctrl.Close()
			t.Fatalf("mid-session SetKillSwitch(%v): %v", !initial, err)
		}
		_ = closeFD(w)

		var snap mobileSnapshot
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &snap)
			if snap.State == "failed" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if snap.State != "failed" {
			ctrl.Close()
			t.Fatalf("initial=%v: expected failed state after TUN EOF, got %+v", initial, snap)
		}
		if snap.KillSwitchActive != !initial {
			ctrl.Close()
			t.Fatalf("initial=%v: after toggling to %v, expected KillSwitchActive=%v, got %v",
				initial, !initial, !initial, snap.KillSwitchActive)
		}

		// Verify ReportKillSwitchFailure clears KillSwitchActive and records error.
		if snap.KillSwitchActive {
			ctrl.ReportKillSwitchFailure("establish returned null")
			var afterFail mobileSnapshot
			_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &afterFail)
			if afterFail.KillSwitchActive {
				ctrl.Close()
				t.Fatalf("expected KillSwitchActive=false after ReportKillSwitchFailure")
			}
			if !strings.Contains(afterFail.LastError, "establish returned null") {
				ctrl.Close()
				t.Fatalf("expected LastError to include failure reason, got %q", afterFail.LastError)
			}
		}
		ctrl.Close()
	}
}

func TestUpdateSettingsJSONMidSessionUpdatesKillSwitchPolicy(t *testing.T) {
	for _, initial := range []bool{false, true} {
		ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
		if err != nil {
			t.Fatalf("NewController: %v", err)
		}
		initPatch := fmt.Sprintf(`{"kill_switch":%v}`, initial)
		if err := ctrl.UpdateSettingsJSON(initPatch); err != nil {
			ctrl.Close()
			t.Fatalf("initial UpdateSettingsJSON(%s): %v", initPatch, err)
		}
		link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "ks-patch-toggle")
		var imp importResult
		if err := json.Unmarshal([]byte(ctrl.ImportProfile("KS", []byte(link))), &imp); err != nil || !imp.OK {
			ctrl.Close()
			t.Fatalf("ImportProfile failed: %+v %v", imp, err)
		}
		r, w := makePipeFD(t)
		if err := ctrl.StartVPN(imp.Profile.ID, int32(r), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
			ctrl.Close()
			t.Fatalf("StartVPN: %v", err)
		}

		// Toggle Kill Switch mid-session via UpdateSettingsJSON (not SetKillSwitch).
		togglePatch := fmt.Sprintf(`{"kill_switch":%v}`, !initial)
		if err := ctrl.UpdateSettingsJSON(togglePatch); err != nil {
			ctrl.Close()
			t.Fatalf("mid-session UpdateSettingsJSON(%s): %v", togglePatch, err)
		}
		_ = closeFD(w)

		var snap mobileSnapshot
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &snap)
			if snap.State == "failed" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if snap.State != "failed" {
			ctrl.Close()
			t.Fatalf("initial=%v: expected failed state after TUN EOF, got %+v", initial, snap)
		}
		if snap.KillSwitchActive != !initial {
			ctrl.Close()
			t.Fatalf("initial=%v: after UpdateSettingsJSON(%s), expected KillSwitchActive=%v, got %v",
				initial, togglePatch, !initial, snap.KillSwitchActive)
		}

		if snap.KillSwitchActive {
			if err := ctrl.UpdateSettingsJSON(`{"kill_switch":false}`); err != nil {
				ctrl.Close()
				t.Fatalf("UpdateSettingsJSON(false) disengage: %v", err)
			}
			var after mobileSnapshot
			_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &after)
			if after.KillSwitchActive {
				ctrl.Close()
				t.Fatalf("expected KillSwitchActive=false after UpdateSettingsJSON(false)")
			}
		}
		ctrl.Close()
	}
}
