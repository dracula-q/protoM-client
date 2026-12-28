package mobile

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dracula-q/protoM-client/internal/profiles"
)

type localRewriteTransport struct {
	base       http.RoundTripper
	targetHost string
}

func (t *localRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	u := *req.URL
	if req.Host != "" && req.Host != t.targetHost {
		// Preserve the original path but route to the local TLS test server.
		clone.Host = ""
	}
	if u.Host != t.targetHost {
		u.Scheme = "https"
		u.Host = t.targetHost
	}
	clone.URL = &u
	return t.base.RoundTrip(clone)
}

func findMobileRuleSet(t *testing.T, ctrl *Controller, pid, id string) mobileRuleSet {
	t.Helper()
	var sets []mobileRuleSet
	if err := json.Unmarshal([]byte(ctrl.ListRuleSetsForProfileJSON(pid)), &sets); err != nil {
		t.Fatalf("ListRuleSetsForProfileJSON: %v", err)
	}
	for _, rs := range sets {
		if rs.ID == id {
			return rs
		}
	}
	t.Fatalf("rule set %q not found for profile %s", id, pid)
	return mobileRuleSet{}
}

func loadMobileProfileDetail(t *testing.T, ctrl *Controller, pid string) mobileProfileDetail {
	t.Helper()
	var detail mobileProfileDetail
	if err := json.Unmarshal([]byte(ctrl.GetProfileDetailJSON(pid)), &detail); err != nil {
		t.Fatalf("GetProfileDetailJSON: %v", err)
	}
	return detail
}

func linkEnabled(detail mobileProfileDetail, ruleSetID string) (bool, bool) {
	for _, link := range detail.RuleSetLinks {
		if link.RuleSetID == ruleSetID {
			return link.Enabled, true
		}
	}
	return false, false
}

