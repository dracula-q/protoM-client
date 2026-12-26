package updater

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRedirectKeepsTokenOutOfReferer(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != "" {
			t.Error("original URL leaked in Referer")
		}
		w.Write([]byte("ok"))
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer origin.Close()
	url := origin.URL + "/sub/secret?token=private"
	client := (&Checker{}).httpClient(5 * time.Second)
	resp, err := client.Get(url)
	if err == nil {
		resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
}
