// Package updater implements cross-platform update checking, SHA-256 verified
// staging downloads, and safe atomic binary replacement for protoM clients.
package updater

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dracula-q/protoM-client/internal/settings"
)

const (
	// DefaultCheckTimeout is the HTTP timeout used when querying release metadata or SHA256SUMS.
	DefaultCheckTimeout = 15 * time.Second
	// DefaultDownloadTimeout is the HTTP timeout used when downloading a release asset.
	DefaultDownloadTimeout = 10 * time.Minute
	// DefaultMaxManifestBytes caps the release manifest JSON payload (2 MiB).
	DefaultMaxManifestBytes int64 = 2 * 1024 * 1024
	// DefaultMaxChecksumsBytes caps the SHA256SUMS file payload (1 MiB).
	DefaultMaxChecksumsBytes int64 = 1 * 1024 * 1024
	// DefaultMaxAssetBytes caps a downloaded release artifact (256 MiB).
	DefaultMaxAssetBytes int64 = 256 * 1024 * 1024
	// DefaultUserAgent is sent on update requests.
	DefaultUserAgent = "protoM-updater/1.0"

	maxRedirects = 10
)

var (
	// ErrInvalidURL is returned when a release, checksum, or asset URL uses a disallowed scheme.
	ErrInvalidURL = errors.New("updater: invalid or disallowed URL")
	// ErrHTTPStatus is returned when an update endpoint responds with a non-2xx HTTP status.
	ErrHTTPStatus = errors.New("updater: unexpected HTTP status")
	// ErrInvalidManifest is returned when the release metadata payload is malformed.
	ErrInvalidManifest = errors.New("updater: invalid release manifest")
	// ErrAssetMissing is returned when DownloadAndVerify is called without an AssetURL/AssetName.
	ErrAssetMissing = errors.New("updater: release asset URL or name is missing")
	// ErrChecksumMissing is returned when SHA256SUMS is unavailable or has no entry for the asset.
	ErrChecksumMissing = errors.New("updater: SHA-256 checksum for asset not found")
	// ErrChecksumMismatch is returned when the downloaded asset fails SHA-256 verification.
	ErrChecksumMismatch = errors.New("updater: SHA-256 checksum mismatch")
	// ErrAssetTooLarge is returned when the downloaded asset exceeds MaxAssetBytes.
	ErrAssetTooLarge = errors.New("updater: downloaded asset exceeds maximum allowed size")
)

// ReleaseInfo describes the latest available release for the target platform.
type ReleaseInfo struct {
	UpdateAvailable bool      `json:"update_available"`
	CurrentVersion  string    `json:"current_version,omitempty"`
	Version         string    `json:"version"`
	ReleaseNotes    string    `json:"release_notes,omitempty"`
	PublishedAt     time.Time `json:"published_at,omitempty"`
	AssetName       string    `json:"asset_name,omitempty"`
	AssetURL        string    `json:"asset_url,omitempty"`
	AssetSize       int64     `json:"asset_size,omitempty"`
	ChecksumsURL    string    `json:"checksums_url,omitempty"`
	HTMLURL         string    `json:"html_url,omitempty"`
}

// Installable reports whether this release advertises a newer version together
// with both an asset URL and a SHA256SUMS URL, so a download can be verified
// before any installation is attempted. UIs should require this before showing
// an install action for an update notice.
func (r *ReleaseInfo) Installable() bool {
	return r != nil && r.UpdateAvailable &&
		strings.TrimSpace(r.AssetURL) != "" &&
		strings.TrimSpace(r.ChecksumsURL) != ""
}

// Checker queries GitHub Releases or a custom manifest endpoint and downloads
// SHA-256 verified update artifacts.
type Checker struct {
	Repo              string
	Endpoint          string
	TargetOS          string
	TargetArch        string
	AssetKind         string // optional preference: "desktop", "gui", "client", "android"
	HTTPClient        *http.Client
	Timeout           time.Duration
	DownloadTimeout   time.Duration
	MaxManifestBytes  int64
	MaxChecksumsBytes int64
	MaxAssetBytes     int64
	UserAgent         string
	// AllowInsecureHTTP allows plaintext http:// URLs for non-loopback hosts
	// (false by default; production endpoints must use HTTPS).
	AllowInsecureHTTP bool
}