func TestMobileRuleSetSelectionPreservedAcrossUpdateFailureCatalogAndRestart(t *testing.T) {
	dir := t.TempDir()
	bridge := newMemSecretBridge(true)
	ctrl, err := NewController(dir, bridge, &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	pid := importSingleTestProfile(t, ctrl, "SelectionProfile")

	var failEnabled atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/Profile_Russia"):
			list := srv.URL + "/prof1#Bypass Russia\n"
			_, _ = w.Write([]byte("throne://remoteroute/" + base64.RawStdEncoding.EncodeToString([]byte(list))))
		case r.URL.Path == "/prof1":
			_, _ = w.Write([]byte(`{"kind":"throne-route-profile","v":1,"default_outbound":"proxy","rules":[{"rule_set":["geoip-ru"],"outbound":"direct"}]}`))
		case r.URL.Path == "/enabled.txt":
			if failEnabled.Load() {
				http.Error(w, "temporary fail", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte("fresh-enabled.example\n"))
		case r.URL.Path == "/disabled.txt":
			_, _ = w.Write([]byte("fresh-disabled.example\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Route local requests directly; map the public Throne index URL to the local TLS server.
	base := srv.Client().Transport
	targetHost := strings.TrimPrefix(srv.URL, "https://")
	if err := ctrl.setHTTPClientForTest(&http.Client{Transport: &localRewriteTransport{base: base, targetHost: targetHost}}); err != nil {
		t.Fatalf("setHTTPClientForTest: %v", err)
	}

	createSet := func(name, path, enabled string) mobileRuleSet {
		t.Helper()
		raw := ctrl.SaveRuleSetJSON(`{"name":"` + name + `","remote_url":"` + srv.URL + path + `","enabled":` + enabled + `,"domain_suffixes":["known-good.example"]}`)
		var op mobileRuleSetOpResult
		if err := json.Unmarshal([]byte(raw), &op); err != nil || !op.OK || op.RuleSet == nil {
			t.Fatalf("SaveRuleSetJSON(%s): %s", name, raw)
		}
		return *op.RuleSet
	}
	enabledSet := createSet("Selection Enabled", "/enabled.txt", "true")
	disabledSet := createSet("Selection Disabled", "/disabled.txt", "false")
	if _, err := ctrl.SetRuleSetEnabled(disabledSet.ID, false); err != nil {
		t.Fatalf("SetRuleSetEnabled(disabled,false): %v", err)
	}
	for _, link := range []string{
		`{"rule_set_id":"` + enabledSet.ID + `","enabled":true}`,
		`{"rule_set_id":"` + disabledSet.ID + `","enabled":false}`,
	} {
		if raw := ctrl.SetProfileRuleSetLinkJSON(pid, link); !strings.Contains(raw, `"ok":true`) {
			t.Fatalf("SetProfileRuleSetLinkJSON(%s): %s", link, raw)
		}
	}

	// Single set update success: set flag and per-profile selection stay enabled.
	var applied mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(enabledSet.ID, "")), &applied); err != nil || !applied.OK {
		t.Fatalf("ApplyRemoteRuleSetUpdateJSON(enabled success): %+v err=%v", applied, err)
	}
	rs := findMobileRuleSet(t, ctrl, pid, enabledSet.ID)
	if !rs.Enabled || rs.GloballyDisabled || rs.AttachmentStatus != profiles.RuleSetStatusActive {
		t.Fatalf("success update reset enabled set: %+v", rs)
	}
	if ok, found := linkEnabled(loadMobileProfileDetail(t, ctrl, pid), enabledSet.ID); !found || !ok {
		t.Fatalf("success update lost enabled profile link (found=%v enabled=%v)", found, ok)
	}
	if len(rs.DomainSuffixes) != 1 || rs.DomainSuffixes[0] != "fresh-enabled.example" {
		t.Fatalf("success update did not apply entries: %+v", rs.DomainSuffixes)
	}

	// Single set update failure: selection and last known-good data remain.
	failEnabled.Store(true)
	if err := json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(enabledSet.ID, "")), &applied); err != nil || applied.OK {
		t.Fatalf("ApplyRemoteRuleSetUpdateJSON(enabled failure) should fail, got %+v err=%v", applied, err)
	}
	rs = findMobileRuleSet(t, ctrl, pid, enabledSet.ID)
	if !rs.Enabled || rs.GloballyDisabled || rs.AttachmentStatus != profiles.RuleSetStatusActive || strings.TrimSpace(rs.LastError) == "" {
		t.Fatalf("failed update reset enabled set or missed error: %+v", rs)
	}
	if len(rs.DomainSuffixes) != 1 || rs.DomainSuffixes[0] != "fresh-enabled.example" {
		t.Fatalf("failed update lost known-good entries: %+v", rs.DomainSuffixes)
	}
	if ok, found := linkEnabled(loadMobileProfileDetail(t, ctrl, pid), enabledSet.ID); !found || !ok {
		t.Fatalf("failed update lost enabled profile link (found=%v enabled=%v)", found, ok)
	}

	// Update of a previously disabled set works but must never enable it or its profile link.
	failEnabled.Store(false)
	if err := json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(disabledSet.ID, "")), &applied); err != nil || !applied.OK {
		t.Fatalf("ApplyRemoteRuleSetUpdateJSON(disabled success): %+v err=%v", applied, err)
	}
	disabledRS := findMobileRuleSet(t, ctrl, pid, disabledSet.ID)
	if disabledRS.Enabled || !disabledRS.GloballyDisabled || disabledRS.AttachmentStatus != profiles.RuleSetStatusAttachedDisabled {
		t.Fatalf("update enabled a previously disabled set: %+v", disabledRS)
	}
	if ok, found := linkEnabled(loadMobileProfileDetail(t, ctrl, pid), disabledSet.ID); !found || ok {
		t.Fatalf("update changed disabled profile link (found=%v enabled=%v)", found, ok)
	}

	// Catalog index sync preserves both enabled and disabled selections.
	var syncRes mobileThroneIndexSyncResult
	if err := json.Unmarshal([]byte(ctrl.SyncThroneProfileIndexJSON("russia")), &syncRes); err != nil || !syncRes.OK {
		t.Fatalf("SyncThroneProfileIndexJSON: %+v err=%v", syncRes, err)
	}
	rs = findMobileRuleSet(t, ctrl, pid, enabledSet.ID)
	if !rs.Enabled || rs.AttachmentStatus != profiles.RuleSetStatusActive {
		t.Fatalf("catalog sync reset enabled set: %+v", rs)
	}
	disabledRS = findMobileRuleSet(t, ctrl, pid, disabledSet.ID)
	if disabledRS.Enabled || disabledRS.AttachmentStatus != profiles.RuleSetStatusAttachedDisabled {
		t.Fatalf("catalog sync changed disabled set: %+v", disabledRS)
	}

	if err := ctrl.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := NewController(dir, bridge, &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("reopen NewController: %v", err)
	}
	defer reopened.Close()
	rs = findMobileRuleSet(t, reopened, pid, enabledSet.ID)
	if !rs.Enabled || rs.GloballyDisabled || rs.AttachmentStatus != profiles.RuleSetStatusActive {
		t.Fatalf("restart lost enabled set selection: %+v", rs)
	}
	disabledRS = findMobileRuleSet(t, reopened, pid, disabledSet.ID)
	if disabledRS.Enabled || !disabledRS.GloballyDisabled || disabledRS.AttachmentStatus != profiles.RuleSetStatusAttachedDisabled {
		t.Fatalf("restart changed disabled set selection: %+v", disabledRS)
	}
	detail := loadMobileProfileDetail(t, reopened, pid)
	if ok, found := linkEnabled(detail, enabledSet.ID); !found || !ok {
		t.Fatalf("restart lost enabled profile selection (found=%v enabled=%v)", found, ok)
	}
	if ok, found := linkEnabled(detail, disabledSet.ID); !found || ok {
		t.Fatalf("restart changed disabled profile selection (found=%v enabled=%v)", found, ok)
	}
}

