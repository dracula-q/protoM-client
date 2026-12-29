package core

import "testing"

func TestReloadRoutingForSessionRejectsWrongGeneration(t *testing.T) {
	initial, err := NewRouter(RoutingConfig{DefaultAction: RouteActionProxy})
	if err != nil {
		t.Fatal(err)
	}
	// A published in-memory session is sufficient; do not start an engine,
	// open a listener, or touch a TUN device for this ownership regression.
	e := NewEngine()
	e.state, e.sessionID = StateRunning, 9
	sess := &session{id: 9, mode: ModeLocal, published: true, runtime: &Runtime{}, router: initial}
	sess.routerPtr.Store(initial)
	sess.policyRev.Store(1)
	e.active = sess

	routing := &RoutingConfig{DefaultAction: RouteActionDirect}
	if _, active := e.EvaluateActiveRouteForSession(8, RouteTarget{Host: "test.invalid"}); active {
		t.Fatal("stale session was used for a route check")
	}
	for _, stale := range []uint64{0, 8, 10} {
		rel, err := e.ReloadRoutingForSession(stale, routing, SplitTunnelConfig{})
		if err != nil || rel.Applied || sess.routerPtr.Load() != initial || sess.policyRev.Load() != 1 {
			t.Fatalf("stale session %d changed the live in-memory policy: %+v, %v", stale, rel, err)
		}
	}
	rel, err := e.ReloadRoutingForSession(9, routing, SplitTunnelConfig{})
	if err != nil || !rel.Applied || rel.PolicyRevision != 2 {
		t.Fatalf("matching session was not reloaded: %+v, %v", rel, err)
	}
	dec, active := e.EvaluateActiveRoute(RouteTarget{Network: "tcp", Host: "test.invalid"})
	if !active || dec.Action != RouteActionDirect {
		t.Fatalf("matched session retained old policy: %+v active=%t", dec, active)
	}
}
