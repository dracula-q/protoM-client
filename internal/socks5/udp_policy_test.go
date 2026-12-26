package socks5

import (
	"io"
	"net"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
)

func TestUDPAssociatePinsOwnerPort(t *testing.T) {
	assoc := &fakeAssoc{sent: make(chan mux.Addr, 8), closed: make(chan struct{})}
	srv := New(Config{Listen: "127.0.0.1:0", UDP: func(recv func(mux.Addr, []byte)) (Association, error) {
		assoc.recv = recv
		return assoc, nil
	}})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = c.Write([]byte{5, 1, 0, 5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	var resp [12]byte
	if _, err = io.ReadFull(c, resp[:]); err != nil || resp[3] != 0 {
		t.Fatalf("associate %x: %v", resp, err)
	}
	relay := &net.UDPAddr{IP: net.IP(resp[6:10]), Port: int(resp[10])<<8 | int(resp[11])}
	dial := func() *net.UDPConn {
		u, err := net.DialUDP("udp", nil, relay)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { u.Close() })
		return u
	}
	owner, other := dial(), dial()
	packet, err := packUDP(mux.Addr{ATYP: 1, Host: "192.0.2.1", Port: 53}, []byte("echo"))
	if err != nil {
		t.Fatal(err)
	}
	exchange := func(u *net.UDPConn, wait time.Duration) error {
		t.Helper()
		u.SetDeadline(time.Now().Add(wait))
		if _, err := u.Write(packet); err != nil {
			t.Fatal(err)
		}
		_, err := u.Read(make([]byte, 128))
		return err
	}
	if err := exchange(owner, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if err, ok := exchange(other, 250*time.Millisecond).(net.Error); !ok || !err.Timeout() {
		t.Fatalf("second sender not rejected: %v", err)
	}
	if err := exchange(owner, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(assoc.sent) != 2 {
		t.Fatal("unexpected forwarded datagram")
	}
}
