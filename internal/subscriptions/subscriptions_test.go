package subscriptions

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

func testLink(name, server string, seed byte) config.Link {
	var uid [8]byte
	var psk, sec [32]byte
	for i := range uid {
		uid[i] = seed + byte(i)
	}
	for i := range psk {
		psk[i] = seed + 0x20 + byte(i)
	}
	for i := range sec {
		sec[i] = seed + 0x60 + byte(i)
	}
	return config.Link{
		Name:          name,
		Server:        server,
		Epoch:         "2026-12",
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
}

func openTestProfileStore(t *testing.T) *profiles.Store {
	t.Helper()
	st, err := profiles.OpenStore(profiles.StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	return st
}

func TestParseSubscriptionFormatsAndHeaders(t *testing.T) {
	l1 := testLink("Germany #1", "198.51.100.10:443", 0x11)
	l2 := testLink("Finland #2", "203.0.113.20:8443", 0x22)
	rawLines := l1.String() + "\n\n# comment line\n" + l2.String() + "\n"

	headers := make(http.Header)
	headers.Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte("ProtoM Premium")))
	headers.Set("Profile-Update-Interval", "6")
	headers.Set("Subscription-Userinfo", "upload=1234; download=5678; total=100000; expire=1893456000")

	// 1. Raw newline-separated links + headers.
	parsed, err := ParseSubscription([]byte(rawLines), headers)
	if err != nil {
		t.Fatalf("ParseSubscription raw: %v", err)
	}
	if parsed.Title != "ProtoM Premium" {
		t.Fatalf("Title = %q, want ProtoM Premium", parsed.Title)
	}
	if parsed.UpdateIntervalHours != 6 {
		t.Fatalf("UpdateIntervalHours = %d, want 6", parsed.UpdateIntervalHours)
	}
	if !parsed.HasUserinfo || parsed.Upload != 1234 || parsed.Download != 5678 || parsed.Total != 100000 || parsed.Expire != 1893456000 {
		t.Fatalf("userinfo mismatch: %+v", parsed)
	}
	if len(parsed.Profiles) != 2 || parsed.Profiles[0].Name != "Germany #1" || parsed.Profiles[1].PrimaryServer != "203.0.113.20:8443" {
		t.Fatalf("raw profiles mismatch: %+v", parsed.Profiles)
	}

	// 2. Standard Base64 encoded links.
	b64Std := base64.StdEncoding.EncodeToString([]byte(rawLines))
	pStd, err := ParseSubscription([]byte(b64Std), nil)
	if err != nil || len(pStd.Profiles) != 2 {
		t.Fatalf("ParseSubscription base64 std: err=%v len=%d", err, len(pStd.Profiles))
	}

	// 3. URL-safe raw Base64 encoded links.
	b64URL := base64.RawURLEncoding.EncodeToString([]byte(rawLines))
	pURL, err := ParseSubscription([]byte(b64URL), nil)
	if err != nil || len(pURL.Profiles) != 2 {
		t.Fatalf("ParseSubscription base64 rawurl: err=%v len=%d", err, len(pURL.Profiles))
	}

	// 4. JSON array of config objects + link strings.
	jsonArr := fmt.Sprintf(`[
		{"name": "DE JSON", "socks5": "127.0.0.1:1080", "links": [%q]},
		%q
	]`, l1.String(), l2.String())
	pArr, err := ParseSubscription([]byte(jsonArr), nil)
	if err != nil {
		t.Fatalf("ParseSubscription json array: %v", err)
	}
	if len(pArr.Profiles) != 2 || pArr.Profiles[0].Name != "DE JSON" || pArr.Profiles[1].Name != "Finland #2" {
		t.Fatalf("json array mismatch: %+v", pArr.Profiles)
	}

	// 5. JSON {"profiles": [...]} wrapper object.
	jsonObj := fmt.Sprintf(`{
		"title": "Wrapped Feed",
		"update_interval": 12,
		"profiles": [
			{"name": "Wrapped Link", "link": %q},
			{"name": "Wrapped Cfg", "config": {"links": [%q]}}
		]
	}`, l1.String(), l2.String())
	pObj, err := ParseSubscription([]byte(jsonObj), nil)
	if err != nil {
		t.Fatalf("ParseSubscription json wrapper: %v", err)
	}
	if pObj.Title != "Wrapped Feed" || pObj.UpdateIntervalHours != 12 || len(pObj.Profiles) != 2 {
		t.Fatalf("json wrapper mismatch: %+v", pObj)
	}
	if pObj.Profiles[0].Name != "Wrapped Link" || pObj.Profiles[1].Name != "Wrapped Cfg" {
		t.Fatalf("json wrapper names mismatch: %+v", pObj.Profiles)
	}
}

