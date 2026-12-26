package tunnel

import (
	"net/netip"
	"testing"

	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/internal/balance"
)

type nameTestDatagrams struct{}

func (nameTestDatagrams) Lost() <-chan struct{}       { return nil }
func (nameTestDatagrams) Close() error                { return nil }
func (nameTestDatagrams) Send(mux.Addr, []byte) error { return nil }

func TestUDPServerAssociationCase(t *testing.T) {
	st := &Stack{}
	st.cfg.DialUDPServer = func(name string, _ func(mux.Addr, []byte)) (balance.Datagrams, string, error) {
		return nameTestDatagrams{}, name, nil
	}
	table := newUDPTable(st)
	defer table.closeAll()
	client := netip.MustParseAddrPort("192.0.2.1:12345")
	for _, name := range []string{"NL", "nl", "NL"} {
		assoc, err := table.getOrCreateAssoc(client, name)
		if err != nil {
			t.Fatal(err)
		}
		if assoc.serverName != name {
			t.Fatalf("got association for %s instead of %s", assoc.serverName, name)
		}
	}
	if len(table.assocs) != 2 {
		t.Fatalf("expected two associations, got %d", len(table.assocs))
	}
}
