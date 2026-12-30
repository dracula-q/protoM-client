package mobile

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func TestExtendedJSONPreviewValidationAndCommit(t *testing.T) {
	c := newTestController(t)
	a := makeValidTestLink(t, "NL", "192.0.2.1:443")
	b := makeValidTestLink(t, "nl", "192.0.2.2:443")
	raw := []byte(fmt.Sprintf(`{"name":"Travel","links":[%q,%q],"balance":{"mode":"site","pin":{"example.org":"NL","video.example.org":"nl"}},
		"default_route_action":"block","routing_rules":[{"enabled":true,"match_type":"domain","value":"other.test","action":"server","server_name":"NL"}],
		"app_split":{"mode":"exclude","apps":["com.example.demo"]},"block_quic":false,"disable_udp":true,"rotation":{"sec":300}}`, a, b))
	for _, preview := range []string{c.PreviewImportSyntaxJSON(raw, false), c.PreviewImportJSON(raw, false)} {
		var p mobileImportPreview
		if err := json.Unmarshal([]byte(preview), &p); err != nil || !p.OK || p.ServerCount != 2 {
			t.Fatalf("unexpected preview: %+v", p)
		}
	}
	var v core.ValidationResult
	if err := json.Unmarshal([]byte(c.ValidateProfile(raw)), &v); err != nil || !v.Valid || v.Summary.Name != "Travel" || v.Summary.BlockQUIC || !v.Summary.DisableUDP {
		t.Fatalf("invalid summary: %+v", v)
	}
	var res importResult
	if err := json.Unmarshal([]byte(c.ImportProfile("", raw)), &res); err != nil || !res.OK || res.Profile == nil {
		t.Fatalf("import failed: %s", res.Error)
	}
	p, err := c.store.Load(res.Profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Meta.Name != "Travel" || p.Meta.DefaultRouteAction != profiles.RouteActionProxy || len(p.Meta.RoutingRules) != 3 || len(p.Meta.AppSplit.Apps) != 1 || p.Config.Rotation.Sec != 300 || p.Config.QUICBlocked() || !p.Config.DisableUDP {
		t.Fatal("extended profile fields did not survive load")
	}
	r := p.Meta.RoutingRules
	if r[0].ServerID != p.Meta.ServerIDs[1] || r[1].ServerID != p.Meta.ServerIDs[0] || r[2].ServerID != p.Meta.ServerIDs[0] {
		t.Fatalf("wrong targets: %+v", r)
	}
	for _, tc := range []struct {
		extra string
		code  profiles.ErrorCode
	}{
		{`"unknown_extra":1`, profiles.CodeUnknownField},
		{`"name":"one","name":"two"`, profiles.CodeDuplicateKey},
		{`"socks5":"0.0.0.0:1080"`, profiles.CodeExternalListen},
	} {
		input := []byte(fmt.Sprintf(`{%s,"links":[%q]}`, tc.extra, a))
		for _, s := range []string{c.ValidateProfile(input), c.ImportProfile("", input)} {
			if !strings.Contains(s, `"code":"`+string(tc.code)+`"`) || strings.Contains(s, a) {
				t.Errorf("validation or commit of %s did not safely return %s", tc.extra, tc.code)
			}
		}
	}
	if len(c.store.List()) != 1 {
		t.Fatal("failed imports modified profiles")
	}
}