func TestMobileToggleRacesWithRemoteUpdatePreserveLatestChoice(t *testing.T) {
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
		bs := &blockingServer{started: make(chan struct{}), release: make(chan struct{}), status: status, body: body}
		bs.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bs.once.Do(func() { close(bs.started) })
			<-bs.release
			if bs.status != 0 && bs.status != http.StatusOK {
				http.Error(w, "blocked error", bs.status)
				return
			}
			_, _ = w.Write([]byte(bs.body))
		}))
		t.Cleanup(bs.srv.Close)
		return bs
	}

	setup := func(t *testing.T, enabled bool) (*Controller, string, string) {
		t.Helper()
		ctrl := newTestController(t)
		pid := importSingleTestProfile(t, ctrl, "RaceProfile")
		raw := ctrl.SaveRuleSetJSON(`{"name":"RaceSet","domain_suffixes":["before.example"],"enabled":true}`)
		var op mobileRuleSetOpResult
		if err := json.Unmarshal([]byte(raw), &op); err != nil || !op.OK || op.RuleSet == nil {
			t.Fatalf("SaveRuleSetJSON: %s", raw)
		}
		if !enabled {
			if _, err := ctrl.SetRuleSetEnabled(op.RuleSet.ID, false); err != nil {
				t.Fatalf("SetRuleSetEnabled(false): %v", err)
			}
		}
		return ctrl, pid, op.RuleSet.ID
	}

	runApplyRace := func(t *testing.T, status int, body string, initialEnabled, toggleTo bool, overridePath string) {
		t.Helper()
		bs := newBlocking(t, status, body)
		ctrl, pid, id := setup(t, initialEnabled)
		if err := ctrl.setHTTPClientForTest(bs.srv.Client()); err != nil {
			t.Fatalf("setHTTPClientForTest: %v", err)
		}
		if overridePath != "" {
			raw := ctrl.SaveRuleSetJSON(`{"id":"` + id + `","name":"RaceSet","remote_url":"` + bs.srv.URL + overridePath + `","domain_suffixes":["before.example"],"enabled":true}`)
			var op mobileRuleSetOpResult
			_ = json.Unmarshal([]byte(raw), &op)
			if !op.OK {
				t.Fatalf("set remote url failed: %s", raw)
			}
		} else {
			raw := ctrl.SaveRuleSetJSON(`{"id":"` + id + `","name":"RaceSet","remote_url":"` + bs.srv.URL + `/rules.txt","domain_suffixes":["before.example"],"enabled":true}`)
			var op mobileRuleSetOpResult
			_ = json.Unmarshal([]byte(raw), &op)
			if !op.OK {
				t.Fatalf("set remote url failed: %s", raw)
			}
		}
		// Ensure the baseline matches the requested initial state.
		if initialEnabled {
			if _, err := ctrl.SetRuleSetEnabled(id, true); err != nil {
				t.Fatalf("SetRuleSetEnabled(true): %v", err)
			}
		} else {
			if _, err := ctrl.SetRuleSetEnabled(id, false); err != nil {
				t.Fatalf("SetRuleSetEnabled(false): %v", err)
			}
		}
		reqURL := ""
		if overridePath != "" {
			reqURL = bs.srv.URL + overridePath
		}
		resultCh := make(chan mobileRuleSetOpResult, 1)
		go func() {
			var res mobileRuleSetOpResult
			_ = json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(id, reqURL)), &res)
			resultCh <- res
		}()
		<-bs.started
		if _, err := ctrl.SetRuleSetEnabled(id, toggleTo); err != nil {
			t.Fatalf("concurrent SetRuleSetEnabled(%t): %v", toggleTo, err)
		}
		// Also exercise per-profile link toggle during the in-flight update.
		linkRaw := `{"rule_set_id":"` + id + `","enabled":true}`
		if !toggleTo {
			linkRaw = `{"rule_set_id":"` + id + `","enabled":false}`
		}
		if raw := ctrl.SetProfileRuleSetLinkJSON(pid, linkRaw); !strings.Contains(raw, `"ok":true`) {
			t.Fatalf("concurrent SetProfileRuleSetLinkJSON: %s", raw)
		}
		close(bs.release)
		res := <-resultCh
		if status == http.StatusOK {
			if !res.OK {
				t.Fatalf("update should succeed: %+v", res)
			}
		} else if res.OK {
			t.Fatalf("update should fail: %+v", res)
		}
		got := findMobileRuleSet(t, ctrl, pid, id)
		if got.Enabled != toggleTo || got.GloballyDisabled == toggleTo {
			t.Fatalf("in-flight toggle %t overwritten by update status=%d: %+v", toggleTo, status, got)
		}
		if status != http.StatusOK && strings.TrimSpace(got.LastError) == "" {
			t.Fatal("failed update did not record LastError")
		}
		if status == http.StatusOK && (len(got.DomainSuffixes) != 1 || got.DomainSuffixes[0] != "fresh.example") {
			t.Fatalf("successful update missing fetched entries: %+v", got.DomainSuffixes)
		}
		if status != http.StatusOK && (len(got.DomainSuffixes) != 1 || got.DomainSuffixes[0] != "before.example") {
			t.Fatalf("failed update corrupted known-good entries: %+v", got.DomainSuffixes)
		}
		link, found := linkEnabled(loadMobileProfileDetail(t, ctrl, pid), id)
		if !found || link != toggleTo {
			t.Fatalf("in-flight profile link toggle %t overwritten: found=%v enabled=%v", toggleTo, found, link)
		}
		if got.AttachmentStatus == profiles.RuleSetStatusNotAttached {
			t.Fatalf("profile link disappeared after race: %+v", got)
		}
	}

	t.Run("update success vs toggle off", func(t *testing.T) {
		runApplyRace(t, http.StatusOK, "fresh.example\n", true, false, "")
	})
	t.Run("update success vs toggle on", func(t *testing.T) {
		runApplyRace(t, http.StatusOK, "fresh.example\n", false, true, "")
	})
	t.Run("update failure vs toggle off", func(t *testing.T) {
		runApplyRace(t, http.StatusInternalServerError, "", true, false, "")
	})
	t.Run("override update success vs toggle off", func(t *testing.T) {
		runApplyRace(t, http.StatusOK, "fresh.example\n", true, false, "/override.txt")
	})
	t.Run("override update failure vs toggle off", func(t *testing.T) {
		runApplyRace(t, http.StatusInternalServerError, "", true, false, "/override.txt")
	})
}

