package mobile

import (
	"net/netip"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/settings"
)

func (*stubPlatformBridge) BlockTraffic() bool { return true }

type blockingBridge struct {
	stubPlatformBridge
	block func() bool
}

func (b *blockingBridge) BlockTraffic() bool { return b.block() }

func TestMobileProtectionConfirmedBeforeActive(t *testing.T) {
	var hook mobileKillSwitchHook
	for _, success := range []bool{false, true, false} {
		wasActive := hook.Active()
		called := false
		hook.bridge = &blockingBridge{block: func() bool {
			if hook.Active() != wasActive {
				t.Fatal("marked active before establishing VPN")
			}
			called = true
			return success
		}}
		err := hook.Engage(nil)
		if !called || (err == nil) != success || hook.Active() != success {
			t.Fatalf("success=%t, err=%v active=%t", success, err, hook.Active())
		}
	}
}

func TestVPNAppOnlyInclude(t *testing.T) {
	cfg := settings.SplitTunnelSettings{Mode: "only", Apps: []string{"example.app"}}
	m, err := core.NewSplitMatcher(vpnDestinationRules(cfg))
	if err != nil || m.ShouldDirect("", netip.MustParseAddr("203.0.113.1")) {
		t.Fatalf("selected app bypasses tunnel: %v", err)
	}
	cfg.CIDRs = []string{"192.0.2.0/24"}
	m, err = core.NewSplitMatcher(vpnDestinationRules(cfg))
	if err != nil || !m.ShouldDirect("", netip.MustParseAddr("203.0.113.1")) || m.ShouldDirect("", netip.MustParseAddr("192.0.2.1")) {
		t.Fatalf("explicit destination rules lost: %v", err)
	}
}