// NewChecker creates a Checker configured for the current OS/arch with safe defaults.
func NewChecker(repo, endpoint string, httpClient *http.Client) *Checker {
	if strings.TrimSpace(repo) == "" {
		repo = settings.DefaultUpdateRepo
	}
	return &Checker{
		Repo:              strings.TrimSpace(repo),
		Endpoint:          strings.TrimSpace(endpoint),
		TargetOS:          runtime.GOOS,
		TargetArch:        runtime.GOARCH,
		HTTPClient:        httpClient,
		Timeout:           DefaultCheckTimeout,
		DownloadTimeout:   DefaultDownloadTimeout,
		MaxManifestBytes:  DefaultMaxManifestBytes,
		MaxChecksumsBytes: DefaultMaxChecksumsBytes,
		MaxAssetBytes:     DefaultMaxAssetBytes,
		UserAgent:         DefaultUserAgent,
	}
}

type rawAsset struct {
	Name               string `json:"name"`
	URL                string `json:"url"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

func (a rawAsset) downloadURL() string {
	if strings.TrimSpace(a.BrowserDownloadURL) != "" {
		return strings.TrimSpace(a.BrowserDownloadURL)
	}
	return strings.TrimSpace(a.URL)
}

type rawManifest struct {
	// GitHub Releases API fields
	TagName     string `json:"tag_name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	// Custom manifest fields
	Version      string          `json:"version"`
	ReleaseNotes string          `json:"release_notes"`
	Notes        string          `json:"notes"`
	AssetName    string          `json:"asset_name"`
	AssetURL     string          `json:"asset_url"`
	AssetSize    int64           `json:"asset_size"`
	ChecksumsURL string          `json:"checksums_url"`
	Assets       json.RawMessage `json:"assets"`
}

