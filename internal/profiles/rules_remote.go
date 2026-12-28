package profiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	// DefaultRemoteRuleSetTimeout bounds manual HTTPS RuleSet fetch latency per source URL.
	DefaultRemoteRuleSetTimeout = 20 * time.Second
	// DefaultRemoteRuleSetMaxBytes caps each remote RuleSet file download at 16 MiB.
	DefaultRemoteRuleSetMaxBytes int64 = 16 * 1024 * 1024
	// MaxRemoteRuleSetEntries bounds parsed entry counts from untrusted remote lists.
	MaxRemoteRuleSetEntries = 500000
	// DefaultRemoteRuleSetUserAgent is sent on manual remote RuleSet fetches.
	DefaultRemoteRuleSetUserAgent = "protoM-ruleset/1.0"

	maxRemoteRuleSetRedirects   = 5
	maxRemoteRuleSetDiffSamples = 20
)

var (
	// ErrInvalidRuleSetURL is returned when a remote RuleSet URL is empty, malformed,
	// or uses a non-HTTPS scheme.
	ErrInvalidRuleSetURL = errors.New("profiles: remote rule set URL must use https:// with a valid host")
	// ErrRuleSetTooLarge is returned when a remote RuleSet exceeds MaxBytes or MaxEntries.
	ErrRuleSetTooLarge = errors.New("profiles: remote rule set exceeds maximum allowed size")
	// ErrRuleSetHTTPStatus is returned when the remote HTTPS server returns a non-2xx status.
	ErrRuleSetHTTPStatus = errors.New("profiles: remote rule set server returned unexpected HTTP status")
	// ErrRuleSetInvalidPayload is returned when a remote RuleSet payload is empty or invalid.
	ErrRuleSetInvalidPayload = errors.New("profiles: remote rule set payload is empty or contains invalid entries")
)

// RemoteRuleSetFetchOptions configures bounded HTTPS fetching for manual/scheduled RuleSet updates.
type RemoteRuleSetFetchOptions struct {
	HTTPClient *http.Client
	Timeout    time.Duration
	MaxBytes   int64
	MaxEntries int
	UserAgent  string
	Mirror     string // "direct", "jsdelivr_fastly", or "jsdelivr_cf"
	// Background marks an automatic scheduled update so locally edited RuleSets
	// are preserved and disabled sets are never auto-enabled (R3).
	Background bool
	// Now optionally overrides time.Now for deterministic tests.
	Now func() time.Time
}

// RemoteRuleSetDiff summarizes entry-level additions and removals between an
// existing RuleSet and a newly fetched remote payload before applying changes.
type RemoteRuleSetDiff struct {
	AddedDomains    int      `json:"added_domains"`
	RemovedDomains  int      `json:"removed_domains"`
	AddedSuffixes   int      `json:"added_suffixes"`
	RemovedSuffixes int      `json:"removed_suffixes"`
	AddedKeywords   int      `json:"added_keywords"`
	RemovedKeywords int      `json:"removed_keywords"`
	AddedCIDRs      int      `json:"added_cidrs"`
	RemovedCIDRs    int      `json:"removed_cidrs"`
	TotalAdded      int      `json:"total_added"`
	TotalRemoved    int      `json:"total_removed"`
	UnchangedCount  int      `json:"unchanged_count"`
	SampleAdded     []string `json:"sample_added,omitempty"`
	SampleRemoved   []string `json:"sample_removed,omitempty"`
}

// HasChanges reports whether the remote payload adds or removes any entries.
func (d RemoteRuleSetDiff) HasChanges() bool {
	return d.TotalAdded > 0 || d.TotalRemoved > 0
}

// RemoteRuleSetPreview holds the validated candidate RuleSet and diff preview
// produced by PreviewRemoteRuleSetUpdate without mutating Store state.
type RemoteRuleSetPreview struct {
	RuleSetID             string            `json:"rule_set_id,omitempty"`
	RemoteURL             string            `json:"remote_url"`
	RemoteURLs            []string          `json:"remote_urls,omitempty"`
	RedactedURL           string            `json:"redacted_url"`
	RedactedURLs          []string          `json:"redacted_urls,omitempty"`
	FetchedAt             time.Time         `json:"fetched_at"`
	BytesFetched          int               `json:"bytes_fetched"`
	SourceVersion         string            `json:"source_version,omitempty"`
	SourceLicense         string            `json:"source_license,omitempty"`
	PreviousCount         int               `json:"previous_count"`
	NextCount             int               `json:"next_count"`
	DuplicatesCount       int               `json:"duplicates_count,omitempty"`
	UnsupportedPredicates []string          `json:"unsupported_predicates,omitempty"`
	Entries               RuleSetEntries    `json:"entries"`
	Diff                  RemoteRuleSetDiff `json:"diff"`
	Candidate             RuleSet           `json:"candidate"`
}

