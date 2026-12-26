package subscriptions

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

var (
	// ErrEmptySubscription is returned when a subscription payload contains no profiles.
	ErrEmptySubscription = errors.New("subscriptions: empty subscription payload")
	// ErrInvalidSubscription is returned when a subscription payload cannot be parsed.
	ErrInvalidSubscription = errors.New("subscriptions: invalid subscription payload")
)

// ParsedProfile is a single validated profile extracted from a subscription feed.
type ParsedProfile struct {
	Name          string
	Raw           []byte
	PrimaryServer string
}

// ParsedSubscription holds parsed subscription headers and validated profile entries.
type ParsedSubscription struct {
	Title               string
	UpdateIntervalHours int
	Upload              int64
	Download            int64
	Total               int64
	Expire              int64
	HasUserinfo         bool
	Profiles            []ParsedProfile
}

// ParseSubscription parses HTTP subscription headers and payload bytes into a
// validated ParsedSubscription.
//
// Supported headers:
//   - Profile-Title (plain UTF-8 or "base64:<encoded>")
//   - Profile-Update-Interval (positive integer hours)
//   - Subscription-Userinfo ("upload=...; download=...; total=...; expire=...")
//
// Supported body formats:
//   - Raw newline-separated protom:// links
//   - Standard or URL-safe Base64 encoded protom:// links (or JSON)
//   - JSON array of protom:// links / config objects, or {"profiles": [...]} wrapper,
//     or a single client JSON config object.
func ParseSubscription(body []byte, headers http.Header) (*ParsedSubscription, error) {
	out := &ParsedSubscription{}
	if headers != nil {
		parseHeaders(out, headers)
	}

	trimmed := stripBOMAndSpace(body)
	if len(trimmed) == 0 {
		return nil, ErrEmptySubscription
	}

	if err := parseBody(out, trimmed, false); err != nil {
		return nil, err
	}
	if len(out.Profiles) == 0 {
		return nil, ErrEmptySubscription
	}
	return out, nil
}

func parseHeaders(out *ParsedSubscription, headers http.Header) {
	if title := strings.TrimSpace(headers.Get("Profile-Title")); title != "" {
		out.Title = decodeProfileTitle(title)
	}
	if intervalRaw := strings.TrimSpace(headers.Get("Profile-Update-Interval")); intervalRaw != "" {
		if h, err := strconv.Atoi(intervalRaw); err == nil && h > 0 {
			out.UpdateIntervalHours = h
		}
	}
	if ui := strings.TrimSpace(headers.Get("Subscription-Userinfo")); ui != "" {
		parseUserinfo(out, ui)
	}
}

func decodeProfileTitle(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 7 && strings.EqualFold(raw[:7], "base64:") {
		enc := strings.TrimSpace(raw[7:])
		if decoded, ok := decodeBase64Flexible(enc); ok && utf8.Valid(decoded) {
			return profiles.SanitizeText(strings.TrimSpace(string(decoded)))
		}
	}
	return profiles.SanitizeText(raw)
}

func parseUserinfo(out *ParsedSubscription, headerVal string) {
	parts := strings.Split(headerVal, ";")
	var matched bool
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			continue
		}
		switch k {
		case "upload":
			out.Upload = n
			matched = true
		case "download":
			out.Download = n
			matched = true
		case "total":
			out.Total = n
			matched = true
		case "expire":
			out.Expire = n
			matched = true
		}
	}
	out.HasUserinfo = matched
}

func stripBOMAndSpace(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	return bytes.TrimSpace(b)
}

func parseBody(out *ParsedSubscription, trimmed []byte, decodedOnce bool) error {
	if len(trimmed) == 0 {
		return ErrEmptySubscription
	}

	switch trimmed[0] {
	case '[', '{':
		return parseJSONBody(out, trimmed)
	}

	// Check if payload looks like raw newline-separated protom:// links.
	lines := splitNonCommentLines(string(trimmed))
	if len(lines) == 0 {
		return ErrEmptySubscription
	}
	if hasProtomPrefix(lines[0]) {
		return parseLinkLines(out, lines)
	}

	// Try Base64 / URL-safe Base64 decoding once.
	if !decodedOnce {
		compact := removeWhitespace(string(trimmed))
		if decoded, ok := decodeBase64Flexible(compact); ok && utf8.Valid(decoded) {
			inner := stripBOMAndSpace(decoded)
			if len(inner) > 0 {
				return parseBody(out, inner, true)
			}
		}
	}

	return fmt.Errorf("%w: unrecognized format (expected protom:// links, base64, or JSON)", ErrInvalidSubscription)
}

func parseLinkLines(out *ParsedSubscription, lines []string) error {
	for i, line := range lines {
		p, err := parseSingleLinkEntry(line, "")
		if err != nil {
			return fmt.Errorf("%w: line %d: %s", ErrInvalidSubscription, i+1, profiles.RedactError(err))
		}
		out.Profiles = append(out.Profiles, p)
	}
	return nil
}

func parseSingleLinkEntry(line, explicitName string) (ParsedProfile, error) {
	line = strings.TrimSpace(line)
	link, err := config.ParseLink(line)
	if err != nil {
		return ParsedProfile{}, err
	}
	name := strings.TrimSpace(explicitName)
	if name == "" {
		name = strings.TrimSpace(link.Name)
	}
	if name == "" {
		name = link.Server
	}
	name = profiles.SanitizeText(name)
	return ParsedProfile{
		Name:          name,
		Raw:           []byte(line),
		PrimaryServer: link.Server,
	}, nil
}