// Check fetches the latest release metadata from Endpoint (or the GitHub Releases
// API for Repo), compares it against currentVersion, and selects the matching
// platform asset and SHA256SUMS URL.
func (c *Checker) Check(ctx context.Context, currentVersion string) (*ReleaseInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint, err := c.resolveEndpoint()
	if err != nil {
		return nil, err
	}

	raw, err := c.fetchBounded(ctx, endpoint, c.checkTimeout(), c.maxManifestBytes(), "application/vnd.github+json, application/json")
	if err != nil {
		return nil, err
	}

	var m rawManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}

	version := strings.TrimSpace(m.Version)
	if version == "" {
		version = strings.TrimSpace(m.TagName)
	}
	if version == "" {
		return nil, fmt.Errorf("%w: missing version/tag_name", ErrInvalidManifest)
	}

	notes := m.ReleaseNotes
	if notes == "" {
		notes = m.Body
	}
	if notes == "" {
		notes = m.Notes
	}

	var publishedAt time.Time
	if ts := strings.TrimSpace(m.PublishedAt); ts != "" {
		if parsed, perr := time.Parse(time.RFC3339, ts); perr == nil {
			publishedAt = parsed.UTC()
		}
	}

	targetOS := c.effectiveOS()
	targetArch := c.effectiveArch()

	info := &ReleaseInfo{
		UpdateAvailable: CompareVersions(currentVersion, version) < 0,
		CurrentVersion:  strings.TrimSpace(currentVersion),
		Version:         version,
		ReleaseNotes:    notes,
		PublishedAt:     publishedAt,
		AssetName:       strings.TrimSpace(m.AssetName),
		AssetURL:        strings.TrimSpace(m.AssetURL),
		AssetSize:       m.AssetSize,
		ChecksumsURL:    strings.TrimSpace(m.ChecksumsURL),
		HTMLURL:         strings.TrimSpace(m.HTMLURL),
	}
	if info.AssetURL != "" {
		candidateName := strings.ToLower(strings.TrimSpace(info.AssetName))
		if candidateName == "" {
			if u, perr := url.Parse(info.AssetURL); perr == nil {
				candidateName = strings.ToLower(filepath.Base(u.Path))
			}
		}
		if candidateName != "" && !isCompatibleAsset(candidateName, splitAssetTokens(candidateName), targetOS, targetArch, c.AssetKind) {
			info.AssetName = ""
			info.AssetURL = ""
			info.AssetSize = 0
		}
	}

	if len(bytes.TrimSpace(m.Assets)) > 0 {
		assets, byPlatform, err := decodeManifestAssets(m.Assets)
		if err != nil {
			return nil, fmt.Errorf("%w: assets: %v", ErrInvalidManifest, err)
		}

		if info.ChecksumsURL == "" {
			if cs, ok := findChecksumsAsset(assets); ok {
				info.ChecksumsURL = cs.downloadURL()
			}
		}

		if info.AssetURL == "" {
			platformKey := strings.ToLower(targetOS + "/" + targetArch)
			if pa, ok := byPlatform[platformKey]; ok && pa.downloadURL() != "" {
				paName := strings.ToLower(strings.TrimSpace(pa.Name))
				if paName != "" && isCompatibleAsset(paName, splitAssetTokens(paName), targetOS, targetArch, c.AssetKind) {
					info.AssetName = strings.TrimSpace(pa.Name)
					info.AssetURL = pa.downloadURL()
					info.AssetSize = pa.Size
				}
			}
			if info.AssetURL == "" {
				if best, ok := selectPlatformAsset(assets, targetOS, targetArch, c.AssetKind); ok {
					info.AssetName = strings.TrimSpace(best.Name)
					info.AssetURL = best.downloadURL()
					info.AssetSize = best.Size
				}
			}
		}
	}

	if info.AssetName == "" && info.AssetURL != "" {
		if u, uerr := url.Parse(info.AssetURL); uerr == nil {
			base := filepath.Base(u.Path)
			if base != "" && base != "." && base != "/" {
				info.AssetName = base
			}
		}
	}

	return info, nil
}