// RewriteRuleSetMirrorURL rewrites https://raw.githubusercontent.com/<owner>/<repo>/<branch>/<path>
// to the requested jsDelivr CDN mirror ("jsdelivr_fastly" -> fastly.jsdelivr.net,
// "jsdelivr_cf" -> testingcf.jsdelivr.net), leaving "direct" and non-GitHub URLs intact.
func RewriteRuleSetMirrorURL(rawURL, mirror string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	var mirrorHost string
	switch strings.ToLower(strings.TrimSpace(mirror)) {
	case "", "direct", "github":
		return trimmed
	case "jsdelivr_fastly", "fastly":
		mirrorHost = "fastly.jsdelivr.net"
	case "jsdelivr_cf", "cf", "cloudflare", "testingcf":
		mirrorHost = "testingcf.jsdelivr.net"
	default:
		return trimmed
	}

	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "raw.githubusercontent.com") {
		return trimmed
	}
	if port := u.Port(); port != "" && port != "443" {
		return trimmed
	}
	escapedPath := strings.TrimPrefix(u.EscapedPath(), "/")
	head := strings.SplitN(escapedPath, "/", 3)
	if len(head) < 3 || head[0] == "" || head[1] == "" || head[2] == "" {
		return trimmed
	}
	owner, repo, rest := head[0], head[1], head[2]
	switch {
	case strings.HasPrefix(rest, "refs/heads/"):
		rest = strings.TrimPrefix(rest, "refs/heads/")
	case strings.HasPrefix(rest, "refs/tags/"):
		rest = strings.TrimPrefix(rest, "refs/tags/")
	}
	refAndPath := strings.SplitN(rest, "/", 2)
	if len(refAndPath) < 2 || refAndPath[0] == "" || refAndPath[1] == "" {
		return trimmed
	}
	rewritten := "https://" + mirrorHost + "/gh/" + owner + "/" + repo + "@" + refAndPath[0] + "/" + refAndPath[1]
	if u.RawQuery != "" {
		rewritten += "?" + u.RawQuery
	}
	return rewritten
}

// ValidateRemoteRuleSetURL enforces strict HTTPS-only URLs with a non-empty host.
func ValidateRemoteRuleSetURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: URL is empty", ErrInvalidRuleSetURL)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidRuleSetURL)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, fmt.Errorf("%w: scheme %q is not allowed (strict https:// required)", ErrInvalidRuleSetURL, SanitizeText(u.Scheme))
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return nil, fmt.Errorf("%w: host is required", ErrInvalidRuleSetURL)
	}
	return u, nil
}

// RedactRuleSetURL strips userinfo, query parameters, fragments, and private path
// tokens from a RuleSet URL for safe logging and error messages.
func RedactRuleSetURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return "[REDACTED]"
	}
	if u.Host != "" {
		host := u.Hostname()
		if port := u.Port(); port != "" {
			host = host + ":" + port
		}
		return SanitizeText(strings.ToLower(u.Scheme) + "://" + host + "/[REDACTED]")
	}
	return SanitizeText(strings.ToLower(u.Scheme) + "://[REDACTED]")
}

var cgnatRuleSetPrefix = netip.MustParsePrefix("100.64.0.0/10")

func isPrivateOrLocalRuleSetHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	h = strings.TrimRight(h, ".")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() ||
			cgnatRuleSetPrefix.Contains(ip)
	}
	return false
}

func sanitizeRuleSetFetchErr(err error, urls ...*url.URL) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	var secrets []string
	collect := func(target *url.URL) {
		if target == nil {
			return
		}
		if full := target.String(); full != "" {
			msg = strings.ReplaceAll(msg, full, RedactRuleSetURL(full))
		}
		if target.User != nil {
			if user := target.User.Username(); user != "" {
				secrets = append(secrets, user, url.QueryEscape(user))
			}
			if pass, ok := target.User.Password(); ok && pass != "" {
				secrets = append(secrets, pass, url.QueryEscape(pass))
			}
		}
		if target.RawQuery != "" {
			secrets = append(secrets, target.RawQuery)
		}
		if target.Fragment != "" {
			secrets = append(secrets, target.Fragment)
		}
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.URL != "" {
		msg = strings.ReplaceAll(msg, urlErr.URL, RedactRuleSetURL(urlErr.URL))
		if parsed, perr := url.Parse(urlErr.URL); perr == nil {
			collect(parsed)
		}
	}
	for _, u := range urls {
		collect(u)
	}
	return SanitizeWithSecrets(msg, secrets...)
}

