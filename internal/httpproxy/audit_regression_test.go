package httpproxy

import (
	"bufio"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

func TestCheckAuthCaseInsensitiveBasicScheme(t *testing.T) {
	srv := New(Config{Username: "alice", Password: "secret"})
	creds := base64.StdEncoding.EncodeToString([]byte("alice:secret"))
	for _, scheme := range []string{"Basic", "basic", "BASIC", "bAsIc"} {
		req, _ := http.ReadRequest(bufio.NewReader(strings.NewReader(
			"GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\nProxy-Authorization: " + scheme + " " + creds + "\r\n\r\n",
		)))
		if !srv.checkAuth(req) {
			t.Errorf("checkAuth rejected valid %q scheme", scheme)
		}
	}
	reqBad, _ := http.ReadRequest(bufio.NewReader(strings.NewReader(
		"GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\nProxy-Authorization: Bearer " + creds + "\r\n\r\n",
	)))
	if srv.checkAuth(reqBad) {
		t.Error("checkAuth accepted Bearer scheme")
	}
}
