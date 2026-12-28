package profiles

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRuleSetSelectionPreservedAcrossUpdateFailureAndReopen(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	var fail atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "temporary failure", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("fresh.example\n"))
	}))
	defer srv.Close()

	srvURL := srv.URL + "/rules.txt"
	mustUpsert := func(rs RuleSet) RuleSet {
		t.Helper()
		saved, uerr := store.UpsertRuleSet(rs)
		if uerr != nil {
			t.Fatalf("UpsertRuleSet(%s): %v", rs.ID, uerr)
		}
		return saved
	}
	enabledSet := mustUpsert(RuleSet{
		ID: "selection-enabled", Name: "Selection Enabled", Source: RuleSetSourceRemote,
		Enabled: true, RemoteURL: srvURL, Suffixes: []string{"old.example"},
	})
	disabledSet := mustUpsert(RuleSet{
		ID: "selection-disabled", Name: "Selection Disabled", Source: RuleSetSourceRemote,
		Enabled: false, RemoteURL: srvURL, Suffixes: []string{"old.example"},
	})
	globallyOffSet := mustUpsert(RuleSet{
		ID: "selection-global-off", Name: "Selection Global Off", Source: RuleSetSourceRemote,
		Enabled: false, GloballyDisabled: true, RemoteURL: srvURL, Suffixes: []string{"old.example"},
	})
	// Globally disabled via the public toggle must also stay disabled.
	if _, err := store.SetRuleSetEnabled(disabledSet.ID, false); err != nil {
		t.Fatalf("SetRuleSetEnabled(false): %v", err)
	}

	srvMeta, err := store.AddServerFromLink(sampleLink("Selection", "198.51.100.11:443", 0x11).String(), "Selection", "", nil)
	if err != nil {
		t.Fatalf("AddServerFromLink: %v", err)
	}
	profile, err := store.CreateProfile(ProfileSpec{
		Name:      "Selection Profile",
		ServerIDs: []string{srvMeta.ID},
		RuleSetLinks: []ProfileRuleSetLink{
			{RuleSetID: enabledSet.ID, Enabled: true},
			{RuleSetID: disabledSet.ID, Enabled: false},
			{RuleSetID: globallyOffSet.ID, Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	opts := RemoteRuleSetFetchOptions{HTTPClient: srv.Client()}

	// Success preserves enabled=true for an enabled set.
	saved, _, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), enabledSet.ID, opts)
	if err != nil {
		t.Fatalf("UpdateRemoteRuleSetWithOptions(enabled success): %v", err)
	}
	if !saved.Enabled || saved.GloballyDisabled {
		t.Fatalf("successful update lost enabled flag: %+v", saved)
	}
	if len(saved.Suffixes) != 1 || saved.Suffixes[0] != "fresh.example" {
		t.Fatalf("successful update did not apply fetched entries: %+v", saved.Suffixes)
	}

	// Failure keeps both selection and last known-good entries, and records LastError.
	fail.Store(true)
	if _, _, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), enabledSet.ID, opts); err == nil {
		t.Fatal("expected update failure")
	}
	afterFail, err := store.GetRuleSet(enabledSet.ID)
	if err != nil {
		t.Fatalf("GetRuleSet after failure: %v", err)
	}
	if !afterFail.Enabled || afterFail.GloballyDisabled {
		t.Fatalf("failed update lost enabled flag: %+v", afterFail)
	}
	if len(afterFail.Suffixes) != 1 || afterFail.Suffixes[0] != "fresh.example" {
		t.Fatalf("failed update lost last known-good entries: %+v", afterFail.Suffixes)
	}
	if strings.TrimSpace(afterFail.LastError) == "" {
		t.Fatal("failed update did not record LastError")
	}

	// Previously disabled sets (plain disabled or globally disabled) are NEVER auto-enabled.
	fail.Store(false)
	updatedDisabled, _, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), disabledSet.ID, opts)
	if err != nil {
		t.Fatalf("UpdateRemoteRuleSetWithOptions(disabled): %v", err)
	}
	if updatedDisabled.Enabled || !updatedDisabled.GloballyDisabled {
		t.Fatalf("update re-enabled or cleared global disable on disabled set: %+v", updatedDisabled)
	}
	updatedGlobalOff, _, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), globallyOffSet.ID, opts)
	if err != nil {
		t.Fatalf("UpdateRemoteRuleSetWithOptions(global off): %v", err)
	}
	if updatedGlobalOff.Enabled || !updatedGlobalOff.GloballyDisabled {
		t.Fatalf("update changed globally disabled set: %+v", updatedGlobalOff)
	}

	// Per-profile selections are untouched by rule-set content updates.
	metaBeforeReopen, err := store.GetMeta(profile.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	wantLinks := map[string]bool{enabledSet.ID: true, disabledSet.ID: false, globallyOffSet.ID: true}
	for _, link := range metaBeforeReopen.RuleSetLinks {
		if want, ok := wantLinks[link.RuleSetID]; ok && link.Enabled != want {
			t.Fatalf("profile link %s enabled=%t, want %t", link.RuleSetID, link.Enabled, want)
		}
	}
	if len(metaBeforeReopen.RuleSetLinks) != len(wantLinks) {
		t.Fatalf("profile links changed after updates: %+v", metaBeforeReopen.RuleSetLinks)
	}

	// Reopening the store (app restart/reopen) preserves both set flags and profile links.
	reopened, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("reopen OpenStore: %v", err)
	}
	reopenedEnabled, err := reopened.GetRuleSet(enabledSet.ID)
	if err != nil || !reopenedEnabled.Enabled || reopenedEnabled.GloballyDisabled {
		t.Fatalf("reopen lost enabled selection: rs=%+v err=%v", reopenedEnabled, err)
	}
	reopenedDisabled, err := reopened.GetRuleSet(disabledSet.ID)
	if err != nil || reopenedDisabled.Enabled || !reopenedDisabled.GloballyDisabled {
		t.Fatalf("reopen changed disabled selection: rs=%+v err=%v", reopenedDisabled, err)
	}
	reopenedMeta, err := reopened.GetMeta(profile.ID)
	if err != nil {
		t.Fatalf("reopen GetMeta: %v", err)
	}
	if len(reopenedMeta.RuleSetLinks) != len(wantLinks) {
		t.Fatalf("reopen lost profile links: %+v", reopenedMeta.RuleSetLinks)
	}
	for _, link := range reopenedMeta.RuleSetLinks {
		if want, ok := wantLinks[link.RuleSetID]; ok && link.Enabled != want {
			t.Fatalf("reopened profile link %s enabled=%t, want %t", link.RuleSetID, link.Enabled, want)
		}
	}
	if status := RuleSetAttachmentStatus(reopenedEnabled, reopenedMeta); status != RuleSetStatusActive {
		t.Fatalf("reopened enabled set status = %q, want active", status)
	}
	if status := RuleSetAttachmentStatus(reopenedDisabled, reopenedMeta); status != RuleSetStatusAttachedDisabled {
		t.Fatalf("reopened disabled set status = %q, want attached_disabled", status)
	}
}