// DownloadAndVerify downloads info.ChecksumsURL and info.AssetURL into destDir,
// strictly verifying the SHA-256 digest before returning the staged file path.
// On checksum mismatch or download error, the temporary file is deleted and an error is returned.
func (c *Checker) DownloadAndVerify(ctx context.Context, info *ReleaseInfo, destDir string, onProgress func(downloaded, total int64)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if info == nil || strings.TrimSpace(info.AssetURL) == "" {
		return "", ErrAssetMissing
	}
	if strings.TrimSpace(info.ChecksumsURL) == "" {
		return "", fmt.Errorf("%w: checksums URL is empty", ErrChecksumMissing)
	}
	if strings.TrimSpace(destDir) == "" {
		return "", errors.New("updater: destination directory is required")
	}

	assetName, err := sanitizeAssetFileName(info.AssetName, info.AssetURL)
	if err != nil {
		return "", err
	}
	if err := c.validateURL(info.AssetURL); err != nil {
		return "", err
	}
	if err := c.validateURL(info.ChecksumsURL); err != nil {
		return "", err
	}

	// 1. Fetch and parse SHA256SUMS before downloading the larger binary/archive.
	sumBytes, err := c.fetchBounded(ctx, info.ChecksumsURL, c.checkTimeout(), c.maxChecksumsBytes(), "text/plain, */*")
	if err != nil {
		return "", fmt.Errorf("updater: fetch checksums: %w", err)
	}
	sums := ParseSHA256Sums(sumBytes)
	expectedHex, ok := sums[assetName]
	if !ok {
		return "", fmt.Errorf("%w: %q not listed in SHA256SUMS", ErrChecksumMissing, assetName)
	}

	// 2. Download the release asset into a temp file in destDir while hashing SHA-256.
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return "", fmt.Errorf("updater: create staging dir: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.downloadTimeout())
	defer cancel()

	client := c.httpClient(c.downloadTimeout())
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, info.AssetURL, nil)
	if err != nil {
		return "", fmt.Errorf("updater: build asset request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("updater: download asset: %w", sanitizeTransportError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: asset download returned HTTP %d", ErrHTTPStatus, resp.StatusCode)
	}

	maxBytes := c.maxAssetBytes()
	if resp.ContentLength > maxBytes {
		return "", fmt.Errorf("%w: content-length %d exceeds limit %d", ErrAssetTooLarge, resp.ContentLength, maxBytes)
	}

	total := resp.ContentLength
	if total <= 0 && info.AssetSize > 0 {
		total = info.AssetSize
	}

	tmp, err := os.CreateTemp(destDir, ".protom-update-*")
	if err != nil {
		return "", fmt.Errorf("updater: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxBytes+1)
	buf := make([]byte, 32*1024)
	var downloaded int64

	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxBytes {
				_ = tmp.Close()
				return "", fmt.Errorf("%w: exceeded %d bytes", ErrAssetTooLarge, maxBytes)
			}
			chunk := buf[:n]
			if _, werr := tmp.Write(chunk); werr != nil {
				_ = tmp.Close()
				return "", fmt.Errorf("updater: write staged asset: %w", werr)
			}
			_, _ = hasher.Write(chunk)
			if onProgress != nil {
				onProgress(downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = tmp.Close()
			return "", fmt.Errorf("updater: read asset stream: %w", rerr)
		}
	}

	actualHex := strings.ToLower(hex.EncodeToString(hasher.Sum(nil)))
	if subtle.ConstantTimeCompare([]byte(actualHex), []byte(expectedHex)) != 1 {
		_ = tmp.Close()
		return "", fmt.Errorf("%w: expected %s, got %s", ErrChecksumMismatch, expectedHex, actualHex)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	stagedPath := filepath.Join(destDir, assetName)
	if err := os.Rename(tmpName, stagedPath); err != nil {
		return "", fmt.Errorf("updater: finalize staged file: %w", err)
	}
	cleanup = false
	return stagedPath, nil
}

// ParseSHA256Sums parses standard `sha256sum` output ("<hex>  <filename>" or
// "<hex> *<filename>") into a map from base filename to lowercase 64-char hex digest.
func ParseSHA256Sums(data []byte) map[string]string {
	out := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(digest) != 64 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		// Reconstruct filename part after digest so spaces in filenames work too.
		rest := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		rest = strings.TrimPrefix(rest, "*")
		rest = strings.TrimPrefix(rest, "./")
		name := filepath.Base(rest)
		if name == "" || name == "." || name == "/" {
			continue
		}
		out[name] = digest
	}
	return out
}

func (c *Checker) resolveEndpoint() (string, error) {
	if c != nil && strings.TrimSpace(c.Endpoint) != "" {
		ep := strings.TrimSpace(c.Endpoint)
		if err := c.validateURL(ep); err != nil {
			return "", err
		}
		return ep, nil
	}
	repo := settings.DefaultUpdateRepo
	if c != nil && strings.TrimSpace(c.Repo) != "" {
		repo = strings.TrimSpace(c.Repo)
	}
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", fmt.Errorf("%w: repo must be owner/name, got %q", ErrInvalidURL, repo)
	}
	return fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest",
		url.PathEscape(parts[0]), url.PathEscape(parts[1])), nil
}

func (c *Checker) effectiveOS() string {
	if c != nil && strings.TrimSpace(c.TargetOS) != "" {
		return strings.ToLower(strings.TrimSpace(c.TargetOS))
	}
	return runtime.GOOS
}

func (c *Checker) effectiveArch() string {
	if c != nil && strings.TrimSpace(c.TargetArch) != "" {
		return strings.ToLower(strings.TrimSpace(c.TargetArch))
	}
	return runtime.GOARCH
}

func (c *Checker) checkTimeout() time.Duration {
	if c != nil && c.Timeout > 0 {
		return c.Timeout
	}
	return DefaultCheckTimeout
}