func TestMobileSaveRuleSetPreservesSelectionAndMultiPartMetadata(t *testing.T) {
	ctrl := newTestController(t)
	raw := ctrl.SaveRuleSetJSON(`{
		"name":"Multipart State",
		"remote_url":"https://example.org/part1.txt",
		"remote_urls":["https://example.org/part1.txt","https://example.org/part2.txt"],
		"domain_suffixes":["initial.example"],
		"enabled":true
	}`)
	var created mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(raw), &created); err != nil || !created.OK || created.RuleSet == nil {
		t.Fatalf("SaveRuleSetJSON create: %s", raw)
	}
	id := created.RuleSet.ID
	if _, err := ctrl.SetRuleSetEnabled(id, false); err != nil {
		t.Fatalf("SetRuleSetEnabled(false): %v", err)
	}
	ctrl.storeMu.RLock()
	if _, err := ctrl.store.UpsertRuleSet(profiles.RuleSet{
		ID: id, Name: "Multipart State", Source: profiles.RuleSetSourceRemote,
		Enabled: false, GloballyDisabled: true, LocalEdited: true,
		RemoteURL:  "https://example.org/part1.txt",
		RemoteURLs: []string{"https://example.org/part1.txt", "https://example.org/part2.txt"},
		SourceParts: []profiles.RuleSetSourcePart{
			{Tag: "p1", URL: "https://example.org/part1.txt", Required: true},
			{Tag: "p2", URL: "https://example.org/part2.txt", Required: true},
		},
		Suffixes: []string{"initial.example"},
		Country:  "RU", Tags: []string{"saved-tag"},
	}); err != nil {
		ctrl.storeMu.RUnlock()
		t.Fatalf("UpsertRuleSet metadata: %v", err)
	}
	ctrl.storeMu.RUnlock()

	var listed []mobileRuleSet
	if err := json.Unmarshal([]byte(ctrl.ListRuleSetsJSON()), &listed); err != nil {
		t.Fatalf("ListRuleSetsJSON: %v", err)
	}
	var before mobileRuleSet
	for _, rs := range listed {
		if rs.ID == id {
			before = rs
		}
	}
	if before.ID != id {
		t.Fatalf("set %s missing from ListRuleSetsJSON", id)
	}
	before.DomainSuffixes = []string{"edited.example"}
	payload, _ := json.Marshal(before)
	raw = ctrl.SaveRuleSetJSON(string(payload))
	var saved mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || !saved.OK {
		t.Fatalf("SaveRuleSetJSON update: %s", raw)
	}
	ctrl.storeMu.RLock()
	stored, err := ctrl.store.GetRuleSet(id)
	ctrl.storeMu.RUnlock()
	if err != nil {
		t.Fatalf("GetRuleSet: %v", err)
	}
	if stored.Enabled || !stored.GloballyDisabled || !stored.LocalEdited {
		t.Fatalf("SaveRuleSetJSON lost selection/local-edit flags: %+v", stored)
	}
	if len(stored.SourceParts) != 2 || len(stored.RemoteURLs) != 2 {
		t.Fatalf("SaveRuleSetJSON lost multi-part/URL metadata: %+v", stored)
	}
	if stored.Country != "RU" || len(stored.Tags) != 1 || stored.Tags[0] != "saved-tag" {
		t.Fatalf("SaveRuleSetJSON lost metadata fields: country=%q tags=%v", stored.Country, stored.Tags)
	}
	if len(stored.Suffixes) != 1 || stored.Suffixes[0] != "edited.example" {
		t.Fatalf("SaveRuleSetJSON did not apply edited entries: %+v", stored.Suffixes)
	}

	// A stale editor payload opened before a later toggle (or app update) must not
	// flip the current selection flags back, while still saving its edited entries.
	if _, err := ctrl.SetRuleSetEnabled(id, true); err != nil {
		t.Fatalf("SetRuleSetEnabled(true): %v", err)
	}
	staleOffPayload, _ := json.Marshal(before) // before has enabled=false, globally_disabled=true
	raw = ctrl.SaveRuleSetJSON(string(staleOffPayload))
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || !saved.OK {
		t.Fatalf("SaveRuleSetJSON stale-off update: %s", raw)
	}
	ctrl.storeMu.RLock()
	stored, err = ctrl.store.GetRuleSet(id)
	ctrl.storeMu.RUnlock()
	if err != nil {
		t.Fatalf("GetRuleSet after stale-off save: %v", err)
	}
	if !stored.Enabled || stored.GloballyDisabled || !stored.LocalEdited {
		t.Fatalf("stale editor re-disabled an enabled set: %+v", stored)
	}
	if len(stored.Suffixes) != 1 || stored.Suffixes[0] != "edited.example" {
		t.Fatalf("stale editor save lost edited entries: %+v", stored.Suffixes)
	}
	if len(stored.SourceParts) != 2 || stored.Country != "RU" || len(stored.Tags) != 1 {
		t.Fatalf("stale editor save lost multipart metadata: %+v", stored)
	}

	if _, err := ctrl.SetRuleSetEnabled(id, false); err != nil {
		t.Fatalf("SetRuleSetEnabled(false): %v", err)
	}
	staleOn := before
	staleOn.Enabled = true
	staleOn.GloballyDisabled = false
	staleOnPayload, _ := json.Marshal(staleOn)
	raw = ctrl.SaveRuleSetJSON(string(staleOnPayload))
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || !saved.OK {
		t.Fatalf("SaveRuleSetJSON stale-on update: %s", raw)
	}
	ctrl.storeMu.RLock()
	stored, err = ctrl.store.GetRuleSet(id)
	ctrl.storeMu.RUnlock()
	if err != nil {
		t.Fatalf("GetRuleSet after stale-on save: %v", err)
	}
	if stored.Enabled || !stored.GloballyDisabled {
		t.Fatalf("stale editor re-enabled a disabled set: %+v", stored)
	}
}
