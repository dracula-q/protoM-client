package profiles_test

import (
	"encoding/json"
	"testing"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
)

func TestImportedPinPrecedence(t *testing.T) {
	for _, path := range []string{"bundle", "migration"} {
		for _, mode := range []string{"single", "site", "random"} {
			t.Run(path+"/"+mode, func(t *testing.T) {
				st, err := profiles.OpenStore(profiles.StoreOptions{MemoryOnly: true})
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(config.Client{
					SOCKS5: "127.0.0.1:1080",
					Links:  []string{makeTestServerLink("NL", "192.0.2.1:443", 1), makeTestServerLink("nl", "192.0.2.2:443", 2)},
					Balance: config.Balance{Mode: mode, Pin: map[string]string{
						"example.org": "NL", "video.example.org": "nl", "www.video.example.org": "NL", "203.0.113.8": "nl",
					}},
				})
				if err != nil {
					t.Fatal(err)
				}
				var id string
				if path == "migration" {
					m, err := st.ImportAndSave(raw, profiles.ImportOptions{}, profiles.ModeDefaults{})
					if err != nil {
						t.Fatal(err)
					}
					id = m.ID
					if err = st.EnsureLibrary(); err != nil {
						t.Fatal(err)
					}
				} else {
					res, err := st.ImportBundle(raw, profiles.BundleImportOptions{})
					if err != nil {
						t.Fatal(err)
					}
					id = res.PrimaryProfileID
				}
				p, err := st.Load(id)
				if err != nil {
					t.Fatal(err)
				}
				cfg := routingcompile.BuildCoreRoutingConfig(p.Meta, core.SplitTunnelConfig{}, st.ListRuleSets())
				router, err := core.NewRouter(cfg, p.Meta.ServerNames...)
				if err != nil {
					t.Fatal(err)
				}
				for _, net := range []string{"tcp", "udp"} {
					for host, want := range map[string]string{
						"example.org": "NL", "shop.example.org": "NL", "video.example.org": "nl",
						"cdn.video.example.org": "nl", "www.video.example.org": "NL", "203.0.113.8": "nl",
					} {
						dec := router.Evaluate(core.RouteTarget{Host: host, Network: net, Port: 80})
						if dec.Action != core.ServerAction(want) {
							t.Errorf("%s %s got %s, want %s", net, host, dec.Action, want)
						}
					}
				}
			})
		}
	}
}