func (c *Checker) downloadTimeout() time.Duration {
	if c != nil && c.DownloadTimeout > 0 {
		return c.DownloadTimeout
	}
	return DefaultDownloadTimeout
}

func (c *Checker) maxManifestBytes() int64 {
	if c != nil && c.MaxManifestBytes > 0 {
		return c.MaxManifestBytes
	}
	return DefaultMaxManifestBytes
}

func (c *Checker) maxChecksumsBytes() int64 {
	if c != nil && c.MaxChecksumsBytes > 0 {
		return c.MaxChecksumsBytes
	}
	return DefaultMaxChecksumsBytes
}

func (c *Checker) maxAssetBytes() int64 {
	if c != nil && c.MaxAssetBytes > 0 {
		return c.MaxAssetBytes
	}
	return DefaultMaxAssetBytes
}

func (c *Checker) userAgent() string {
	if c != nil && strings.TrimSpace(c.UserAgent) != "" {
		return strings.TrimSpace(c.UserAgent)
	}
	return DefaultUserAgent
}

func (c *Checker) httpClient(timeout time.Duration) http.Client {
	client := http.Client{Timeout: timeout}
	if c != nil && c.HTTPClient != nil {
		client = *c.HTTPClient
		if client.Timeout <= 0 || client.Timeout > timeout {
			client.Timeout = timeout
		}
	}
	prevRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("too many redirects")
		}
		if err := c.validateURL(req.URL.String()); err != nil {
			return err
		}
		if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return fmt.Errorf("%w: refusing https to %s redirect downgrade", ErrInvalidURL, req.URL.Scheme)
		}
		if len(via) > 0 && !isLoopbackHost(via[0].URL.Hostname()) && isPrivateOrLocalHost(req.URL.Hostname()) {
			return fmt.Errorf("%w: refusing redirect to private or local address", ErrInvalidURL)
		}
		// net/http copies the previous URL, including path and query tokens.
		req.Header.Del("Referer")
		if prevRedirect != nil {
			return prevRedirect(req, via)
		}
		return nil
	}
	return client
}

func (c *Checker) fetchBounded(ctx context.Context, rawURL string, timeout time.Duration, maxBytes int64, accept string) ([]byte, error) {
	if err := c.validateURL(rawURL); err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := c.httpClient(timeout)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent())
	if accept != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("updater: request failed: %w", sanitizeTransportError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: HTTP %d", ErrHTTPStatus, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("%w: payload exceeded %d bytes", ErrAssetTooLarge, maxBytes)
	}
	return body, nil
}

func (c *Checker) validateURL(rawURL string) error {
	allowHTTP := c != nil && c.AllowInsecureHTTP
	return validateHTTPURLWithPolicy(rawURL, allowHTTP)
}

// sanitizeTransportError strips the *url.Error wrapper (and therefore the full
// request URL, which may contain credentials or query tokens) while preserving
// the underlying error for errors.Is/errors.As checks.
func sanitizeTransportError(err error) error {
	if err == nil {
		return nil
	}
	var uerr *url.Error
	if errors.As(err, &uerr) && uerr.Err != nil {
		return uerr.Err
	}
	return err
}

func validateHTTPURL(rawURL string) error {
	return validateHTTPURLWithPolicy(rawURL, false)
}

func validateHTTPURLWithPolicy(rawURL string, allowInsecureHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: malformed URL", ErrInvalidURL)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		return nil
	case "http":
		if allowInsecureHTTP || isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("%w: plaintext http scheme is only allowed for loopback hosts", ErrInvalidURL)
	default:
		return fmt.Errorf("%w: scheme %q not allowed", ErrInvalidURL, u.Scheme)
	}
}

func normalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	return strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
}

func isLoopbackHost(host string) bool {
	h := normalizeHost(host)
	if h == "localhost" {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().IsLoopback()
	}
	return false
}

func isPrivateOrLocalHost(host string) bool {
	if isLoopbackHost(host) {
		return true
	}
	h := normalizeHost(host)
	if h == "" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		ip = ip.Unmap()
		return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
	}
	return false
}

