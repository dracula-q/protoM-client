// Package subscriptions fetches, parses, synchronizes, and schedules remote
// protoM profile subscription feeds across desktop and mobile clients.
package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

const (
	// DefaultTimeout is the strict default HTTP timeout for fetching subscriptions.
	DefaultTimeout = 15 * time.Second
	// DefaultMaxBodyBytes is the maximum subscription response size (2 MiB).
	DefaultMaxBodyBytes int64 = 2 * 1024 * 1024
	// DefaultUserAgent is sent on subscription fetch requests.
	DefaultUserAgent = "protoM-client/1.0"

	maxRedirects = 10
)

var (
	// ErrInvalidURL is returned when a subscription URL is malformed or uses a
	// disallowed scheme (only http and https are permitted).
	ErrInvalidURL = errors.New("subscriptions: invalid or disallowed URL")
	// ErrBodyTooLarge is returned when a subscription payload exceeds MaxBodyBytes.
	ErrBodyTooLarge = errors.New("subscriptions: response body exceeds maximum allowed size")
	// ErrHTTPStatus is returned when the subscription server responds with a non-2xx status.
	ErrHTTPStatus = errors.New("subscriptions: unexpected HTTP status")
)

// Fetcher downloads remote subscription feeds with strict scheme allowlisting,
// size limits, timeouts, and URL credential redaction on errors.
type Fetcher struct {
	HTTPClient   *http.Client
	Timeout      time.Duration
	MaxBodyBytes int64
	UserAgent    string
}

// NewFetcher returns a Fetcher configured with safe defaults.
// If httpClient is nil, a fresh http.Client with DefaultTimeout is used.
func NewFetcher(httpClient *http.Client) *Fetcher {
	return &Fetcher{
		HTTPClient:   httpClient,
		Timeout:      DefaultTimeout,
		MaxBodyBytes: DefaultMaxBodyBytes,
		UserAgent:    DefaultUserAgent,
	}
}

// ValidateURL ensures rawURL is a valid http or https URL with a non-empty host.
func ValidateURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: URL is empty", ErrInvalidURL)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: scheme %q is not allowed (only http/https)", ErrInvalidURL, u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("%w: host is required", ErrInvalidURL)
	}
	return u, nil
}

// RedactURL reduces a subscription URL to its scheme and host only so userinfo,
// private path segments, query parameters, and fragments never leak into CLI/UI
// output, error messages, or logs.
func RedactURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return "[REDACTED]"
	}
	if u.Host != "" {
		return profiles.SanitizeText(u.Scheme + "://" + u.Host + "/[REDACTED]")
	}
	return profiles.SanitizeText(u.Scheme + "://[REDACTED]")
}

func isPrivateOrLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
	}
	return false
}