func TestRuleSetToggleRaceWithUpdateAndErrorPreservesLatestChoice(t *testing.T) {
	type blockingServer struct {
		srv     *httptest.Server
		started chan struct{}
		release chan struct{}
		once    sync.Once
		status  int
		body    string
	}
	newBlocking := func(t *testing.T, status int, body string) *blockingServer {
		t.Helper()
		bs := &blockingServer{
			started: make(chan struct{}),
			release: make(chan struct{}),
			status:  status,
			body:    body,
		}
		bs.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bs.once.Do(func() { close(bs.started) })
			<-bs.release
			if bs.status != 0 && bs.status != http.StatusOK {
				http.Error(w, "blocked failure", bs.status)
				return
			}
			_, _ = w.Write([]byte(bs.body))
		}))
		t.Cleanup(bs.srv.Close)
		return bs
	}

	setup := func(t *testing.T, enabled bool, remoteURL string) (*Store, string) {
		t.Helper()
		store, err := OpenStore(StoreOptions{MemoryOnly: true})
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		rs, err := store.UpsertRuleSet(RuleSet{
			ID: "race-set", Name: "Race Set", Source: RuleSetSourceRemote,
			Enabled: enabled, RemoteURL: remoteURL, Suffixes: []string{"before.example"},
		})
		if err != nil {
			t.Fatalf("UpsertRuleSet: %v", err)
		}
		if !enabled {
			if _, err := store.SetRuleSetEnabled(rs.ID, false); err != nil {
				t.Fatalf("SetRuleSetEnabled(false): %v", err)
			}
		}
		return store, rs.ID
	}

	t.Run("toggle off during successful update", func(t *testing.T) {
		bs := newBlocking(t, 0, "after.example\n")
		store, id := setup(t, true, bs.srv.URL+"/rules.txt")
		done := make(chan struct{})
		var updateErr error
		go func() {
			defer close(done)
			_, _, updateErr = store.UpdateRemoteRuleSetWithOptions(context.Background(), id, RemoteRuleSetFetchOptions{HTTPClient: bs.srv.Client()})
		}()
		<-bs.started
		if _, err := store.SetRuleSetEnabled(id, false); err != nil {
			t.Fatalf("SetRuleSetEnabled(false): %v", err)
		}
		close(bs.release)
		<-done
		if updateErr != nil {
			t.Fatalf("update failed: %v", updateErr)
		}
		got, _ := store.GetRuleSet(id)
		if got.Enabled || !got.GloballyDisabled {
			t.Fatalf("concurrent toggle off was overwritten by successful update: %+v", got)
		}
		if len(got.Suffixes) != 1 || got.Suffixes[0] != "after.example" {
			t.Fatalf("successful update did not apply entries: %+v", got.Suffixes)
		}
	})

	t.Run("toggle on during successful update stays enabled", func(t *testing.T) {
		bs := newBlocking(t, 0, "after.example\n")
		store, id := setup(t, false, bs.srv.URL+"/rules.txt")
		done := make(chan struct{})
		var updateErr error
		go func() {
			defer close(done)
			_, _, updateErr = store.UpdateRemoteRuleSetWithOptions(context.Background(), id, RemoteRuleSetFetchOptions{HTTPClient: bs.srv.Client()})
		}()
		<-bs.started
		if _, err := store.SetRuleSetEnabled(id, true); err != nil {
			t.Fatalf("SetRuleSetEnabled(true): %v", err)
		}
		close(bs.release)
		<-done
		if updateErr != nil {
			t.Fatalf("update failed: %v", updateErr)
		}
		got, _ := store.GetRuleSet(id)
		if !got.Enabled || got.GloballyDisabled {
			t.Fatalf("concurrent toggle on was overwritten by successful update: %+v", got)
		}
	})

	t.Run("toggle off during failed update", func(t *testing.T) {
		bs := newBlocking(t, http.StatusInternalServerError, "")
		store, id := setup(t, true, bs.srv.URL+"/rules.txt")
		done := make(chan struct{})
		var updateErr error
		go func() {
			defer close(done)
			_, _, updateErr = store.UpdateRemoteRuleSetWithOptions(context.Background(), id, RemoteRuleSetFetchOptions{HTTPClient: bs.srv.Client()})
		}()
		<-bs.started
		if _, err := store.SetRuleSetEnabled(id, false); err != nil {
			t.Fatalf("SetRuleSetEnabled(false): %v", err)
		}
		close(bs.release)
		<-done
		if updateErr == nil {
			t.Fatal("expected update failure")
		}
		got, _ := store.GetRuleSet(id)
		if got.Enabled || !got.GloballyDisabled {
			t.Fatalf("concurrent toggle off was overwritten by failure recording: %+v", got)
		}
		if strings.TrimSpace(got.LastError) == "" {
			t.Fatal("failure did not record LastError")
		}
		if len(got.Suffixes) != 1 || got.Suffixes[0] != "before.example" {
			t.Fatalf("failure corrupted last known-good entries: %+v", got.Suffixes)
		}
	})

	t.Run("toggle during preview then apply preserves latest choice", func(t *testing.T) {
		bs := newBlocking(t, 0, "after.example\n")
		store, id := setup(t, true, bs.srv.URL+"/rules.txt")
		type previewResult struct {
			preview *RemoteRuleSetPreview
			err     error
		}
		prevCh := make(chan previewResult, 1)
		go func() {
			p, _, perr := store.PreviewRemoteRuleSetWithOptions(context.Background(), id, "", RemoteRuleSetFetchOptions{HTTPClient: bs.srv.Client()})
			prevCh <- previewResult{p, perr}
		}()
		<-bs.started
		if _, err := store.SetRuleSetEnabled(id, false); err != nil {
			t.Fatalf("SetRuleSetEnabled(false): %v", err)
		}
		close(bs.release)
		res := <-prevCh
		if res.err != nil || res.preview == nil {
			t.Fatalf("preview failed: %v", res.err)
		}
		// Preview was created before the toggle and still carries Enabled=true in its
		// candidate; applying it must not overwrite the newer stored choice.
		if !res.preview.Candidate.Enabled {
			t.Fatalf("test precondition: preview candidate should snapshot enabled=true, got %+v", res.preview.Candidate)
		}
		saved, err := store.ApplyRemoteRuleSetUpdate(res.preview)
		if err != nil {
			t.Fatalf("ApplyRemoteRuleSetUpdate: %v", err)
		}
		if saved.Enabled || !saved.GloballyDisabled {
			t.Fatalf("stale preview apply overwrote concurrent toggle off: %+v", saved)
		}
		got, _ := store.GetRuleSet(id)
		if got.Enabled || !got.GloballyDisabled {
			t.Fatalf("stored set lost concurrent toggle off: %+v", got)
		}
	})
}