func sanitizeAssetFileName(assetName, assetURL string) (string, error) {
	name := strings.TrimSpace(assetName)
	if name == "" && assetURL != "" {
		if u, err := url.Parse(assetURL); err == nil {
			name = filepath.Base(u.Path)
		}
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("%w: unsafe asset name %q", ErrAssetMissing, assetName)
	}
	return name, nil
}

func decodeManifestAssets(raw json.RawMessage) ([]rawAsset, map[string]rawAsset, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil, nil
	}
	if trimmed[0] == '[' {
		var list []rawAsset
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, nil, err
		}
		for i := range list {
			list[i].Name, _ = sanitizeAssetFileName(list[i].Name, list[i].downloadURL())
		}
		return list, nil, nil
	}
	if trimmed[0] == '{' {
		var m map[string]rawAsset
		if err := json.Unmarshal(trimmed, &m); err != nil {
			return nil, nil, err
		}
		norm := make(map[string]rawAsset, len(m))
		list := make([]rawAsset, 0, len(m))
		for k, v := range m {
			v.Name, _ = sanitizeAssetFileName(v.Name, v.downloadURL())
			norm[strings.ToLower(strings.TrimSpace(k))] = v
			list = append(list, v)
		}
		return list, norm, nil
	}
	return nil, nil, errors.New("expected array or object")
}

func findChecksumsAsset(assets []rawAsset) (rawAsset, bool) {
	for _, a := range assets {
		lower := strings.ToLower(strings.TrimSpace(a.Name))
		if lower == "sha256sums" || lower == "sha256sums.txt" || lower == "checksums.txt" || strings.HasSuffix(lower, "sha256sums") {
			if a.downloadURL() != "" {
				return a, true
			}
		}
	}
	return rawAsset{}, false
}

func selectPlatformAsset(assets []rawAsset, targetOS, targetArch, preferredKind string) (rawAsset, bool) {
	targetOS = strings.ToLower(strings.TrimSpace(targetOS))
	targetArch = strings.ToLower(strings.TrimSpace(targetArch))
	preferredKind = strings.ToLower(strings.TrimSpace(preferredKind))

	bestScore := -1
	var best rawAsset
	found := false

	for _, a := range assets {
		if a.downloadURL() == "" {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(a.Name))
		if name == "" {
			continue
		}
		tokens := splitAssetTokens(name)
		if !isCompatibleAsset(name, tokens, targetOS, targetArch, preferredKind) {
			continue
		}

		score := 10
		if preferredKind != "" && hasAnyToken(tokens, []string{preferredKind}) {
			score += 50
		}

		switch targetOS {
		case "android":
			score += 40
			if !hasAnyToken(tokens, []string{"debug"}) {
				score += 10
			}
		default:
			if hasAnyToken(tokens, []string{"desktop"}) {
				score += 30
			} else if hasAnyToken(tokens, []string{"gui"}) {
				score += 20
			} else if hasAnyToken(tokens, []string{"client"}) {
				score += 10
			}
			if targetOS == "windows" && (strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".exe")) {
				score += 5
			}
			if targetOS == "linux" && (strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")) {
				score += 5
			}
		}

		if score > bestScore {
			bestScore = score
			best = a
			found = true
		}
	}
	return best, found
}

func isArchiveAssetName(name string) bool {
	return strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz") || strings.HasSuffix(name, ".zip")
}

