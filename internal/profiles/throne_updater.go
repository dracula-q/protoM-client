package profiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// ThroneRouteProfilesBaseURL is the verified upstream branch holding Profile_Russia/Iran/China indexes.
	ThroneRouteProfilesBaseURL = "https://raw.githubusercontent.com/throneproj/routeprofiles/profile"
)

// ThroneCountryIndexURL returns the HTTPS URL for a Throne country route index ("russia", "iran", "china").
func ThroneCountryIndexURL(country string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(country)) {
	case "ru", "russia":
		return ThroneRouteProfilesBaseURL + "/Profile_Russia", nil
	case "ir", "iran":
		return ThroneRouteProfilesBaseURL + "/Profile_Iran", nil
	case "cn", "china":
		return ThroneRouteProfilesBaseURL + "/Profile_China", nil
	default:
		return "", fmt.Errorf("%w: unsupported Throne country index %q", ErrInvalidThronePayload, SanitizeText(country))
	}
}

// ThroneIndexSyncOptions configures Level-1 Throne profile index syncing (R3).
type ThroneIndexSyncOptions struct {
	IndexURL   string // optional override (e.g., local test HTTPS server)
	HTTPClient *http.Client
	Timeout    time.Duration
	MaxBytes   int64
	Mirror     string
	UserAgent  string
	Now        func() time.Time
}

// ThroneIndexedProfile summarizes one decoded remote profile entry discovered during Level-1 sync.
type ThroneIndexedProfile struct {
	Name                string   `json:"name"`
	RedactedURL         string   `json:"redacted_url"`
	DefaultOutbound     string   `json:"default_outbound,omitempty"`
	HasDefaultOutbound  bool     `json:"has_default_outbound"`
	RuleCount           int      `json:"rule_count"`
	RuleSetDependencies []string `json:"rule_set_dependencies,omitempty"`
	HandlesDNS          bool     `json:"handles_dns,omitempty"`
	HandlesPrivateIP    bool     `json:"handles_private_ip,omitempty"`
	UnsupportedFeatures []string `json:"unsupported_features,omitempty"`
	Error               string   `json:"error,omitempty"`
}

// ThroneIndexSyncResult reports the outcome of a Level-1 Throne profile index sync (R3).
type ThroneIndexSyncResult struct {
	Country   string                 `json:"country"`
	FetchedAt time.Time              `json:"fetched_at"`
	Profiles  []ThroneIndexedProfile `json:"profiles"`
}

func fetchRawBoundedHTTPS(ctx context.Context, rawURL string, opts ThroneIndexSyncOptions) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	origU, err := ValidateRemoteRuleSetURL(rawURL)
	if err != nil {
		return nil, err
	}
	rewritten := RewriteRuleSetMirrorURL(rawURL, opts.Mirror)
	fetchU, err := ValidateRemoteRuleSetURL(rewritten)
	if err != nil {
		return nil, err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultRemoteRuleSetTimeout
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 || maxBytes > maxThronePayloadBytes {
		maxBytes = maxThronePayloadBytes
	}
	ua := strings.TrimSpace(opts.UserAgent)
	if ua == "" {
		ua = DefaultRemoteRuleSetUserAgent
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := http.Client{Timeout: timeout}
	if opts.HTTPClient != nil {
		client = *opts.HTTPClient
		if client.Timeout <= 0 || client.Timeout > timeout {
			client.Timeout = timeout
		}
	}
	initialIsLocal := isPrivateOrLocalRuleSetHost(fetchU.Hostname())
	if opts.HTTPClient == nil && initialIsLocal {
		return nil, fmt.Errorf("%w: refusing private or local Throne host", ErrInvalidRuleSetURL)
	}
	prevRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRemoteRuleSetRedirects {
			return errors.New("too many redirects")
		}
		targetU, verr := ValidateRemoteRuleSetURL(req.URL.String())
		if verr != nil {
			return verr
		}
		if !initialIsLocal && isPrivateOrLocalRuleSetHost(targetU.Hostname()) {
			return fmt.Errorf("%w: refusing redirect to private or local address", ErrInvalidRuleSetURL)
		}
		req.Header.Del("Referer")
		if prevRedirect != nil {
			return prevRedirect(req, via)
		}
		return nil
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fetchU.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("profiles: build Throne request: %s", sanitizeRuleSetFetchErr(err, origU, fetchU))
	}
	req.Header.Set("User-Agent", ua)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("profiles: fetch Throne index %s: %s", RedactRuleSetURL(rawURL), sanitizeRuleSetFetchErr(err, origU, fetchU))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: %s returned HTTP %d", ErrRuleSetHTTPStatus, RedactRuleSetURL(rawURL), resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("profiles: read Throne payload: %s", sanitizeRuleSetFetchErr(err, origU, fetchU))
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("%w: Throne payload exceeded %d bytes", ErrRuleSetTooLarge, maxBytes)
	}
	return body, nil
}

