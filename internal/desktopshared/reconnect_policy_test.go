package desktopshared

import (
	"encoding/json"
	"testing"

	"github.com/dracula-q/protoM-client/internal/platform"
)

type armedKS struct {
	KillSwitchController
	armed bool
}

func (*armedKS) Active() bool                { return false }
func (k *armedKS) HasFirewallOrRoutes() bool { return k.armed }
func (k *armedKS) Disengage() error          { k.armed = false; return nil }

type sessionDevice struct{ platform.TunDevice }

func TestLateDisengageLeavesNewFirewallArmed(t *testing.T) {
	ks := &armedKS{armed: true}
	h := NewTunHelper(nil, ks, nil)
	h.dev = &sessionDevice{}
	h.killSwitchEnabled = true
	req := json.RawMessage(`{"action":"disengage"}`)
	if _, err := h.tunKillSwitch(req); err != nil || !ks.armed {
		t.Fatalf("lost TUN firewall: %v", err)
	}
	h.dev = nil
	if _, err := h.tunKillSwitch(req); err != nil || ks.armed {
		t.Fatalf("explicit cleanup failed: %v", err)
	}
}