func isCompatibleAsset(name string, tokens []string, targetOS, targetArch, preferredKind string) bool {
	targetOS = strings.ToLower(strings.TrimSpace(targetOS))
	targetArch = strings.ToLower(strings.TrimSpace(targetArch))
	preferredKind = strings.ToLower(strings.TrimSpace(preferredKind))

	// Skip checksum/signature/non-client artifacts.
	if strings.Contains(name, "sha256") || strings.HasSuffix(name, ".sig") || strings.HasSuffix(name, ".asc") {
		return false
	}
	// Never auto-select debug or unsigned builds; release workflow publishes
	// only the signed protom-android-arm64-release.apk.
	if hasAnyToken(tokens, []string{"debug", "unsigned"}) {
		return false
	}
	if hasAnyToken(tokens, []string{"server", "relay", "vps"}) {
		return false
	}
	if !hasAnyToken(tokens, osTokens(targetOS)) || !hasAnyToken(tokens, archTokens(targetArch)) {
		return false
	}

	if targetOS == "android" || preferredKind == "android" {
		// Android self-update requires an installable APK, never an AAR or archive.
		return targetOS == "android" && strings.HasSuffix(name, ".apk")
	}

	// Reject mobile / metadata / non-desktop extensions.
	for _, badExt := range []string{".apk", ".aar", ".txt", ".md", ".json", ".yaml", ".yml", ".sums", ".sum"} {
		if strings.HasSuffix(name, badExt) {
			return false
		}
	}

	switch targetOS {
	case "windows":
		if !strings.HasSuffix(name, ".zip") && !strings.HasSuffix(name, ".exe") {
			return false
		}
	case "linux":
		for _, badExt := range []string{".exe", ".msi", ".dmg", ".pkg", ".dll", ".deb", ".rpm", ".snap", ".flatpak", ".appimage", ".tar", ".xz", ".bz2", ".zst", ".7z", ".rar"} {
			if strings.HasSuffix(name, badExt) {
				return false
			}
		}
	case "darwin":
		for _, badExt := range []string{".exe", ".msi", ".dll", ".dmg", ".pkg", ".deb", ".rpm", ".snap", ".flatpak", ".appimage", ".tar", ".xz", ".bz2", ".zst", ".7z", ".rar"} {
			if strings.HasSuffix(name, badExt) {
				return false
			}
		}
	}

	// Enforce product compatibility for the requested AssetKind.
	switch preferredKind {
	case "gui":
		// GUI accepts a dedicated GUI binary/archive OR a desktop bundle archive
		// (which packages protom-gui alongside protom-desktop). Never protom-client
		// or a standalone non-archive protom-desktop binary.
		if hasAnyToken(tokens, []string{"gui"}) {
			return true
		}
		return hasAnyToken(tokens, []string{"desktop"}) && isArchiveAssetName(name)
	case "desktop":
		return hasAnyToken(tokens, []string{"desktop"})
	case "client":
		return hasAnyToken(tokens, []string{"client"})
	case "":
		return true
	default:
		return hasAnyToken(tokens, []string{preferredKind})
	}
}

var assetTokenReplacer = strings.NewReplacer(
	"x86_64", "x8664",
	"x86-64", "x8664",
	"arm64_v8a", "arm64",
	"arm64-v8a", "arm64",
	"armeabi_v7a", "armv7",
	"armeabi-v7a", "armv7",
)

func splitAssetTokens(name string) []string {
	norm := assetTokenReplacer.Replace(strings.ToLower(strings.TrimSpace(name)))
	return strings.FieldsFunc(norm, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '/'
	})
}

func hasAnyToken(tokens, candidates []string) bool {
	for _, t := range tokens {
		for _, c := range candidates {
			if t == c {
				return true
			}
		}
	}
	return false
}

func osTokens(goos string) []string {
	switch strings.ToLower(goos) {
	case "windows":
		return []string{"windows", "win", "win64"}
	case "darwin":
		return []string{"darwin", "macos", "osx"}
	case "linux":
		return []string{"linux"}
	case "android":
		return []string{"android"}
	default:
		return []string{strings.ToLower(goos)}
	}
}

func archTokens(goarch string) []string {
	switch strings.ToLower(goarch) {
	case "amd64":
		return []string{"amd64", "x8664", "x64"}
	case "arm64":
		return []string{"arm64", "aarch64", "v8a"}
	case "386":
		return []string{"386", "i386", "i686", "x86"}
	case "arm":
		return []string{"arm", "armv7", "v7a"}
	default:
		return []string{strings.ToLower(goarch)}
	}
}
