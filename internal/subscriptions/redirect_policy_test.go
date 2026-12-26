package subscriptions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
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
	_, _, err := NewFetcher(nil).Fetch(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
}