func TestUpdateAllRuleSetsContentPreservesSelectionAndKnownGoodData(t *testing.T) {
	store, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	var failEnabled atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/enabled.txt":
			if failEnabled.Load() {
				http.Error(w, "boom", http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte("updated-enabled.example\n"))
		case "/disabled.txt":
			_, _ = w.Write([]byte("updated-disabled.example\n"))
		default:
			http.Error(w, "external fetch blocked in test", http.StatusBadGateway)
		}
	}))
	defer srv.Close()

	if _, err := store.UpsertRuleSet(RuleSet{
		ID: "all-enabled", Name: "All Enabled", Source: RuleSetSourceRemote,
		Enabled: true, RemoteURL: srv.URL + "/enabled.txt", Suffixes: []string{"known-good-enabled.example"},
	}); err != nil {
		t.Fatalf("Upsert enabled: %v", err)
	}
	if _, err := store.UpsertRuleSet(RuleSet{
		ID: "all-disabled", Name: "All Disabled", Source: RuleSetSourceRemote,
		Enabled: false, RemoteURL: srv.URL + "/disabled.txt", Suffixes: []string{"known-good-disabled.example"},
	}); err != nil {
		t.Fatalf("Upsert disabled: %v", err)
	}
	if _, err := store.SetRuleSetEnabled("all-disabled", false); err != nil {
		t.Fatalf("SetRuleSetEnabled: %v", err)
	}

	// Use a transport that blocks any external host immediately so the batch update
	// never reaches the public internet in unit tests.
	client := &http.Client{Transport: &hostRoutingTransport{localBase: srv.Client().Transport, localHost: strings.TrimPrefix(srv.URL, "https://")}}

	summaries := store.UpdateAllRuleSetsContent(context.Background(), RemoteRuleSetFetchOptions{HTTPClient: client})
	foundEnabled, foundDisabled := false, false
	for _, sum := range summaries {
		switch sum.RuleSetID {
		case "all-enabled":
			foundEnabled = true
			if !sum.Updated || sum.Error != "" {
				t.Fatalf("enabled set batch update summary = %+v", sum)
			}
		case "all-disabled":
			foundDisabled = true
			if !sum.Updated || sum.Error != "" {
				t.Fatalf("disabled set batch update summary = %+v", sum)
			}
		}
	}
	if !foundEnabled || !foundDisabled {
		t.Fatalf("batch update summaries missing sets: %+v", summaries)
	}
	enabledAfter, _ := store.GetRuleSet("all-enabled")
	if !enabledAfter.Enabled || enabledAfter.GloballyDisabled {
		t.Fatalf("batch update reset enabled selection: %+v", enabledAfter)
	}
	if len(enabledAfter.Suffixes) != 1 || enabledAfter.Suffixes[0] != "updated-enabled.example" {
		t.Fatalf("batch update did not apply enabled set content: %+v", enabledAfter.Suffixes)
	}
	disabledAfter, _ := store.GetRuleSet("all-disabled")
	if disabledAfter.Enabled || !disabledAfter.GloballyDisabled {
		t.Fatalf("batch update enabled a previously disabled set: %+v", disabledAfter)
	}
	if len(disabledAfter.Suffixes) != 1 || disabledAfter.Suffixes[0] != "updated-disabled.example" {
		t.Fatalf("batch update did not apply disabled set content: %+v", disabledAfter.Suffixes)
	}

	// One set fails during a subsequent batch; its selection and known-good entries survive.
	failEnabled.Store(true)
	_ = store.UpdateAllRuleSetsContent(context.Background(), RemoteRuleSetFetchOptions{HTTPClient: client})
	enabledAfterFail, _ := store.GetRuleSet("all-enabled")
	if !enabledAfterFail.Enabled || enabledAfterFail.GloballyDisabled {
		t.Fatalf("failed batch update reset selection: %+v", enabledAfterFail)
	}
	if len(enabledAfterFail.Suffixes) != 1 || enabledAfterFail.Suffixes[0] != "updated-enabled.example" {
		t.Fatalf("failed batch update corrupted known-good entries: %+v", enabledAfterFail.Suffixes)
	}
	if strings.TrimSpace(enabledAfterFail.LastError) == "" {
		t.Fatal("failed batch update did not record LastError")
	}
}