// Fetch downloads a subscription body and response headers from rawURL.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) ([]byte, http.Header, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	u, err := ValidateURL(rawURL)
	if err != nil {
		return nil, nil, err
	}

	timeout := DefaultTimeout
	maxBytes := DefaultMaxBodyBytes
	ua := DefaultUserAgent
	var baseClient *http.Client
	if f != nil {
		if f.Timeout > 0 {
			timeout = f.Timeout
		}
		if f.MaxBodyBytes > 0 {
			maxBytes = f.MaxBodyBytes
		}
		if strings.TrimSpace(f.UserAgent) != "" {
			ua = strings.TrimSpace(f.UserAgent)
		}
		baseClient = f.HTTPClient
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := http.Client{Timeout: timeout}
	if baseClient != nil {
		client = *baseClient
		if client.Timeout <= 0 || client.Timeout > timeout {
			client.Timeout = timeout
		}
	}
	initialIsLocal := isPrivateOrLocalHost(u.Hostname())
	prevRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("too many redirects")
		}
		targetU, err := ValidateURL(req.URL.String())
		if err != nil {
			return err
		}
		if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(targetU.Scheme, "https") {
			return fmt.Errorf("%w: refusing https to %s redirect downgrade", ErrInvalidURL, targetU.Scheme)
		}
		if !initialIsLocal && isPrivateOrLocalHost(targetU.Hostname()) {
			return fmt.Errorf("%w: refusing redirect to private or local address", ErrInvalidURL)
		}
		// net/http copies the previous URL, including path and query tokens.
		req.Header.Del("Referer")
		if prevRedirect != nil {
			return prevRedirect(req, via)
		}
		return nil
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("subscriptions: build request for %s: %s", RedactURL(rawURL), sanitizeFetchError(err, u))
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/plain, application/json;q=0.9, */*;q=0.1")

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("subscriptions: fetch %s: %s", RedactURL(rawURL), sanitizeFetchError(err, u))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("%w: %s returned HTTP %d", ErrHTTPStatus, RedactURL(rawURL), resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, maxBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, nil, fmt.Errorf("subscriptions: read %s: %s", RedactURL(rawURL), sanitizeFetchError(err, u))
	}
	if int64(len(body)) > maxBytes {
		return nil, nil, fmt.Errorf("%w: %s exceeded %d bytes", ErrBodyTooLarge, RedactURL(rawURL), maxBytes)
	}

	return body, resp.Header.Clone(), nil
}

func sanitizeFetchError(err error, u *url.URL) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	var secrets []string
	collectURLSecrets := func(target *url.URL) {
		if target == nil {
			return
		}
		if full := target.String(); full != "" {
			msg = strings.ReplaceAll(msg, full, RedactURL(full))
		}
		if target.User != nil {
			if user := target.User.Username(); user != "" {
				secrets = append(secrets, user, url.QueryEscape(user))
			}
			if pass, ok := target.User.Password(); ok && pass != "" {
				secrets = append(secrets, pass, url.QueryEscape(pass))
			}
		}
		if target.RawPath != "" && target.RawPath != "/" {
			secrets = append(secrets, target.RawPath)
		}
		if target.Path != "" && target.Path != "/" {
			secrets = append(secrets, target.Path)
		}
		if target.RawQuery != "" {
			secrets = append(secrets, target.RawQuery)
		}
		if target.Fragment != "" {
			secrets = append(secrets, target.Fragment)
		}
		for _, vals := range target.Query() {
			for _, v := range vals {
				if len(v) >= 3 {
					secrets = append(secrets, v, url.QueryEscape(v))
				}
			}
		}
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.URL != "" {
		msg = strings.ReplaceAll(msg, urlErr.URL, RedactURL(urlErr.URL))
		if parsed, perr := url.Parse(urlErr.URL); perr == nil {
			collectURLSecrets(parsed)
		}
	}
	collectURLSecrets(u)
	return profiles.SanitizeWithSecrets(msg, secrets...)
}

// SyncResult summarizes changes applied to the profile store during a subscription sync.
type SyncResult struct {
	Added        int
	Updated      int
	Changed      int
	Unchanged    int
	Removed      int
	Total        int
	ProfileIDs   []string
	ServerIDs    []string
	AddedNames   []string
	UpdatedNames []string
	RemovedNames []string
}

// FetchAndParseSubscription fetches sub.URL and parses the subscription feed
// without modifying the profile store.
func FetchAndParseSubscription(ctx context.Context, sub settings.SubscriptionMeta, fetcher *Fetcher) (*ParsedSubscription, error) {
	if strings.TrimSpace(sub.ID) == "" {
		return nil, errors.New("subscriptions: subscription ID is required")
	}
	if fetcher == nil {
		fetcher = NewFetcher(nil)
	}
	body, headers, err := fetcher.Fetch(ctx, sub.URL)
	if err != nil {
		return nil, err
	}
	return ParseSubscription(body, headers)
}

// SyncSubscription fetches and parses sub.URL, then synchronizes profiles owned
// by sub.ID in store.
//
// Guarantees:
//   - Existing profile IDs within sub.ID are preserved when matched by
//     (name + server), server address, or name, keeping SelectedProfileID valid.
//   - Profiles from sub.ID that disappeared from the feed are deleted.
//   - Manual profiles (SubscriptionID == "") and profiles belonging to other
//     subscriptions are NEVER modified or deleted.
func SyncSubscription(ctx context.Context, store *profiles.Store, sub settings.SubscriptionMeta, fetcher *Fetcher) (SyncResult, settings.SubscriptionMeta, error) {
	updatedSub := sub
	if store == nil {
		err := errors.New("subscriptions: profile store is required")
		updatedSub.LastError = err.Error()
		return SyncResult{}, updatedSub, err
	}
	if strings.TrimSpace(sub.ID) == "" {
		err := errors.New("subscriptions: subscription ID is required")
		updatedSub.LastError = err.Error()
		return SyncResult{}, updatedSub, err
	}
	parsed, err := FetchAndParseSubscription(ctx, sub, fetcher)
	if err != nil {
		updatedSub.LastError = profiles.RedactError(err)
		return SyncResult{}, updatedSub, err
	}
	return ApplyParsedSubscription(store, sub, parsed)
}

// ApplyParsedSubscription applies a previously fetched and parsed subscription
// feed to store for sub.ID.
func ApplyParsedSubscription(store *profiles.Store, sub settings.SubscriptionMeta, parsed *ParsedSubscription) (SyncResult, settings.SubscriptionMeta, error) {
	updatedSub := sub
	if store == nil {
		err := errors.New("subscriptions: profile store is required")
		updatedSub.LastError = err.Error()
		return SyncResult{}, updatedSub, err
	}
	if parsed == nil {
		err := errors.New("subscriptions: parsed subscription is required")
		updatedSub.LastError = err.Error()
		return SyncResult{}, updatedSub, err
	}
	subID := strings.TrimSpace(sub.ID)
	if subID == "" {
		err := errors.New("subscriptions: subscription ID is required")
		updatedSub.LastError = err.Error()
		return SyncResult{}, updatedSub, err
	}

	feedEntries := make([]profiles.SyncFeedEntry, len(parsed.Profiles))
	for i, fp := range parsed.Profiles {
		feedEntries[i] = profiles.SyncFeedEntry{
			Name: fp.Name,
			Raw:  fp.Raw,
		}
	}

	diff, serr := store.SyncSubscriptionFeed(subID, feedEntries)
	res := SyncResult{
		Added:        diff.Added,
		Updated:      diff.Updated,
		Changed:      diff.Changed,
		Unchanged:    diff.Unchanged,
		Removed:      diff.Removed,
		Total:        diff.Total,
		ProfileIDs:   diff.ProfileIDs,
		ServerIDs:    diff.ServerIDs,
		AddedNames:   diff.AddedNames,
		UpdatedNames: diff.UpdatedNames,
		RemovedNames: diff.RemovedNames,
	}
	if serr != nil {
		updatedSub.LastError = profiles.RedactError(serr)
		return res, updatedSub, fmt.Errorf("subscriptions: sync feed: %w", serr)
	}

	updatedSub.LastUpdated = time.Now().UTC()
	updatedSub.LastError = ""
	if parsed.Title != "" && strings.TrimSpace(updatedSub.Name) == "" {
		updatedSub.Name = parsed.Title
	}
	if parsed.UpdateIntervalHours > 0 && updatedSub.IntervalHours <= 0 {
		updatedSub.IntervalHours = parsed.UpdateIntervalHours
	}
	if parsed.HasUserinfo {
		updatedSub.Upload = parsed.Upload
		updatedSub.Download = parsed.Download
		updatedSub.Total = parsed.Total
		updatedSub.Expire = parsed.Expire
	}

	return res, updatedSub, nil
}

// MergeSyncMeta selectively merges sync-managed fields into cur without
// clobbering concurrent user edits (such as Name, URL, AutoUpdate, or an
// explicitly configured IntervalHours).
func MergeSyncMeta(cur *settings.SubscriptionMeta, updated settings.SubscriptionMeta, parsed *ParsedSubscription, syncErr error) {
	if cur == nil {
		return
	}
	if syncErr != nil {
		cur.LastError = updated.LastError
		return
	}
	if strings.TrimSpace(cur.Name) == "" && strings.TrimSpace(updated.Name) != "" {
		cur.Name = updated.Name
	}
	if cur.IntervalHours <= 0 && updated.IntervalHours > 0 {
		cur.IntervalHours = updated.IntervalHours
	}
	cur.LastUpdated = updated.LastUpdated
	cur.LastError = ""
	if parsed != nil && parsed.HasUserinfo {
		cur.Upload = updated.Upload
		cur.Download = updated.Download
		cur.Total = updated.Total
		cur.Expire = updated.Expire
	}
}