// stringOrSlice unmarshals either a JSON string ("ru") or a JSON string slice (["ru", "su"])
// as used across sing-box source rule-sets (MetaCubeX geosite/geoip JSON).
type stringOrSlice []string

func (s *stringOrSlice) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = nil
		return nil
	}
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return err
		}
		*s = []string{single}
		return nil
	}
	var multi []string
	if err := json.Unmarshal(trimmed, &multi); err != nil {
		return err
	}
	*s = multi
	return nil
}

type jsonRuleSetPayload struct {
	Version        any           `json:"version,omitempty"`
	License        string        `json:"license,omitempty"`
	Domains        stringOrSlice `json:"domains,omitempty"`
	Suffixes       stringOrSlice `json:"suffixes,omitempty"`
	DomainSuffixes stringOrSlice `json:"domain_suffixes,omitempty"`
	Keywords       stringOrSlice `json:"keywords,omitempty"`
	DomainKeywords stringOrSlice `json:"domain_keywords,omitempty"`
	CIDRs          stringOrSlice `json:"cidrs,omitempty"`
	IPCIDRs        stringOrSlice `json:"ip_cidr,omitempty"`
	Rules          []struct {
		Domain        stringOrSlice `json:"domain,omitempty"`
		DomainSuffix  stringOrSlice `json:"domain_suffix,omitempty"`
		DomainKeyword stringOrSlice `json:"domain_keyword,omitempty"`
		IPCIDR        stringOrSlice `json:"ip_cidr,omitempty"`
		Invert        bool          `json:"invert,omitempty"`
	} `json:"rules,omitempty"`
}

// ParseRuleSetPayload parses a RuleSet file or remote response payload in any supported
// format: binary sing-box .srs (v1..v4), sing-box / protoM JSON source (.json), or
// plain-text / Re:filter / Throne / Clash line lists (.txt, .lst).
func ParseRuleSetPayload(raw []byte) (RuleSetLineReport, error) {
	return parseRemoteRuleSetPayload(raw)
}

func parseRemoteRuleSetPayload(raw []byte) (RuleSetLineReport, error) {
	// Check binary .srs magic BEFORE trimming trailing whitespace bytes (which could belong to zlib Adler-32).
	if IsSRSPayload(raw) {
		return DecodeSRSRuleSet(raw)
	}

	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return RuleSetLineReport{}, fmt.Errorf("%w: empty response body", ErrRuleSetInvalidPayload)
	}

	if trimmed[0] == '{' {
		var jp jsonRuleSetPayload
		if err := json.Unmarshal(trimmed, &jp); err != nil {
			return RuleSetLineReport{}, fmt.Errorf("%w: invalid JSON rule set: %s", ErrRuleSetInvalidPayload, RedactError(err))
		}
		var acc srsEntryAccumulator
		acc.init()
		var firstBad error
		totalRaw := 0

		addDom := func(v string) {
			if strings.TrimSpace(v) == "" {
				return
			}
			totalRaw++
			if _, err := normalizeAndValidateDomain(v, false); err != nil {
				if firstBad == nil {
					firstBad = err
				}
				return
			}
			acc.addDomain(v)
		}
		addSuf := func(v string) {
			if strings.TrimSpace(v) == "" {
				return
			}
			totalRaw++
			if _, err := normalizeAndValidateDomain(v, true); err != nil {
				if firstBad == nil {
					firstBad = err
				}
				return
			}
			acc.addSuffix(v)
		}
		addKw := func(v string) {
			if strings.TrimSpace(v) == "" {
				return
			}
			totalRaw++
			if _, err := normalizeAndValidateKeyword(v); err != nil {
				if firstBad == nil {
					firstBad = err
				}
				return
			}
			acc.addKeyword(v)
		}
		addC := func(v string) {
			if strings.TrimSpace(v) == "" {
				return
			}
			totalRaw++
			if _, err := normalizeAndValidateCIDR(v); err != nil {
				if firstBad == nil {
					firstBad = err
				}
				return
			}
			acc.addCIDR(v)
		}

		for _, s := range jp.Suffixes {
			addSuf(s)
		}
		for _, s := range jp.DomainSuffixes {
			addSuf(s)
		}
		for _, d := range jp.Domains {
			addDom(d)
		}
		for _, kw := range jp.Keywords {
			addKw(kw)
		}
		for _, kw := range jp.DomainKeywords {
			addKw(kw)
		}
		for _, c := range jp.CIDRs {
			addC(c)
		}
		for _, c := range jp.IPCIDRs {
			addC(c)
		}
		for _, r := range jp.Rules {
			if r.Invert {
				continue
			}
			for _, s := range r.DomainSuffix {
				addSuf(s)
			}
			for _, d := range r.Domain {
				addDom(d)
			}
			for _, kw := range r.DomainKeyword {
				addKw(kw)
			}
			for _, c := range r.IPCIDR {
				addC(c)
			}
		}

		var rep RuleSetLineReport
		rep.Entries = acc.entries
		if acc.duplicates > 0 {
			rep.Duplicates = make([]RuleSetDuplicate, min(acc.duplicates, 32))
		}
		if jp.License != "" {
			rep.DetectedLicense = SanitizeText(strings.TrimSpace(jp.License))
		}
		if jp.Version != nil {
			vStr := SanitizeText(strings.TrimSpace(fmt.Sprintf("%v", jp.Version)))
			if vStr != "" && vStr != "<nil>" {
				rep.DetectedVersion = vStr
			}
		}
		if rep.Entries.EntryCount() == 0 {
			if firstBad != nil {
				return rep, fmt.Errorf("%w: %s", ErrRuleSetInvalidPayload, SanitizeText(firstBad.Error()))
			}
			return rep, fmt.Errorf("%w: JSON rule set contains zero valid entries", ErrRuleSetInvalidPayload)
		}
		if firstBad != nil && totalRaw < 50 {
			return rep, fmt.Errorf("%w: %s", ErrRuleSetInvalidPayload, SanitizeText(firstBad.Error()))
		}
		return rep, nil
	}

	// Reject obvious HTML error/captive-portal pages immediately.
	lowerHead := strings.ToLower(string(trimmed[:min(len(trimmed), 256)]))
	if strings.HasPrefix(lowerHead, "<!doctype html") || strings.HasPrefix(lowerHead, "<html") {
		return RuleSetLineReport{}, fmt.Errorf("%w: received HTML page instead of rule set", ErrRuleSetInvalidPayload)
	}

	rep := InspectRuleSetLines(string(trimmed))
	if rep.Entries.EntryCount() == 0 {
		if len(rep.Errors) > 0 {
			return rep, fmt.Errorf("%w: %s", ErrRuleSetInvalidPayload, rep.Errors[0].Error())
		}
		return rep, fmt.Errorf("%w: zero valid entries found", ErrRuleSetInvalidPayload)
	}
	if len(rep.Errors) > 0 && (rep.Entries.EntryCount() < 50 || len(rep.Errors)*20 > rep.Entries.EntryCount()) {
		return rep, fmt.Errorf("%w: %s", ErrRuleSetInvalidPayload, rep.Errors[0].Error())
	}
	return rep, nil
}