// FetchThroneCountryIndex performs Level-1 Throne profile index discovery:
// fetches the country's `throne://remoteroute/` list, safely decodes each referenced
// `throne://route/` or `.json` profile (depth 1, no recursion, no URI execution),
// and returns the discovered profile definitions and rule-set dependencies (R3).
func FetchThroneCountryIndex(ctx context.Context, country string, opts ThroneIndexSyncOptions) (ThroneIndexSyncResult, error) {
	indexURL := strings.TrimSpace(opts.IndexURL)
	if indexURL == "" {
		var err error
		indexURL, err = ThroneCountryIndexURL(country)
		if err != nil {
			return ThroneIndexSyncResult{}, err
		}
	}
	rawIndex, err := fetchRawBoundedHTTPS(ctx, indexURL, opts)
	if err != nil {
		return ThroneIndexSyncResult{}, err
	}
	refs, err := DecodeThroneRemoteRouteList(string(rawIndex))
	if err != nil {
		return ThroneIndexSyncResult{}, err
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	res := ThroneIndexSyncResult{
		Country:   strings.ToLower(strings.TrimSpace(country)),
		FetchedAt: nowFn().UTC(),
		Profiles:  make([]ThroneIndexedProfile, 0, len(refs)),
	}

	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		item := ThroneIndexedProfile{
			Name:        ref.Name,
			RedactedURL: RedactRuleSetURL(ref.URL),
		}
		rawProf, ferr := fetchRawBoundedHTTPS(ctx, ref.URL, opts)
		if ferr != nil {
			item.Error = RedactError(ferr)
			res.Profiles = append(res.Profiles, item)
			continue
		}
		decoded, derr := DecodeThroneRouteProfile(rawProf)
		if derr != nil {
			item.Error = RedactError(derr)
			res.Profiles = append(res.Profiles, item)
			continue
		}
		item.DefaultOutbound = decoded.DefaultOutbound
		item.HasDefaultOutbound = decoded.HasDefaultOutbound
		item.RuleCount = len(decoded.Rules)
		item.RuleSetDependencies = slices.Clone(decoded.RuleSetDependencies)
		item.HandlesDNS = decoded.HandlesDNS
		item.HandlesPrivateIP = decoded.HandlesPrivateIP
		item.UnsupportedFeatures = slices.Clone(decoded.UnsupportedFeatures)
		res.Profiles = append(res.Profiles, item)
	}
	return res, nil
}

// SyncThroneProfileIndex runs Level-1 profile index discovery for country without
// mutating any local user edits, disabled flags, or profile server configurations (R3).
func (s *Store) SyncThroneProfileIndex(ctx context.Context, country string, opts ThroneIndexSyncOptions) (ThroneIndexSyncResult, error) {
	return FetchThroneCountryIndex(ctx, country, opts)
}

// RuleSetUpdateSummary reports one RuleSet's outcome during a batch Level-2 content update.
type RuleSetUpdateSummary struct {
	RuleSetID string `json:"rule_set_id"`
	Updated   bool   `json:"updated"`
	Skipped   bool   `json:"skipped,omitempty"`
	Entries   int    `json:"entries,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	Error     string `json:"error,omitempty"`
}

// UpdateAllRuleSetsContent runs Level-2 content updates across all remote/built-in RuleSets
// that have remote URLs configured. Respects opts.Background (never overwrites LocalEdited
// sets and never auto-enables disabled sets; keeps previous valid version on error) (R3).
func (s *Store) UpdateAllRuleSetsContent(ctx context.Context, opts RemoteRuleSetFetchOptions) []RuleSetUpdateSummary {
	sets := s.ListRuleSets()
	var results []RuleSetUpdateSummary
	for _, rs := range sets {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if len(rs.SourceParts) == 0 && len(rs.EffectiveRemoteURLs()) == 0 {
			continue
		}
		if opts.Background && (rs.LocalEdited || rs.GloballyDisabled) {
			results = append(results, RuleSetUpdateSummary{
				RuleSetID: rs.ID,
				Skipped:   true,
				Entries:   rs.EntryCount(),
			})
			continue
		}
		saved, prev, err := s.UpdateRemoteRuleSetWithOptions(ctx, rs.ID, opts)
		if err != nil {
			results = append(results, RuleSetUpdateSummary{
				RuleSetID: rs.ID,
				Error:     RedactError(err),
			})
			continue
		}
		bytesFetched := 0
		if prev != nil {
			bytesFetched = prev.BytesFetched
		}
		results = append(results, RuleSetUpdateSummary{
			RuleSetID: rs.ID,
			Updated:   prev != nil,
			Entries:   saved.EntryCount(),
			Bytes:     bytesFetched,
		})
	}
	return results
}

// RuleSetUpdateScheduler provides opt-in periodic Level-2 RuleSet content updates (R3).
// It stays completely idle unless explicitly enabled by the user.
type RuleSetUpdateScheduler struct {
	store    *Store
	interval time.Duration
	opts     RemoteRuleSetFetchOptions
	onUpdate func([]RuleSetUpdateSummary)

	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
	done    chan struct{}
}

// NewRuleSetUpdateScheduler creates an opt-in background scheduler for Level-2 RuleSet updates.
func NewRuleSetUpdateScheduler(store *Store, interval time.Duration, opts RemoteRuleSetFetchOptions, onUpdate func([]RuleSetUpdateSummary)) *RuleSetUpdateScheduler {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	opts.Background = true
	return &RuleSetUpdateScheduler{
		store:    store,
		interval: interval,
		opts:     opts,
		onUpdate: onUpdate,
	}
}

// Start begins opt-in periodic updates until Stop or parent ctx cancellation.
func (sc *RuleSetUpdateScheduler) Start(ctx context.Context) {
	if sc == nil || sc.store == nil {
		return
	}
	sc.mu.Lock()
	if sc.running {
		sc.mu.Unlock()
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	sc.cancel = cancel
	sc.done = make(chan struct{})
	sc.running = true
	sc.mu.Unlock()

	go func() {
		defer close(sc.done)
		ticker := time.NewTicker(sc.interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				res := sc.store.UpdateAllRuleSetsContent(runCtx, sc.opts)
				if sc.onUpdate != nil {
					sc.onUpdate(res)
				}
			}
		}
	}()
}

// Stop halts the background scheduler cleanly.
func (sc *RuleSetUpdateScheduler) Stop() {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	if !sc.running {
		sc.mu.Unlock()
		return
	}
	cancel := sc.cancel
	done := sc.done
	sc.running = false
	sc.mu.Unlock()

	cancel()
	<-done
}
