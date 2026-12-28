package profiles

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

func previewPublicWithRetry(ctx context.Context, rs RuleSet, opts RemoteRuleSetFetchOptions) (*RemoteRuleSetPreview, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		prev, err := PreviewRemoteRuleSetUpdateWithOptions(ctx, rs, opts)
		if err == nil {
			return prev, nil
		}
		lastErr = err
		if ctx.Err() != nil || errors.Is(err, ErrInvalidRuleSetURL) || errors.Is(err, ErrRuleSetHTTPStatus) ||
			errors.Is(err, ErrRuleSetInvalidPayload) || errors.Is(err, ErrRuleSetTooLarge) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return nil, lastErr
}

// TestPublicBuiltinRuleSetSourcesNetwork verifies the built-in RuleSet templates
// against their real public HTTPS sources. It is opt-in so default unit tests stay
// deterministic/offline:
//
//	PROTOM_TEST_PUBLIC_RULESETS=1 go test ./internal/profiles -run TestPublicBuiltinRuleSetSourcesNetwork -v
func TestPublicBuiltinRuleSetSourcesNetwork(t *testing.T) {
	if os.Getenv("PROTOM_TEST_PUBLIC_RULESETS") != "1" {
		t.Skip("opt-in network test; set PROTOM_TEST_PUBLIC_RULESETS=1 to fetch public rule-set sources")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	opts := RemoteRuleSetFetchOptions{
		Timeout:   90 * time.Second,
		UserAgent: "protoM-ruleset-public-test/1.0",
	}
	for _, template := range BuiltinRuleSetTemplates() {
		rs := template.Clone()
		if rs.ID == BuiltinRuleSetBypassLANID {
			continue
		}
		t.Run(rs.ID, func(t *testing.T) {
			prev, err := previewPublicWithRetry(ctx, rs, opts)
			if err != nil {
				// builtin-proxy-antizapret currently has >1.4M domains + 243k IP ranges,
				// exceeding the documented 500k-entry / trie caps. Bounded rejection is
				// the expected safe behavior; limits must not be weakened.
				if rs.ID == BuiltinRuleSetProxyAntiZapretID && (errors.Is(err, ErrRuleSetTooLarge) || errors.Is(err, ErrRuleSetInvalidPayload)) {
					t.Logf("bounded rejection (existing limits): %v", err)
					return
				}
				t.Fatalf("public update preview failed: %v", err)
			}
			if prev == nil || prev.NextCount <= 0 || prev.BytesFetched <= 0 {
				t.Fatalf("invalid preview result: %+v", prev)
			}
			t.Logf("ok bytes=%d entries=%d domains=%d suffixes=%d keywords=%d cidrs=%d unsupported=%v",
				prev.BytesFetched, prev.NextCount, len(prev.Entries.Domains), len(prev.Entries.Suffixes),
				len(prev.Entries.Keywords), len(prev.Entries.CIDRs), prev.UnsupportedPredicates)
			switch rs.ID {
			case BuiltinRuleSetBypassRUID:
				if len(prev.Entries.CIDRs) == 0 || !slices.Contains(prev.Entries.Suffixes, "ru") ||
					!slices.Contains(prev.Entries.Suffixes, "xn--p1ai") ||
					!slices.Contains(prev.Entries.Suffixes, "yandex.ru") ||
					!slices.Contains(prev.Entries.Suffixes, "onelya.ru") {
					t.Fatalf("Bypass Russia public payload missing expected ru/xn--p1ai/yandex/available-only/geoip entries")
				}
			case BuiltinRuleSetBypassIranID:
				if len(prev.Entries.CIDRs) == 0 || !slices.Contains(prev.Entries.Suffixes, "ir") {
					t.Fatalf("Bypass Iran public payload missing expected ir/geoip entries")
				}
			case BuiltinRuleSetBypassChinaID:
				if len(prev.Entries.CIDRs) == 0 || !slices.Contains(prev.Entries.Suffixes, "cn") {
					t.Fatalf("Bypass China public payload missing expected cn/geoip entries")
				}
			case BuiltinRuleSetProxyChinaBlockedID:
				if !slices.Contains(prev.Entries.Suffixes, "google.com") && !slices.Contains(prev.Entries.Suffixes, "youtube.com") {
					t.Fatalf("Proxy China Blocked public payload missing expected geolocation-!cn entries")
				}
			}
		})
	}
}

// TestPublicThroneCatalogSourcesNetwork verifies every declarative GeoSite/GeoIP
// catalog entry still resolves and decodes from its public HTTPS source.
func TestPublicThroneCatalogSourcesNetwork(t *testing.T) {
	if os.Getenv("PROTOM_TEST_PUBLIC_RULESETS") != "1" {
		t.Skip("opt-in network test; set PROTOM_TEST_PUBLIC_RULESETS=1 to fetch public rule-set sources")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for _, entry := range ListThroneSRSIndex() {
		entry := entry
		t.Run(entry.Tag, func(t *testing.T) {
			rs := RuleSet{
				ID:            "srs-" + entry.Tag,
				Name:          entry.NameEN,
				Source:        RuleSetSourceRemote,
				DefaultAction: RouteActionProxy,
				RemoteURL:     entry.URL,
				RemoteURLs:    []string{entry.URL},
				SourceParts: []RuleSetSourcePart{{
					Tag:      entry.Tag,
					URL:      entry.URL,
					Mirrors:  entry.Mirrors,
					Required: true,
				}},
			}
			prev, err := previewPublicWithRetry(ctx, rs, RemoteRuleSetFetchOptions{
				Timeout:   60 * time.Second,
				UserAgent: "protoM-ruleset-public-test/1.0",
			})
			if err != nil {
				t.Fatalf("catalog source %s failed: %v", entry.Tag, err)
			}
			if prev == nil || prev.NextCount <= 0 || prev.BytesFetched <= 0 {
				t.Fatalf("catalog source %s returned empty preview: %+v", entry.Tag, prev)
			}
			t.Logf("ok entries=%d cidrs=%d bytes=%d", prev.NextCount, len(prev.Entries.CIDRs), prev.BytesFetched)
		})
	}
}

// TestPublicBuiltinRuleSetUpdatesPersistAndPreserveFlagsNetwork exercises the actual
// Store update path against public HTTPS endpoints for the affected built-in sets.
func TestPublicBuiltinRuleSetUpdatesPersistAndPreserveFlagsNetwork(t *testing.T) {
	if os.Getenv("PROTOM_TEST_PUBLIC_RULESETS") != "1" {
		t.Skip("opt-in network test; set PROTOM_TEST_PUBLIC_RULESETS=1 to fetch public rule-set sources")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dir := t.TempDir()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: newFakePersistentBackend()})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	opts := RemoteRuleSetFetchOptions{
		Timeout:    90 * time.Second,
		UserAgent:  "protoM-ruleset-public-test/1.0",
		Background: true,
	}
	for _, id := range []string{BuiltinRuleSetBypassRUID, BuiltinRuleSetProxyChinaBlockedID, BuiltinRuleSetBypassIranID} {
		saved, prev, err := store.UpdateRemoteRuleSetWithOptions(ctx, id, opts)
		if err != nil {
			t.Fatalf("update %s: %v", id, err)
		}
		if prev == nil || saved.EntryCount() == 0 || saved.LastError != "" || saved.Enabled {
			t.Fatalf("unexpected saved %s: prev=%v rs=%+v", id, prev, saved)
		}
		if saved.LastFetchedAt.IsZero() || saved.LastBytes == 0 {
			t.Fatalf("%s missing fetched metadata: %+v", id, saved)
		}
		reloaded, err := store.GetRuleSet(id)
		if err != nil || reloaded.EntryCount() != saved.EntryCount() || reloaded.LastError != "" {
			t.Fatalf("%s reload mismatch: err=%v rs=%+v", id, err, reloaded)
		}
		t.Logf("%s persisted entries=%d bytes=%d version=%q", id, saved.EntryCount(), saved.LastBytes, saved.SourceVersion)
	}
}
