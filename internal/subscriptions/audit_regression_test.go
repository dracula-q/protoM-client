package subscriptions

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

func TestParseSubscriptionNullConfigDoesNotPanic(t *testing.T) {
	body := `{"title":"NullCfg","profiles":[{"name":"bad","config":null},{"name":"bad2","config":123}]}`
	_, err := ParseSubscription([]byte(body), nil)
	if err == nil {
		t.Fatal("expected error for invalid non-object config entries, got nil")
	}
}

func TestFetcherBlocksHTTPSDowngradeAndPublicToLoopbackRedirect(t *testing.T) {
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer plainSrv.Close()

	// HTTPS server redirecting to HTTP server (downgrade).
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plainSrv.URL+"/downgraded", http.StatusFound)
	}))
	defer tlsSrv.Close()

	f := NewFetcher(tlsSrv.Client())
	_, _, err := f.Fetch(context.Background(), tlsSrv.URL+"/sub")
	if err == nil || !strings.Contains(err.Error(), "refusing https to http") {
		t.Fatalf("expected https->http downgrade rejection, got: %v", err)
	}

	// Simulate public-origin request redirected to loopback via custom RoundTripper.
	rt := auditRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "public.example" {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://127.0.0.1/internal"}},
				Body:       http.NoBody,
				Request:    req,
			}, nil
		}
		t.Fatalf("fetcher followed redirect to loopback host: %s", req.URL.String())
		return nil, errors.New("unexpected")
	})
	f2 := NewFetcher(&http.Client{Transport: rt})
	_, _, err = f2.Fetch(context.Background(), "https://public.example/sub")
	if err == nil || !strings.Contains(err.Error(), "private or local") {
		t.Fatalf("expected public->loopback redirect rejection, got: %v", err)
	}
}

type auditRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn auditRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestSchedulerCloseWaitsAndPreservesConcurrentSettingsEdits(t *testing.T) {
	store, err := profiles.OpenStore(profiles.StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	sStore, err := settings.Open("", true)
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	validLink := testLink("Node1", "198.51.100.10:443", 0x33).String()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(validLink + "\n"))
	}))
	defer srv.Close()

	_, err = sStore.Update(func(s *settings.Settings) error {
		s.Subscriptions = []settings.SubscriptionMeta{{
			ID:            "sub-1",
			Name:          "Original Name",
			URL:           srv.URL,
			AutoUpdate:    false,
			IntervalHours: 6,
		}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	sched, err := NewScheduler(SchedulerOptions{
		Settings:     sStore,
		Profiles:     store,
		Fetcher:      NewFetcher(srv.Client()),
		TickInterval: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sched.Close()

	syncDone := make(chan error, 1)
	go func() {
		_, _, serr := sched.TriggerNow(context.Background(), "sub-1")
		syncDone <- serr
	}()

	<-started
	// Rename subscription concurrently while sync is in-flight.
	_, err = sStore.Update(func(s *settings.Settings) error {
		s.Subscriptions[0].Name = "Renamed By User"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	close(release)

	if serr := <-syncDone; serr != nil {
		t.Fatalf("TriggerNow failed: %v", serr)
	}
	got := sStore.Get().Subscriptions[0]
	if got.Name != "Renamed By User" {
		t.Fatalf("concurrent rename was clobbered by sync: got %q, want %q", got.Name, "Renamed By User")
	}
}
