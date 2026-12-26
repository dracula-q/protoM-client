package core

import (
	"errors"
	"testing"

	config "github.com/dracula-q/protoM/apis/profile"
)

func TestCaseDistinctServerSelection(t *testing.T) {
	cfg := &config.Client{SOCKS5: "127.0.0.1:0"}
	for i, name := range []string{"NL", "nl", "Berlin"} {
		l := config.Link{Server: "127.0.0.1:443", Name: name, Epoch: "test"}
		l.UserID[0] = byte(i + 1)
		cfg.Links = append(cfg.Links, l.String())
	}
	if err := ApplyOutboundPolicy(cfg, OutboundPolicy{ServerOrder: []string{"nl", "NL", "berlin"}}); err != nil {
		t.Fatal(err)
	}
	rt, err := BuildRuntime(cfg, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	for want, name := range []string{"nl", "NL", "BERLIN"} {
		if got := rt.findServerIndex(name); got != want {
			t.Errorf("%s -> %d, want %d", name, got, want)
		}
	}
	if rt.findServerIndex("Nl") != -1 {
		t.Fatal("ambiguous casing picked a server")
	}
	for _, names := range [][]string{{"NL", "nl"}, {"Nl", "Nl"}} {
		if _, err := NewRouter(RoutingConfig{DefaultAction: ServerAction("Nl")}, names...); !errors.Is(err, config.ErrAmbiguousServerName) {
			t.Errorf("expected ambiguous server for %v, got %v", names, err)
		}
	}
	rules := RoutingConfig{Rules: []RouteRule{
		{Domains: []string{"example.org"}, Action: ServerAction("NL")},
		{Domains: []string{"example.org"}, Action: ServerAction("nl")},
	}}
	if _, err := NewRouter(rules, "NL", "nl"); !errors.Is(err, ErrConflictingRules) {
		t.Fatalf("expected conflicting actions, got %v", err)
	}
	if _, err := NewRouter(rules, "NL"); err != nil {
		t.Fatalf("unique fallback: %v", err)
	}
}