type hostRoutingTransport struct {
	localBase http.RoundTripper
	localHost string
}

func (h *hostRoutingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == h.localHost || strings.HasPrefix(req.URL.Host, "127.0.0.1:") {
		return h.localBase.RoundTrip(req)
	}
	// Fail fast for any external public URL in tests.
	return &http.Response{
		StatusCode: http.StatusBadGateway,
		Status:     "502 Bad Gateway",
		Body:       http.NoBody,
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func TestLegacySavedProfileSelectionSurvivesReopenAndMaterialization(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	mustUpsert := func(rs RuleSet) {
		t.Helper()
		if _, err := store.UpsertRuleSet(rs); err != nil {
			t.Fatalf("UpsertRuleSet(%s): %v", rs.ID, err)
		}
	}
	mustUpsert(RuleSet{ID: "legacy-on", Name: "Legacy On", Source: RuleSetSourceRemote, Enabled: true, RemoteURL: "https://example.org/on.txt", Suffixes: []string{"on.example"}})
	mustUpsert(RuleSet{ID: "legacy-off", Name: "Legacy Off", Source: RuleSetSourceRemote, Enabled: false, GloballyDisabled: true, RemoteURL: "https://example.org/off.txt", Suffixes: []string{"off.example"}})

	srv, err := store.AddServerFromLink(sampleLink("LegacySrv", "198.51.100.12:443", 0x12).String(), "LegacySrv", "", nil)
	if err != nil {
		t.Fatalf("AddServerFromLink: %v", err)
	}
	profile, err := store.CreateProfile(ProfileSpec{
		Name:       "Legacy Saved Profile",
		ServerIDs:  []string{srv.ID},
		RuleSetIDs: []string{"legacy-on", "legacy-off"},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if len(profile.RuleSetLinks) != 0 {
		t.Fatalf("expected legacy profile without materialized links, got %+v", profile.RuleSetLinks)
	}

	// Simulate reopening after an app update.
	reopened, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("reopen OpenStore: %v", err)
	}
	rsOn, err := reopened.GetRuleSet("legacy-on")
	if err != nil || !rsOn.Enabled {
		t.Fatalf("reopen lost enabled set: rs=%+v err=%v", rsOn, err)
	}
	meta, err := reopened.GetMeta(profile.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if got := RuleSetAttachmentStatus(rsOn, meta); got != RuleSetStatusActive {
		t.Fatalf("legacy saved profile enabled set status = %q, want active", got)
	}
	if len(meta.RuleSetIDs) != 2 {
		t.Fatalf("reopen lost legacy RuleSetIDs: %+v", meta.RuleSetIDs)
	}

	// Materializing legacy links (triggered by any per-profile set edit) preserves enabled
	// selects and does not auto-enable a previously disabled set.
	if _, _, err := reopened.AttachRuleSetToProfile(profile.ID, "legacy-on", true); err != nil {
		t.Fatalf("AttachRuleSetToProfile: %v", err)
	}
	meta, err = reopened.GetMeta(profile.ID)
	if err != nil {
		t.Fatalf("GetMeta after materialization: %v", err)
	}
	byID := map[string]bool{}
	for _, link := range meta.RuleSetLinks {
		byID[link.RuleSetID] = link.Enabled
	}
	if !byID["legacy-on"] {
		t.Fatalf("materialization disabled previously enabled set: %+v", meta.RuleSetLinks)
	}
	if enabled, ok := byID["legacy-off"]; !ok || enabled {
		t.Fatalf("materialization enabled/changed previously disabled set: %+v", meta.RuleSetLinks)
	}
}
