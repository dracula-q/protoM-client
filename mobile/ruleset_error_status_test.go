package mobile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestApplyRemoteRuleSetFailureRecordsLastErrorAndKeepsGoodData(t *testing.T) {
	ctrl := newTestController(t)
	fail := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("twitch.tv\nexact:api.example.com\n"))
	}))
	defer srv.Close()
	if err := ctrl.setHTTPClientForTest(srv.Client()); err != nil {
		t.Fatalf("setHTTPClientForTest: %v", err)
	}

	payload, _ := json.Marshal(map[string]any{
		"name":            "RemoteList",
		"remote_url":      srv.URL + "/rules.txt",
		"domain_suffixes": []string{"keep.example"},
	})
	var created mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(ctrl.SaveRuleSetJSON(string(payload))), &created); err != nil || !created.OK || created.RuleSet == nil {
		t.Fatalf("SaveRuleSetJSON failed: %s", ctrl.SaveRuleSetJSON(string(payload)))
	}
	ruleSetID := created.RuleSet.ID

	findSet := func() mobileRuleSet {
		t.Helper()
		var sets []mobileRuleSet
		if err := json.Unmarshal([]byte(ctrl.ListRuleSetsJSON()), &sets); err != nil {
			t.Fatalf("ListRuleSetsJSON: %v", err)
		}
		for _, s := range sets {
			if s.ID == ruleSetID {
				return s
			}
		}
		t.Fatalf("rule set %s missing from list", ruleSetID)
		return mobileRuleSet{}
	}

	var applied mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(ruleSetID, "")), &applied); err != nil || !applied.OK || applied.RuleSet == nil {
		t.Fatalf("initial remote apply failed: %+v", applied)
	}
	if got := findSet(); len(got.DomainSuffixes) != 1 || got.DomainSuffixes[0] != "twitch.tv" || got.LastError != "" {
		t.Fatalf("unexpected rule set after successful update: %+v", got)
	}

	fail = true
	for _, override := range []string{"", srv.URL + "/rules.txt"} {
		var failed mobileRuleSetOpResult
		if err := json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(ruleSetID, override)), &failed); err != nil {
			t.Fatalf("unmarshal failure result: %v", err)
		}
		if failed.OK {
			t.Fatalf("expected failure for override %q", override)
		}
		got := findSet()
		if len(got.DomainSuffixes) != 1 || got.DomainSuffixes[0] != "twitch.tv" {
			t.Fatalf("last known-good data lost after failure (override=%q): %+v", override, got)
		}
		if strings.TrimSpace(got.LastError) == "" {
			t.Fatalf("failure reason not recorded in LastError (override=%q)", override)
		}
	}

	fail = false
	if err := json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(ruleSetID, "")), &applied); err != nil || !applied.OK || applied.RuleSet == nil {
		t.Fatalf("recovery apply failed: %+v", applied)
	}
	if got := findSet(); got.LastError != "" {
		t.Fatalf("successful update did not clear LastError: %q", got.LastError)
	}
}
