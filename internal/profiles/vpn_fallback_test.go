package profiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"
)

func TestUpgradeVPNFallbacksOnOpenAtomicallyAndOnce(t *testing.T) {
	opts := StoreOptions{Dir: t.TempDir(), Backend: newFakePersistentBackend()}
	initial, err := OpenStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	rules := []RouteRule{{ID: "bypass", Enabled: true, MatchType: RouteMatchCIDR, Value: "192.0.2.0/24", Action: RouteActionDirect}, {ID: "deny", Enabled: true, MatchType: RouteMatchDomainExact, Value: "blocked.test", Action: RouteActionBlock}}
	legacy := indexFile{SchemaVersion: SchemaVersion, Revision: 12, Profiles: []ProfileMeta{
		{ID: "one", ServerIDs: []string{"s"}, SecretVer: 9, DefaultRouteAction: " DirECT ", DefaultRouteServerName: "stale", RoutingRules: rules, RoutingLayers: []RoutingLayer{{ID: "off", DefaultRouteAction: "BlOcK", RuleActions: map[string]string{"deny": "block", "local": "direct"}}}},
		{ID: "two", ServerIDs: []string{"s"}, SecretVer: 8, DefaultRouteAction: "block"},
		{ID: "pin", ServerIDs: []string{"s"}, SecretVer: 7, DefaultRouteAction: "server", DefaultRouteServerName: "Backup"},
	}}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	path := initial.IndexPath()
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	fail := opts
	fail.beforeIndexWrite = func(string, []byte) error { return errors.New("injected write failure") }
	if _, err := OpenStore(fail); err == nil {
		t.Fatal("expected metadata migration failure")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, got) {
		t.Fatal("failed migration damaged existing index")
	}
	up, err := OpenStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := up.GetMeta("one")
	if m.DefaultRouteAction != RouteActionProxy || m.DefaultRouteServerName != "" || m.Revision() != 10 || !reflect.DeepEqual(m.RoutingRules, rules) ||
		len(m.RoutingLayers) != 1 || m.RoutingLayers[0].DefaultRouteAction != RouteActionProxy || m.RoutingLayers[0].Enabled || !reflect.DeepEqual(m.RoutingLayers[0].RuleActions, legacy.Profiles[0].RoutingLayers[0].RuleActions) {
		t.Fatalf("incorrect migration: %+v", m)
	}
	n, _ := up.GetMeta("two")
	pin, _ := up.GetMeta("pin")
	if n.DefaultRouteAction != RouteActionProxy || n.Revision() != 9 || pin.EffectiveDefaultRouteCoreAction() != "server:Backup" || pin.Revision() != 7 || up.Revision() != 13 {
		t.Fatal("affected revisions or pin changed incorrectly")
	}
	written, _ := os.ReadFile(path)
	if _, err := OpenStore(fail); err != nil {
		t.Fatalf("second open attempted another write: %v", err)
	}
	again, _ := os.ReadFile(path)
	if !bytes.Equal(written, again) {
		t.Fatal("migration is not idempotent on disk")
	}
}