func parseJSONBody(out *ParsedSubscription, trimmed []byte) error {
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return fmt.Errorf("%w: invalid JSON array: %s", ErrInvalidSubscription, profiles.RedactError(err))
		}
		return parseJSONProfileArray(out, items)
	}

	// JSON object: either {"profiles": [...], ...} wrapper or a single client config.
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return fmt.Errorf("%w: invalid JSON object: %s", ErrInvalidSubscription, profiles.RedactError(err))
	}
	if rawProfiles, ok := obj["profiles"]; ok {
		if out.Title == "" {
			if t := extractJSONString(obj, "title"); t != "" {
				out.Title = profiles.SanitizeText(t)
			} else if n := extractJSONString(obj, "name"); n != "" {
				out.Title = profiles.SanitizeText(n)
			}
		}
		if out.UpdateIntervalHours == 0 {
			if rawInterval, ok := obj["update_interval"]; ok {
				var h int
				if err := json.Unmarshal(rawInterval, &h); err == nil && h > 0 {
					out.UpdateIntervalHours = h
				}
			}
		}
		var items []json.RawMessage
		if err := json.Unmarshal(rawProfiles, &items); err != nil {
			return fmt.Errorf("%w: profiles must be a JSON array: %s", ErrInvalidSubscription, profiles.RedactError(err))
		}
		return parseJSONProfileArray(out, items)
	}

	p, err := parseJSONProfileEntry(trimmed)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidSubscription, profiles.RedactError(err))
	}
	out.Profiles = append(out.Profiles, p)
	return nil
}

func parseJSONProfileArray(out *ParsedSubscription, items []json.RawMessage) error {
	if len(items) == 0 {
		return ErrEmptySubscription
	}
	for i, item := range items {
		p, err := parseJSONProfileEntry(item)
		if err != nil {
			return fmt.Errorf("%w: profiles[%d]: %s", ErrInvalidSubscription, i, profiles.RedactError(err))
		}
		out.Profiles = append(out.Profiles, p)
	}
	return nil
}

func parseJSONProfileEntry(raw json.RawMessage) (ParsedProfile, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ParsedProfile{}, errors.New("empty profile entry")
	}

	// String entry -> protom:// link.
	if trimmed[0] == '"' {
		var linkStr string
		if err := json.Unmarshal(trimmed, &linkStr); err != nil {
			return ParsedProfile{}, err
		}
		return parseSingleLinkEntry(linkStr, "")
	}

	if trimmed[0] != '{' {
		return ParsedProfile{}, errors.New("profile entry must be a protom:// string or JSON object")
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return ParsedProfile{}, err
	}

	explicitName := extractJSONString(obj, "name")

	// Wrapped link object: {"name": "...", "link": "protom://..."}
	if rawLink, ok := obj["link"]; ok {
		var linkStr string
		if err := json.Unmarshal(rawLink, &linkStr); err != nil {
			return ParsedProfile{}, errors.New("link field must be a string")
		}
		return parseSingleLinkEntry(linkStr, explicitName)
	}

	// Wrapped config object: {"name": "...", "config": {...}}
	var cfgBytes []byte
	if rawCfg, ok := obj["config"]; ok {
		cfgBytes = bytes.TrimSpace(rawCfg)
	} else {
		// Direct config.Client object, optionally carrying a "name" field.
		if _, hasName := obj["name"]; hasName {
			delete(obj, "name")
		}
		if _, hasSOCKS := obj["socks5"]; !hasSOCKS {
			defaultSOCKS, _ := json.Marshal(profiles.DefaultSOCKS5Listen)
			obj["socks5"] = defaultSOCKS
		}
		var err error
		cfgBytes, err = json.Marshal(obj)
		if err != nil {
			return ParsedProfile{}, err
		}
	}

	// If wrapped config omitted socks5, supply default so ImportRaw validates cleanly.
	if rawCfg, ok := obj["config"]; ok {
		if len(cfgBytes) == 0 || cfgBytes[0] != '{' {
			return ParsedProfile{}, errors.New("config field must be a JSON object")
		}
		var cfgMap map[string]json.RawMessage
		if err := json.Unmarshal(rawCfg, &cfgMap); err == nil && cfgMap != nil {
			if _, hasSOCKS := cfgMap["socks5"]; !hasSOCKS {
				defaultSOCKS, _ := json.Marshal(profiles.DefaultSOCKS5Listen)
				cfgMap["socks5"] = defaultSOCKS
				if marshaled, merr := json.Marshal(cfgMap); merr == nil {
					cfgBytes = marshaled
				}
			}
		}
	}

	imp, err := profiles.ImportRaw(cfgBytes, profiles.ImportOptions{Name: explicitName})
	if err != nil {
		return ParsedProfile{}, err
	}
	defer clear(imp.Canonical)

	primaryServer := ""
	if len(imp.Servers) > 0 {
		primaryServer = imp.Servers[0].Server
	}

	return ParsedProfile{
		Name:          imp.Name,
		Raw:           cfgBytes,
		PrimaryServer: primaryServer,
	}, nil
}

func extractJSONString(obj map[string]json.RawMessage, key string) string {
	raw, ok := obj[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func splitNonCommentLines(s string) []string {
	rawLines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

func hasProtomPrefix(s string) bool {
	return len(s) >= 9 && strings.EqualFold(s[:9], "protom://")
}

func removeWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func decodeBase64Flexible(s string) ([]byte, bool) {
	if s == "" {
		return nil, false
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		if decoded, err := enc.DecodeString(s); err == nil && len(decoded) > 0 {
			return decoded, true
		}
	}
	return nil, false
}