// ComputeRuleSetDiff calculates exact added/removed/unchanged counts and bounded
// human-readable samples between prev and next.
func ComputeRuleSetDiff(prev RuleSet, next RuleSetEntries) RemoteRuleSetDiff {
	var diff RemoteRuleSetDiff

	compareGroup := func(oldSlice, newSlice []string, prefix string) (added, removed, unchanged int) {
		oldSet := make(map[string]struct{}, len(oldSlice))
		for _, v := range oldSlice {
			oldSet[v] = struct{}{}
		}
		newSet := make(map[string]struct{}, len(newSlice))
		for _, v := range newSlice {
			newSet[v] = struct{}{}
			if _, ok := oldSet[v]; ok {
				unchanged++
			} else {
				added++
				if len(diff.SampleAdded) < maxRemoteRuleSetDiffSamples {
					diff.SampleAdded = append(diff.SampleAdded, prefix+v)
				}
			}
		}
		for _, v := range oldSlice {
			if _, ok := newSet[v]; !ok {
				removed++
				if len(diff.SampleRemoved) < maxRemoteRuleSetDiffSamples {
					diff.SampleRemoved = append(diff.SampleRemoved, prefix+v)
				}
			}
		}
		return added, removed, unchanged
	}

	var u1, u2, u3, u4 int
	diff.AddedSuffixes, diff.RemovedSuffixes, u1 = compareGroup(prev.Suffixes, next.Suffixes, "")
	diff.AddedDomains, diff.RemovedDomains, u2 = compareGroup(prev.Domains, next.Domains, "exact:")
	diff.AddedKeywords, diff.RemovedKeywords, u3 = compareGroup(prev.Keywords, next.Keywords, "keyword:")
	diff.AddedCIDRs, diff.RemovedCIDRs, u4 = compareGroup(prev.CIDRs, next.CIDRs, "")

	diff.TotalAdded = diff.AddedSuffixes + diff.AddedDomains + diff.AddedKeywords + diff.AddedCIDRs
	diff.TotalRemoved = diff.RemovedSuffixes + diff.RemovedDomains + diff.RemovedKeywords + diff.RemovedCIDRs
	diff.UnchangedCount = u1 + u2 + u3 + u4
	return diff
}