func TestFetcherSecurityAndRedaction(t *testing.T) {
	f := NewFetcher(nil)

	// Disallowed schemes must be rejected.
	for _, bad := range []string{"file:///etc/passwd", "ftp://example.com/sub", "gopher://127.0.0.1:70/1", "javascript:alert(1)"} {
		if _, _, err := f.Fetch(context.Background(), bad); !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("Fetch(%q): want ErrInvalidURL, got %v", bad, err)
		}
	}

	// Oversized response must be rejected with ErrBodyTooLarge.
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("a", 2048)))
	}))
	defer bigSrv.Close()

	smallFetcher := NewFetcher(bigSrv.Client())
	smallFetcher.MaxBodyBytes = 512
	if _, _, err := smallFetcher.Fetch(context.Background(), bigSrv.URL); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("expected ErrBodyTooLarge, got %v", err)
	}

	// URL credentials and secret query tokens must never appear in errors.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer errSrv.Close()

	secretURL := strings.Replace(errSrv.URL, "http://", "http://alice-secret:hunter2pass@", 1) + "/sub?token=superSecretToken99"
	_, _, err := NewFetcher(errSrv.Client()).Fetch(context.Background(), secretURL)
	if !errors.Is(err, ErrHTTPStatus) {
		t.Fatalf("expected ErrHTTPStatus, got %v", err)
	}
	msg := err.Error()
	for _, leak := range []string{"alice-secret", "hunter2pass", "superSecretToken99"} {
		if strings.Contains(msg, leak) {
			t.Fatalf("secret %q leaked in error: %s", leak, msg)
		}
	}

	// Redirect to disallowed scheme must be blocked.
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
	}))
	defer redirSrv.Close()
	if _, _, err := NewFetcher(redirSrv.Client()).Fetch(context.Background(), redirSrv.URL); err == nil {
		t.Fatalf("expected redirect to file:// to fail")
	}

	// Path tokens and arbitrary query parameters must be completely hidden by RedactURL
	// and never leak in fetch error messages (both HTTP and transport/network errors).
	const testSubURL = "https://example.invalid/sub/demoPrivatePath82?token=demoQuery12&code=demoPrivateCode53"
	if got := RedactURL(testSubURL); got != "https://example.invalid/[REDACTED]" {
		t.Fatalf("RedactURL(%q) = %q, want %q", testSubURL, got, "https://example.invalid/[REDACTED]")
	}
	if got := RedactURL("http://user:pass@127.0.0.1:8080/private/path#frag"); got != "http://127.0.0.1:8080/[REDACTED]" {
		t.Fatalf("RedactURL with port/userinfo = %q", got)
	}
	if got := RedactURL(""); got != "" {
		t.Fatalf("RedactURL(\"\") = %q, want empty", got)
	}
	if got := RedactURL("not-a-valid-url/demoPrivatePath82"); got != "[REDACTED]" {
		t.Fatalf("RedactURL malformed = %q, want [REDACTED]", got)
	}

	// Transport error (*url.Error) must also never leak private path or query params.
	failClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("dial tcp: connection refused")
		}),
	}
	_, _, netErr := NewFetcher(failClient).Fetch(context.Background(), testSubURL)
	if netErr == nil {
		t.Fatal("expected transport error")
	}
	for _, leak := range []string{"demoPrivatePath82", "demoQuery12", "demoPrivateCode53"} {
		if strings.Contains(netErr.Error(), leak) {
			t.Fatalf("secret %q leaked in fetch transport error: %s", leak, netErr.Error())
		}
	}
	if !strings.Contains(netErr.Error(), "https://example.invalid/[REDACTED]") {
		t.Fatalf("expected redacted scheme+host in fetch error, got: %s", netErr.Error())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestSyncSubscriptionPreservesIDsAndIsolatesOtherProfiles(t *testing.T) {
	store := openTestProfileStore(t)

	// Create a manual profile and a profile from another subscription.
	manualLink := testLink("Manual Home", "192.0.2.1:443", 0x01)
	otherSubLink := testLink("Other Sub Node", "192.0.2.2:443", 0x02)
	manualMeta, err := store.ImportAndSave([]byte(manualLink.String()), profiles.ImportOptions{Name: "Manual Home"}, profiles.ModeDefaults{})
	if err != nil {
		t.Fatalf("import manual: %v", err)
	}
	otherSubMeta, err := store.ImportAndSave([]byte(otherSubLink.String()), profiles.ImportOptions{Name: "Other Sub Node", SubscriptionID: "sub-other"}, profiles.ModeDefaults{})
	if err != nil {
		t.Fatalf("import other sub: %v", err)
	}

	// Feed version 1: two servers (DE, FI).
	deV1 := testLink("Germany", "198.51.100.10:443", 0x10)
	fiV1 := testLink("Finland", "198.51.100.20:443", 0x20)
	// Feed version 2:
	// - Germany rotates its IP (matched by name -> ID preserved!)
	// - Finland is renamed to Helsinki (matched by server address -> ID preserved!)
	// - Japan is added
	// And in version 3: Helsinki disappears (removed!).
	deV2 := testLink("Germany", "198.51.100.99:443", 0x11)
	fiV2 := testLink("Helsinki", "198.51.100.20:443", 0x21)
	jpV2 := testLink("Japan", "203.0.113.50:443", 0x30)

	var feedMu sync.Mutex
	currentFeed := base64.StdEncoding.EncodeToString([]byte(deV1.String() + "\n" + fiV1.String()))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		feedMu.Lock()
		payload := currentFeed
		feedMu.Unlock()
		w.Header().Set("Profile-Title", "My VPN")
		w.Header().Set("Profile-Update-Interval", "12")
		w.Header().Set("Subscription-Userinfo", "upload=100; download=200; total=1000; expire=1999999999")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	fetcher := NewFetcher(srv.Client())
	sub := settings.SubscriptionMeta{
		ID:  "sub-main",
		URL: srv.URL,
	}

	// Sync #1: adds Germany and Finland.
	res1, sub1, err := SyncSubscription(context.Background(), store, sub, fetcher)
	if err != nil {
		t.Fatalf("Sync #1: %v", err)
	}
	if res1.Added != 2 || res1.Updated != 0 || res1.Removed != 0 {
		t.Fatalf("Sync #1 result = %+v, want Added=2", res1)
	}
	if sub1.Name != "My VPN" || sub1.IntervalHours != 12 || sub1.Download != 200 || sub1.Total != 1000 {
		t.Fatalf("Sync #1 meta = %+v", sub1)
	}

	var deID, fiID string
	for _, p := range store.List() {
		if p.SubscriptionID == "sub-main" {
			switch p.Name {
			case "Germany":
				deID = p.ID
			case "Finland":
				fiID = p.ID
			}
		}
	}
	if deID == "" || fiID == "" {
		t.Fatalf("expected both Germany and Finland profiles, got deID=%q fiID=%q", deID, fiID)
	}

	// Sync #2: Germany IP rotated, Finland renamed to Helsinki, Japan added.
	feedMu.Lock()
	currentFeed = deV2.String() + "\n" + fiV2.String() + "\n" + jpV2.String()
	feedMu.Unlock()

	res2, _, err := SyncSubscription(context.Background(), store, sub1, fetcher)
	if err != nil {
		t.Fatalf("Sync #2: %v", err)
	}
	if res2.Added != 1 || res2.Updated != 2 || res2.Removed != 0 {
		t.Fatalf("Sync #2 result = %+v, want Added=1 Updated=2 Removed=0", res2)
	}

	gotDE, err := store.Load(deID)
	if err != nil {
		t.Fatalf("Germany ID %q not preserved: %v", deID, err)
	}
	if gotDE.Servers[0].Server != "198.51.100.99:443" {
		t.Fatalf("Germany server not updated: %q", gotDE.Servers[0].Server)
	}
	gotFI, err := store.Load(fiID)
	if err != nil {
		t.Fatalf("Finland ID %q not preserved across rename: %v", fiID, err)
	}
	if gotFI.Meta.Name != "Helsinki" {
		t.Fatalf("Finland name not updated to Helsinki: %q", gotFI.Meta.Name)
	}

	// Sync #3: remove Helsinki and Japan, keep only Germany.
	feedMu.Lock()
	currentFeed = deV2.String()
	feedMu.Unlock()

	res3, _, err := SyncSubscription(context.Background(), store, sub1, fetcher)
	if err != nil {
		t.Fatalf("Sync #3: %v", err)
	}
	if res3.Added != 0 || res3.Updated != 1 || res3.Removed != 2 {
		t.Fatalf("Sync #3 result = %+v, want Added=0 Updated=1 Removed=2", res3)
	}

	// Manual profile and other subscription profile MUST remain untouched!
	if m, err := store.GetMeta(manualMeta.ID); err != nil || m.SubscriptionID != "" || m.SecretVer != manualMeta.SecretVer {
		t.Fatalf("manual profile was affected: meta=%+v err=%v", m, err)
	}
	if o, err := store.GetMeta(otherSubMeta.ID); err != nil || o.SubscriptionID != "sub-other" || o.SecretVer != otherSubMeta.SecretVer {
		t.Fatalf("other subscription profile was affected: meta=%+v err=%v", o, err)
	}
	if _, err := store.GetMeta(fiID); !errors.Is(err, profiles.ErrProfileNotFound) {
		t.Fatalf("removed profile %q still exists: %v", fiID, err)
	}
}

func TestSchedulerAutoUpdateAndTriggerNowUnderRace(t *testing.T) {
	pStore := openTestProfileStore(t)
	sStore, err := settings.Open("", true)
	if err != nil {
		t.Fatalf("settings.Open: %v", err)
	}

	var hits atomic.Int32
	l1 := testLink("Auto Node", "198.51.100.77:443", 0x55)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Subscription-Userinfo", "upload=50; download=75; total=500")
		_, _ = w.Write([]byte(l1.String()))
	}))
	defer srv.Close()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	if _, err := sStore.Update(func(s *settings.Settings) error {
		s.Subscriptions = []settings.SubscriptionMeta{
			{
				ID:            "sub-auto",
				Name:          "Auto Feed",
				URL:           srv.URL,
				AutoUpdate:    true,
				IntervalHours: 2,
			},
			{
				ID:            "sub-manual",
				Name:          "Manual Feed",
				URL:           srv.URL,
				AutoUpdate:    false,
				IntervalHours: 1,
			},
		}
		return nil
	}); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	syncedCh := make(chan string, 16)
	sched, err := NewScheduler(SchedulerOptions{
		Settings:     sStore,
		Profiles:     pStore,
		Fetcher:      NewFetcher(srv.Client()),
		TickInterval: 15 * time.Millisecond,
		Now:          nowFn,
		OnSync: func(subID string, res SyncResult, updated settings.SubscriptionMeta, err error) {
			if err == nil {
				syncedCh <- subID
			}
		},
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	defer sched.Close()

	// Wait for the initial due sync of sub-auto.
	select {
	case id := <-syncedCh:
		if id != "sub-auto" {
			t.Fatalf("initial sync id = %q, want sub-auto", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for initial auto sync")
	}

	// Verify sub-manual was NOT auto-synced, and sub-auto does not immediately re-sync.
	time.Sleep(50 * time.Millisecond)
	if h := hits.Load(); h != 1 {
		t.Fatalf("expected exactly 1 auto sync hit before interval elapses, got %d", h)
	}

	// Advance clock by 2 hours -> sub-auto should sync again.
	clockMu.Lock()
	now = now.Add(2 * time.Hour)
	clockMu.Unlock()

	select {
	case id := <-syncedCh:
		if id != "sub-auto" {
			t.Fatalf("second sync id = %q, want sub-auto", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for scheduled interval sync")
	}

	// TriggerNow on manual subscription works on demand.
	res, updated, err := sched.TriggerNow(context.Background(), "sub-manual")
	if err != nil {
		t.Fatalf("TriggerNow(sub-manual): %v", err)
	}
	if res.Added != 1 || updated.Download != 75 {
		t.Fatalf("TriggerNow result mismatch: res=%+v updated=%+v", res, updated)
	}

	// Unknown ID returns ErrSubscriptionNotFound.
	if _, _, err := sched.TriggerNow(context.Background(), "does-not-exist"); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Fatalf("expected ErrSubscriptionNotFound, got %v", err)
	}

	// EffectiveInterval clamps and defaults cleanly.
	if EffectiveInterval(0) != 24*time.Hour {
		t.Fatalf("EffectiveInterval(0) = %v, want 24h", EffectiveInterval(0))
	}
	if EffectiveInterval(-5) != 24*time.Hour {
		t.Fatalf("EffectiveInterval(-5) = %v, want 24h", EffectiveInterval(-5))
	}
	if EffectiveInterval(1) != time.Hour {
		t.Fatalf("EffectiveInterval(1) = %v, want 1h", EffectiveInterval(1))
	}

	// Clean Close is idempotent and prevents further TriggerNow.
	if err := sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := sched.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, _, err := sched.TriggerNow(context.Background(), "sub-auto"); !errors.Is(err, ErrSchedulerClosed) {
		t.Fatalf("expected ErrSchedulerClosed after Close, got %v", err)
	}
}

func TestSyncSubscriptionDiffNamesPreservesCustomRulesAndManualReferences(t *testing.T) {
	store := openTestProfileStore(t)

	// Manual server in shared library.
	manualSrv, err := store.AddServerFromLink(testLink("Warsaw Manual", "192.0.2.50:443", 0x77).String(), "Warsaw Manual", "", nil)
	if err != nil {
		t.Fatalf("AddServerFromLink: %v", err)
	}

	// Feed v1: North-1 and North-2 (North-2 name carries a 16-hex canary that MUST be sanitized!).
	canaryHexID := "deadbeefcafebabe"
	n1v1 := testLink("North-1", "198.51.100.10:443", 0x10)
	n2v1 := testLink("North-2 "+canaryHexID, "198.51.100.20:443", 0x20)

	parsed1, err := ParseSubscription([]byte(n1v1.String()+"\n"+n2v1.String()), nil)
	if err != nil {
		t.Fatalf("ParseSubscription v1: %v", err)
	}
	sub := settings.SubscriptionMeta{ID: "sub-north", Name: "North"}
	res1, _, err := ApplyParsedSubscription(store, sub, parsed1)
	if err != nil {
		t.Fatalf("ApplyParsedSubscription v1: %v", err)
	}
	if len(res1.AddedNames) != 2 || res1.AddedNames[0] != "North-1" || strings.Contains(res1.AddedNames[1], canaryHexID) {
		t.Fatalf("unexpected AddedNames v1 (must sanitize secrets): %+v", res1.AddedNames)
	}
	if len(res1.ServerIDs) != 2 {
		t.Fatalf("expected 2 subscription ServerIDs, got %+v", res1.ServerIDs)
	}
	n1ServerID := res1.ServerIDs[0]
	n2ServerID := res1.ServerIDs[1]
	n1ProfileID := res1.ProfileIDs[0]

	// User customizes subscription profile n1ProfileID with custom routing rules & AppSplit,
	// AND creates a manual profile "Home" referencing both Warsaw Manual and subscription server North-2!
	n1Meta, err := store.GetMeta(n1ProfileID)
	if err != nil {
		t.Fatalf("GetMeta(n1ProfileID): %v", err)
	}
	_, err = store.SaveProfile(n1ProfileID, profiles.ProfileSpec{
		Name:         n1Meta.Name,
		ServerIDs:    n1Meta.ServerIDs,
		BalanceMode:  "single",
		ModeDefaults: profiles.ModeDefaults{DefaultMode: "tun"},
		RoutingRules: []profiles.RouteRule{
			{
				Enabled:   true,
				MatchType: profiles.RouteMatchDomain,
				Value:     "intranet.local",
				Action:    profiles.RouteActionDirect,
			},
		},
		AppSplit: profiles.AppSplitConfig{
			Mode: profiles.AppSplitExclude,
			Apps: []string{"org.example.bank"},
		},
	})
	if err != nil {
		t.Fatalf("SaveProfile custom rules on sub profile: %v", err)
	}

	homeProf, err := store.CreateProfile(profiles.ProfileSpec{
		Name:        "Home Combined",
		ServerIDs:   []string{manualSrv.ID, n2ServerID},
		BalanceMode: "single",
		RoutingRules: []profiles.RouteRule{
			{
				Enabled:   true,
				MatchType: profiles.RouteMatchDomain,
				Value:     "google.com",
				Action:    profiles.RouteActionServer,
				ServerID:  n2ServerID,
				Strict:    true,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile Home Combined: %v", err)
	}

	// Feed v2:
	// - North-1 is UNCHANGED (should NOT appear in UpdatedNames!),
	// - North-2 renames to "Helsinki" on same server address (SHOULD appear in UpdatedNames!),
	// - Stockholm is ADDED.
	n2v2 := testLink("Helsinki", "198.51.100.20:443", 0x21)
	n3v2 := testLink("Stockholm", "198.51.100.30:443", 0x30)
	parsed2, err := ParseSubscription([]byte(n1v1.String()+"\n"+n2v2.String()+"\n"+n3v2.String()), nil)
	if err != nil {
		t.Fatalf("ParseSubscription v2: %v", err)
	}
	res2, _, err := ApplyParsedSubscription(store, sub, parsed2)
	if err != nil {
		t.Fatalf("ApplyParsedSubscription v2: %v", err)
	}
	if len(res2.AddedNames) != 1 || res2.AddedNames[0] != "Stockholm" {
		t.Fatalf("v2 AddedNames = %+v, want [Stockholm]", res2.AddedNames)
	}
	if len(res2.UpdatedNames) != 1 || res2.UpdatedNames[0] != "Helsinki" || res2.Changed != 1 || res2.Unchanged != 1 {
		t.Fatalf("v2 diff = %+v, want UpdatedNames=[Helsinki] Changed=1 Unchanged=1", res2)
	}

	// Feed v2b: Helsinki now rotates IP address -> matched by name, still preserves n2ServerID!
	n2v2b := testLink("Helsinki", "198.51.100.22:8443", 0x22)
	parsed2b, err := ParseSubscription([]byte(n1v1.String()+"\n"+n2v2b.String()+"\n"+n3v2.String()), nil)
	if err != nil {
		t.Fatalf("ParseSubscription v2b: %v", err)
	}
	res2b, _, err := ApplyParsedSubscription(store, sub, parsed2b)
	if err != nil {
		t.Fatalf("ApplyParsedSubscription v2b: %v", err)
	}
	if len(res2b.UpdatedNames) != 1 || res2b.UpdatedNames[0] != "Helsinki" || res2b.Changed != 1 || res2b.Unchanged != 2 {
		t.Fatalf("v2b diff = %+v, want UpdatedNames=[Helsinki] Changed=1 Unchanged=2", res2b)
	}

	// Verify stable server IDs and preserved custom rules on n1ProfileID!
	n1After, err := store.GetMeta(n1ProfileID)
	if err != nil {
		t.Fatalf("GetMeta(n1ProfileID) after v2: %v", err)
	}
	if n1After.ServerIDs[0] != n1ServerID || len(n1After.RoutingRules) != 1 || n1After.RoutingRules[0].Value != "intranet.local" || len(n1After.AppSplit.Apps) != 1 {
		t.Fatalf("custom profile rules or server ID lost across sync: %+v", n1After)
	}

	// Verify manual profile "Home Combined" picked up Helsinki's rename and new IP seamlessly via stable n2ServerID!
	loadedHome, err := store.Load(homeProf.ID)
	if err != nil {
		t.Fatalf("Load Home Combined after v2: %v", err)
	}
	if loadedHome.Servers[1].Name != "Helsinki" || loadedHome.Servers[1].Server != "198.51.100.22:8443" {
		t.Fatalf("Home Combined did not receive updated subscription server: %+v", loadedHome.Servers[1])
	}

	// Feed v3: Helsinki and Stockholm disappear from feed (only North-1 remains).
	parsed3, err := ParseSubscription([]byte(n1v1.String()), nil)
	if err != nil {
		t.Fatalf("ParseSubscription v3: %v", err)
	}
	res3, _, err := ApplyParsedSubscription(store, sub, parsed3)
	if err != nil {
		t.Fatalf("ApplyParsedSubscription v3: %v", err)
	}
	if len(res3.RemovedNames) != 2 || len(res3.UpdatedNames) != 0 {
		t.Fatalf("v3 diff = %+v, want 2 RemovedNames and 0 UpdatedNames", res3)
	}
	// Because manual profile Home Combined still references n2ServerID, Home Combined MUST still load without breaking!
	if _, err := store.Load(homeProf.ID); err != nil {
		t.Fatalf("manual profile referencing removed subscription server broke: %v", err)
	}
	// Manual server Warsaw Manual remains untouched.
	if gotManual, err := store.GetServerMeta(manualSrv.ID); err != nil || gotManual.SubscriptionID != "" {
		t.Fatalf("manual server affected: %+v err=%v", gotManual, err)
	}
}
