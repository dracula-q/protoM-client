package socks5

import (
	"io"
	"net"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
)

func TestSOCKS5UsernamePasswordAuth(t *testing.T) {
	s := New(Config{
		Listen:   "127.0.0.1:0",
		Username: "alice",
		Password: "secret",
		Dial: func(mux.Addr, []byte) (*mux.Stream, error) {
			return nil, mux.ErrRefused
		},
	})
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	defer s.Close()

	// 1. Client offering only no-auth must get 0xFF.
	c1, err := net.DialTimeout("tcp", s.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c1.SetDeadline(time.Now().Add(time.Second))
	c1.Write([]byte{5, 1, 0x00})
	rep := make([]byte, 2)
	if _, err := io.ReadFull(c1, rep); err != nil || rep[0] != 5 || rep[1] != 0xFF {
		t.Fatalf("no-auth reply = %x, %v; want 05ff", rep, err)
	}

	// 2. Wrong password must get auth failure 0x01 0x01.
	c2, err := net.DialTimeout("tcp", s.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	c2.SetDeadline(time.Now().Add(time.Second))
	c2.Write([]byte{5, 2, 0x00, 0x02})
	if _, err := io.ReadFull(c2, rep); err != nil || rep[1] != 0x02 {
		t.Fatalf("method reply = %x, %v", rep, err)
	}
	c2.Write([]byte{1, 5, 'a', 'l', 'i', 'c', 'e', 5, 'w', 'r', 'o', 'n', 'g'})
	if _, err := io.ReadFull(c2, rep); err != nil || rep[0] != 1 || rep[1] != 1 {
		t.Fatalf("bad auth reply = %x, %v; want 0101", rep, err)
	}

	// 3. Valid credentials must succeed (0x01 0x00) and reach CONNECT.
	c3, err := net.DialTimeout("tcp", s.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c3.Close()
	c3.SetDeadline(time.Now().Add(time.Second))
	c3.Write([]byte{5, 1, 0x02})
	if _, err := io.ReadFull(c3, rep); err != nil || rep[1] != 0x02 {
		t.Fatalf("method reply = %x, %v", rep, err)
	}
	c3.Write([]byte{1, 5, 'a', 'l', 'i', 'c', 'e', 6, 's', 'e', 'c', 'r', 'e', 't'})
	if _, err := io.ReadFull(c3, rep); err != nil || rep[0] != 1 || rep[1] != 0 {
		t.Fatalf("good auth reply = %x, %v; want 0100", rep, err)
	}
	// Send CONNECT to verify it proceeds to Dial (which returns ErrRefused -> 0x01).
	c3.Write([]byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80})
	connRep := make([]byte, 10)
	if _, err := io.ReadFull(c3, connRep); err != nil || connRep[0] != 5 || connRep[1] != 0x01 {
		t.Fatalf("connect reply = %x, %v", connRep, err)
	}
}