// PreviewRemoteRuleSetUpdate fetches and validates rs's remote HTTPS URL(s)
// with bounded response size, returning a diff preview and candidate RuleSet without
// mutating Store state or auto-enabling disabled RuleSets (F03).
func PreviewRemoteRuleSetUpdate(ctx context.Context, rs RuleSet, client *http.Client) (*RemoteRuleSetPreview, error) {
	return PreviewRemoteRuleSetUpdateWithOptions(ctx, rs, RemoteRuleSetFetchOptions{
		HTTPClient: client,
	})
}

func fetchOneRemoteRuleSetURL(
	ctx context.Context,
	rawURL string,
	mirror string,
	baseClient *http.Client,
	timeout time.Duration,
	maxBytes int64,
	ua string,
) (RuleSetLineReport, int, http.Header, *url.URL, error) {
	origU, err := ValidateRemoteRuleSetURL(rawURL)
	if err != nil {
		return RuleSetLineReport{}, 0, nil, nil, err
	}
	rewritten := RewriteRuleSetMirrorURL(rawURL, mirror)
	fetchU, err := ValidateRemoteRuleSetURL(rewritten)
	if err != nil {
		return RuleSetLineReport{}, 0, nil, origU, err
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpClient := http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
				host, port, serr := net.SplitHostPort(addr)
				if serr != nil {
					return nil, serr
				}
				if isPrivateOrLocalRuleSetHost(host) {
					return nil, fmt.Errorf("%w: refusing connection to private or local address", ErrInvalidRuleSetURL)
				}
				ips, rerr := net.DefaultResolver.LookupNetIP(dctx, "ip", host)
				if rerr != nil {
					return nil, rerr
				}
				dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
				for _, ip := range ips {
					ip = ip.Unmap()
					if isPrivateOrLocalRuleSetHost(ip.String()) {
						return nil, fmt.Errorf("%w: host resolved to private or local IP", ErrInvalidRuleSetURL)
					}
				}
				if len(ips) == 0 {
					return nil, fmt.Errorf("no IP addresses resolved for host")
				}
				return dialer.DialContext(dctx, network, net.JoinHostPort(ips[0].Unmap().String(), port))
			},
		},
	}
	if baseClient != nil {
		httpClient = *baseClient
		if httpClient.Timeout <= 0 || httpClient.Timeout > timeout {
			httpClient.Timeout = timeout
		}
	}
	initialIsLocal := isPrivateOrLocalRuleSetHost(fetchU.Hostname())
	if baseClient == nil && initialIsLocal {
		return RuleSetLineReport{}, 0, nil, origU, fmt.Errorf("%w: refusing private or local rule set host", ErrInvalidRuleSetURL)
	}
	prevRedirect := httpClient.CheckRedirect
	httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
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
		return RuleSetLineReport{}, 0, nil, origU, fmt.Errorf("profiles: build request for %s: %s", RedactRuleSetURL(rawURL), sanitizeRuleSetFetchErr(err, origU, fetchU))
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/octet-stream, application/json;q=0.9, text/plain;q=0.9, */*;q=0.8")

	resp, err := httpClient.Do(req)
	if err != nil {
		return RuleSetLineReport{}, 0, nil, origU, fmt.Errorf("profiles: fetch %s: %s", RedactRuleSetURL(rawURL), sanitizeRuleSetFetchErr(err, origU, fetchU))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RuleSetLineReport{}, 0, nil, origU, fmt.Errorf("%w: %s returned HTTP %d", ErrRuleSetHTTPStatus, RedactRuleSetURL(rawURL), resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return RuleSetLineReport{}, 0, nil, origU, fmt.Errorf("%w: %s content-length %d exceeds %d bytes", ErrRuleSetTooLarge, RedactRuleSetURL(rawURL), resp.ContentLength, maxBytes)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return RuleSetLineReport{}, 0, nil, origU, fmt.Errorf("profiles: read %s: %s", RedactRuleSetURL(rawURL), sanitizeRuleSetFetchErr(err, origU, fetchU))
	}
	if int64(len(body)) > maxBytes {
		return RuleSetLineReport{}, 0, nil, origU, fmt.Errorf("%w: %s exceeded %d bytes", ErrRuleSetTooLarge, RedactRuleSetURL(rawURL), maxBytes)
	}

	rep, err := parseRemoteRuleSetPayload(body)
	if err != nil {
		return RuleSetLineReport{}, 0, nil, origU, err
	}
	return rep, len(body), resp.Header, origU, nil
}

// PreviewRemoteRuleSetUpdateWithOptions fetches, validates, and merges all required
// constituent parts (rs.SourceParts with per-part mirror fallback, or rs.EffectiveRemoteURLs())
// with explicit size, entry, and timeout bounds.
// If ANY required part fails across all its mirrors, the entire preview aborts cleanly
// so partial results are NEVER applied and last-known-good entries remain untouched (R3).
func PreviewRemoteRuleSetUpdateWithOptions(ctx context.Context, rs RuleSet, opts RemoteRuleSetFetchOptions) (*RemoteRuleSetPreview, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var parts []RuleSetSourcePart
	useSourceParts := len(rs.SourceParts) > 0
	if useSourceParts && strings.TrimSpace(rs.RemoteURL) != "" {
		// If caller explicitly overrode rs.RemoteURL to a URL not matching SourceParts,
		// honor the explicit RemoteURL/RemoteURLs override instead of stale SourceParts.
		matched := false
		wantU := strings.TrimSpace(rs.RemoteURL)
		for _, p := range rs.SourceParts {
			if strings.TrimSpace(p.URL) == wantU {
				matched = true
				break
			}
		}
		if !matched {
			useSourceParts = false
		}
	}
	if useSourceParts {
		parts = make([]RuleSetSourcePart, len(rs.SourceParts))
		for i, p := range rs.SourceParts {
			parts[i] = p.Clone()
		}
	} else {
		urls := rs.EffectiveRemoteURLs()
		if len(urls) == 0 {
			return nil, fmt.Errorf("%w: URL is empty", ErrInvalidRuleSetURL)
		}
		parts = make([]RuleSetSourcePart, len(urls))
		for i, u := range urls {
			parts[i] = RuleSetSourcePart{URL: u, Required: true}
		}
	}

	var urls []string
	for _, part := range parts {
		if _, err := ValidateRemoteRuleSetURL(part.URL); err != nil {
			return nil, err
		}
		urls = append(urls, strings.TrimSpace(part.URL))
		for _, m := range part.Mirrors {
			if strings.TrimSpace(m) == "" {
				continue
			}
			if _, err := ValidateRemoteRuleSetURL(m); err != nil {
				return nil, err
			}
		}
	}
	if len(urls) == 0 {
		return nil, fmt.Errorf("%w: URL is empty", ErrInvalidRuleSetURL)
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultRemoteRuleSetTimeout
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultRemoteRuleSetMaxBytes
	}
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = MaxRemoteRuleSetEntries
	}
	ua := strings.TrimSpace(opts.UserAgent)
	if ua == "" {
		ua = DefaultRemoteRuleSetUserAgent
	}

	var acc srsEntryAccumulator
	acc.init()
	var (
		totalBytes   int
		totalDups    int
		detectedVer  string
		detectedLic  string
		firstHeader  http.Header
		firstParsedU *url.URL
	)

	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidates := make([]string, 0, 1+len(part.Mirrors))
		candidates = append(candidates, part.URL)
		candidates = append(candidates, part.Mirrors...)

		var (
			rep     RuleSetLineReport
			nBytes  int
			hdr     http.Header
			origU   *url.URL
			lastErr error
			fetched bool
		)
		for _, candURL := range candidates {
			if strings.TrimSpace(candURL) == "" {
				continue
			}
			r, nb, h, ou, err := fetchOneRemoteRuleSetURL(ctx, candURL, opts.Mirror, opts.HTTPClient, timeout, maxBytes, ua)
			if err == nil {
				rep, nBytes, hdr, origU, fetched = r, nb, h, ou, true
				break
			}
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		if !fetched {
			if part.Required {
				return nil, lastErr
			}
			continue
		}
		if firstParsedU == nil {
			firstParsedU = origU
			firstHeader = hdr
		}
		totalBytes += nBytes
		totalDups += len(rep.Duplicates)
		for _, up := range rep.UnsupportedPredicates {
			acc.addUnsupported(up)
		}
		if detectedVer == "" && rep.DetectedVersion != "" {
			detectedVer = rep.DetectedVersion
		}
		if detectedLic == "" && rep.DetectedLicense != "" {
			detectedLic = rep.DetectedLicense
		}
		for _, s := range rep.Entries.Suffixes {
			acc.addSuffix(s)
		}
		for _, d := range rep.Entries.Domains {
			acc.addDomain(d)
		}
		for _, kw := range rep.Entries.Keywords {
			acc.addKeyword(kw)
		}
		for _, c := range rep.Entries.CIDRs {
			acc.addCIDR(c)
		}
		if acc.entries.EntryCount() > maxEntries {
			return nil, fmt.Errorf("%w: %d entries exceed limit of %d", ErrRuleSetTooLarge, acc.entries.EntryCount(), maxEntries)
		}
	}
	totalDups += acc.duplicates

	mergedEntries := acc.entries
	if mergedEntries.EntryCount() == 0 {
		return nil, fmt.Errorf("%w: zero valid entries found", ErrRuleSetInvalidPayload)
	}
	if mergedEntries.EntryCount() > maxEntries {
		return nil, fmt.Errorf("%w: %d entries exceed limit of %d", ErrRuleSetTooLarge, mergedEntries.EntryCount(), maxEntries)
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	srcVer := detectedVer
	if srcVer == "" && firstHeader != nil {
		if hdrVer := strings.TrimSpace(firstHeader.Get("X-Ruleset-Version")); hdrVer != "" {
			srcVer = SanitizeText(hdrVer)
		} else if etag := strings.Trim(strings.TrimSpace(firstHeader.Get("ETag")), `"`); etag != "" {
			srcVer = SanitizeText(etag)
		} else if lm := strings.TrimSpace(firstHeader.Get("Last-Modified")); lm != "" {
			srcVer = SanitizeText(lm)
		}
	}
	if srcVer == "" {
		srcVer = rs.SourceVersion
	}

	srcLic := detectedLic
	if srcLic == "" && firstHeader != nil {
		if hdrLic := strings.TrimSpace(firstHeader.Get("X-Ruleset-License")); hdrLic != "" {
			srcLic = SanitizeText(hdrLic)
		}
	}
	if srcLic == "" {
		srcLic = rs.SourceLicense
	}

	cand := rs.Clone()
	if strings.TrimSpace(cand.Name) == "" && firstParsedU != nil {
		cand.Name = SanitizeText(firstParsedU.Hostname())
	}
	if !cand.BuiltIn {
		cand.Source = RuleSetSourceRemote
	}
	cand.RemoteURL = urls[0]
	if len(rs.RemoteURLs) > 0 {
		cand.RemoteURLs = slices.Clone(urls)
	}
	cand.SourceVersion = srcVer
	cand.SourceLicense = srcLic
	cand.LastFetchedAt = now
	cand.LastBytes = totalBytes
	cand.LastError = ""
	cand.Domains = mergedEntries.Domains
	cand.Suffixes = mergedEntries.Suffixes
	cand.Keywords = mergedEntries.Keywords
	cand.CIDRs = mergedEntries.CIDRs
	if isRegionalStarterTemplate(cand.TemplateKey) || cand.TemplateKey == "block_ads" {
		cand.CoverageNote = fmt.Sprintf(
			"HTTPS database (%d suffixes/domains, %d keywords, %d CIDRs)",
			len(cand.Suffixes)+len(cand.Domains), len(cand.Keywords), len(cand.CIDRs),
		)
	}

	normCand, err := normalizeAndValidateRuleSet(cand)
	if err != nil {
		return nil, err
	}

	redactedURLs := make([]string, len(urls))
	for i, u := range urls {
		redactedURLs[i] = RedactRuleSetURL(u)
	}

	diff := ComputeRuleSetDiff(rs, mergedEntries)
	return &RemoteRuleSetPreview{
		RuleSetID:             normCand.ID,
		RemoteURL:             normCand.RemoteURL,
		RemoteURLs:            slices.Clone(urls),
		RedactedURL:           RedactRuleSetURL(normCand.RemoteURL),
		RedactedURLs:          redactedURLs,
		FetchedAt:             now,
		BytesFetched:          totalBytes,
		SourceVersion:         normCand.SourceVersion,
		SourceLicense:         normCand.SourceLicense,
		PreviousCount:         rs.EntryCount(),
		NextCount:             normCand.EntryCount(),
		DuplicatesCount:       totalDups,
		UnsupportedPredicates: slices.Clone(acc.unsupported),
		Entries:               mergedEntries,
		Diff:                  diff,
		Candidate:             normCand,
	}, nil
}

// PreviewRemoteRuleSet fetches an HTTPS update preview for an existing stored
// RuleSet (or a new draft when ruleSetID is empty) along with its affected-profile
// impact report, without writing anything to disk.
func (s *Store) PreviewRemoteRuleSet(ctx context.Context, ruleSetID, overrideURL string, client *http.Client) (*RemoteRuleSetPreview, RuleSetImpact, error) {
	return s.PreviewRemoteRuleSetWithOptions(ctx, ruleSetID, overrideURL, RemoteRuleSetFetchOptions{
		HTTPClient: client,
	})
}

// PreviewRemoteRuleSetWithOptions fetches an HTTPS update preview with explicit options
// (including Mirror selection) without writing anything to disk.
func (s *Store) PreviewRemoteRuleSetWithOptions(ctx context.Context, ruleSetID, overrideURL string, opts RemoteRuleSetFetchOptions) (*RemoteRuleSetPreview, RuleSetImpact, error) {
	id := strings.TrimSpace(ruleSetID)
	var base RuleSet
	if id != "" {
		existing, err := s.GetRuleSet(id)
		if err != nil {
			return nil, RuleSetImpact{}, err
		}
		base = existing
	} else {
		base = RuleSet{
			Source:        RuleSetSourceRemote,
			Enabled:       false, // never auto-enable bypass on creation!
			DefaultAction: RouteActionDirect,
		}
	}
	if trimmedOverride := strings.TrimSpace(overrideURL); trimmedOverride != "" {
		base.RemoteURL = trimmedOverride
		base.RemoteURLs = nil
		base.SourceParts = nil
	}
	prev, err := PreviewRemoteRuleSetUpdateWithOptions(ctx, base, opts)
	if err != nil {
		return nil, RuleSetImpact{}, err
	}
	var impact RuleSetImpact
	if id != "" {
		impact = s.InspectRuleSetImpact(id)
	}
	return prev, impact, nil
}

// ApplyRemoteRuleSetUpdate atomically saves a previously previewed remote RuleSet update.
// Selection state (Enabled/GloballyDisabled/LocalEdited) is always merged from the latest
// stored entry at commit time, so a toggle racing with a slow fetch is never overwritten
// and updates never auto-enable a previously disabled RuleSet.
func (s *Store) ApplyRemoteRuleSetUpdate(preview *RemoteRuleSetPreview) (RuleSet, error) {
	if preview == nil {
		return RuleSet{}, errors.New("profiles: nil remote rule set preview")
	}
	return s.upsertRuleSetMerged(preview.Candidate, func(existing RuleSet, incoming *RuleSet) {
		incoming.Enabled = existing.Enabled
		incoming.GloballyDisabled = existing.GloballyDisabled
		incoming.LocalEdited = existing.LocalEdited
	})
}

// UpdateRemoteRuleSet fetches, validates, and atomically persists a manual HTTPS
// update for ruleSetID. On any network, TLS, HTTP status, size-cap, or payload
// validation failure, the stored last known-good RuleSet remains untouched.
func (s *Store) UpdateRemoteRuleSet(ctx context.Context, ruleSetID string, client *http.Client) (RuleSet, *RemoteRuleSetPreview, error) {
	return s.UpdateRemoteRuleSetWithOptions(ctx, ruleSetID, RemoteRuleSetFetchOptions{
		HTTPClient: client,
	})
}

// UpdateRemoteRuleSetWithOptions fetches, validates, and atomically persists a manual or
// background HTTPS update for ruleSetID using opts (including Mirror rewriting and required
// parts vs mirrors fallback). On any failure, the stored last known-good RuleSet entries
// remain untouched while LastError is recorded cleanly (R3).
// When opts.Background is true, locally edited RuleSets are skipped and disabled flags are preserved.
func (s *Store) UpdateRemoteRuleSetWithOptions(ctx context.Context, ruleSetID string, opts RemoteRuleSetFetchOptions) (RuleSet, *RemoteRuleSetPreview, error) {
	existing, err := s.GetRuleSet(ruleSetID)
	if err != nil {
		return RuleSet{}, nil, err
	}
	if opts.Background && existing.LocalEdited {
		return existing, nil, nil
	}
	preview, err := PreviewRemoteRuleSetUpdateWithOptions(ctx, existing, opts)
	if err != nil {
		_ = s.recordRuleSetFetchError(existing.ID, RedactError(err))
		return RuleSet{}, nil, err
	}
	// Selection state is merged from the latest stored entry inside
	// ApplyRemoteRuleSetUpdate under the store lock, not copied from the pre-fetch snapshot.
	saved, err := s.ApplyRemoteRuleSetUpdate(preview)
	if err != nil {
		return RuleSet{}, nil, err
	}
	return saved, preview, nil
}

// RecordRuleSetFetchError records a sanitized fetch failure on an existing RuleSet
// without touching its entries or selection flags. The update is atomic under the
// store lock so a concurrent Enabled toggle is preserved.
func (s *Store) RecordRuleSetFetchError(ruleSetID, sanitizedErr string) error {
	ruleSetID = strings.TrimSpace(ruleSetID)
	if ruleSetID == "" {
		return ErrRuleSetNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return err
	}

	next := s.cloneIndexLocked()
	ensureBuiltinsInIndex(&next)

	rsIdx := -1
	for i := range next.RuleSets {
		if strings.EqualFold(next.RuleSets[i].ID, ruleSetID) {
			rsIdx = i
			break
		}
	}
	if rsIdx < 0 {
		return ErrRuleSetNotFound
	}

	next.RuleSets[rsIdx].LastError = SanitizeText(strings.TrimSpace(sanitizedErr))
	next.RuleSets[rsIdx].UpdatedAt = time.Now().UTC()
	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		return err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return nil
}

func (s *Store) recordRuleSetFetchError(ruleSetID, sanitizedErr string) error {
	return s.RecordRuleSetFetchError(ruleSetID, sanitizedErr)
}
