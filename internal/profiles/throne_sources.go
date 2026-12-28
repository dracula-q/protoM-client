package profiles

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	throneRemoteRoutePrefix = "throne://remoteroute/"
	throneRoutePrefix       = "throne://route/"
	maxThronePayloadBytes   = 2 * 1024 * 1024 // 2 MiB cap for route profile payloads
	maxThroneRemoteLinks    = 64              // cap entries in one country index
	maxThroneRulesPerProf   = 512             // cap rules in one Throne route profile
)

var (
	// ErrInvalidThronePayload is returned when a throne://remoteroute/ or throne://route/ payload is invalid.
	ErrInvalidThronePayload = errors.New("profiles: invalid Throne route payload")
)

// ThroneRemoteRouteRef is one decoded entry from a throne://remoteroute/ Base64 list (URL#Name).
type ThroneRemoteRouteRef struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// ThroneRouteRule is one ordered rule decoded from a throne://route/ JSON profile or .json rule array.
type ThroneRouteRule struct {
	Outbound        string   `json:"outbound,omitempty"`
	RuleSets        []string `json:"rule_set,omitempty"`
	Domains         []string `json:"domain,omitempty"`
	DomainSuffixes  []string `json:"domain_suffix,omitempty"`
	DomainKeywords  []string `json:"domain_keyword,omitempty"`
	IPCIDRs         []string `json:"ip_cidr,omitempty"`
	IPIsPrivate     bool     `json:"ip_is_private,omitempty"`
	Protocols       []string `json:"protocol,omitempty"`
	ProcessNames    []string `json:"process_name,omitempty"`
	ProcessPaths    []string `json:"process_path,omitempty"`
	Invert          bool     `json:"invert,omitempty"`
	UnsupportedKeys []string `json:"unsupported_keys,omitempty"`
}

// ThroneRouteProfile is the data-only decoded representation of a Throne route profile (R3).
type ThroneRouteProfile struct {
	Kind                string            `json:"kind"`
	Version             int               `json:"v"`
	Name                string            `json:"name,omitempty"`
	DefaultOutbound     string            `json:"default_outbound,omitempty"`
	HasDefaultOutbound  bool              `json:"has_default_outbound"`
	Rules               []ThroneRouteRule `json:"rules,omitempty"`
	RuleSetDependencies []string          `json:"rule_set_dependencies,omitempty"`
	HandlesDNS          bool              `json:"handles_dns,omitempty"`
	HandlesPrivateIP    bool              `json:"handles_private_ip,omitempty"`
	UnsupportedFeatures []string          `json:"unsupported_features,omitempty"`
}

// ThroneSRSEntry maps a named Throne rule_set tag (from srslist.h) to its declarative HTTPS URL & metadata.
type ThroneSRSEntry struct {
	Tag           string   `json:"tag"`
	Kind          string   `json:"kind"` // "geosite" or "geoip"
	NameEN        string   `json:"name_en"`
	NameRU        string   `json:"name_ru"`
	Country       string   `json:"country,omitempty"`
	Service       string   `json:"service,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	URL           string   `json:"url"`
	Mirrors       []string `json:"mirrors,omitempty"`
	SourceLicense string   `json:"source_license"`
}

// decodeBase64Flexible decodes standard or URL-safe Base64, tolerating missing '=' padding
// and embedded whitespace/newlines (R3).
func decodeBase64Flexible(raw string) ([]byte, error) {
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		default:
			return r
		}
	}, strings.TrimSpace(raw))
	if cleaned == "" {
		return nil, fmt.Errorf("%w: empty base64 payload", ErrInvalidThronePayload)
	}
	if len(cleaned) > maxThronePayloadBytes*2 {
		return nil, fmt.Errorf("%w: base64 payload exceeds size limit", ErrInvalidThronePayload)
	}
	// Strip any existing padding and decode with RawStdEncoding or RawURLEncoding.
	unpadded := strings.TrimRight(cleaned, "=")
	if strings.ContainsAny(unpadded, "-_") {
		return base64.RawURLEncoding.DecodeString(unpadded)
	}
	if out, err := base64.RawStdEncoding.DecodeString(unpadded); err == nil {
		return out, nil
	}
	return base64.RawURLEncoding.DecodeString(unpadded)
}

// DecodeThroneRemoteRouteList safely decodes a Throne country index payload
// (`throne://remoteroute/<base64>` of `URL#name` lines) as pure data without executing URIs (R3).
func DecodeThroneRemoteRouteList(raw string) ([]ThroneRemoteRouteRef, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty remote route list", ErrInvalidThronePayload)
	}
	if len(trimmed) > maxThronePayloadBytes {
		return nil, fmt.Errorf("%w: payload exceeds size limit", ErrInvalidThronePayload)
	}

	var decodedText string
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, throneRemoteRoutePrefix) {
		payload := trimmed[len(throneRemoteRoutePrefix):]
		b, err := decodeBase64Flexible(payload)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid remoteroute base64: %s", ErrInvalidThronePayload, RedactError(err))
		}
		decodedText = string(b)
	} else {
		// Also accept already-decoded plain URL#name lines.
		decodedText = trimmed
	}

	lines := strings.Split(strings.ReplaceAll(decodedText, "\r\n", "\n"), "\n")
	var out []ThroneRemoteRouteRef
	seenURL := make(map[string]bool)
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if len(out) >= maxThroneRemoteLinks {
			return nil, fmt.Errorf("%w: remote route list exceeds %d entries", ErrInvalidThronePayload, maxThroneRemoteLinks)
		}
		rawURL, name, hasHash := strings.Cut(line, "#")
		rawURL = strings.TrimSpace(rawURL)
		if _, err := ValidateRemoteRuleSetURL(rawURL); err != nil {
			return nil, fmt.Errorf("%w: invalid route entry URL: %s", ErrInvalidThronePayload, RedactError(err))
		}
		if seenURL[rawURL] {
			continue
		}
		seenURL[rawURL] = true
		cleanName := ""
		if hasHash {
			cleanName = SanitizeText(strings.TrimSpace(name))
		}
		if cleanName == "" {
			parts := strings.Split(strings.TrimRight(rawURL, "/"), "/")
			cleanName = SanitizeText(parts[len(parts)-1])
		}
		out = append(out, ThroneRemoteRouteRef{
			Name: cleanName,
			URL:  rawURL,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: remote route list contains zero valid entries", ErrInvalidThronePayload)
	}
	return out, nil
}

// DecodeThroneRouteProfile safely decodes either:
//  1. A `throne://route/<base64>` JSON payload (`kind=throne-route-profile`, `v=1`, `default_outbound`, ordered `rules`), OR
//  2. A raw JSON object (`kind=throne-route-profile`), OR
//  3. A raw `.json` array of rule objects (no `default_outbound`).
//
// It preserves rule order, DNS & private IP handling, both named `rule_set` tags and direct HTTPS URLs,
// and reports any unsupported predicates explicitly without silently broadening them (R3).
func DecodeThroneRouteProfile(raw []byte) (ThroneRouteProfile, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return ThroneRouteProfile{}, fmt.Errorf("%w: empty route profile", ErrInvalidThronePayload)
	}
	if len(trimmed) > maxThronePayloadBytes {
		return ThroneRouteProfile{}, fmt.Errorf("%w: route profile exceeds size limit", ErrInvalidThronePayload)
	}

	jsonBytes := trimmed
	if len(trimmed) >= len(throneRoutePrefix) && strings.EqualFold(string(trimmed[:len(throneRoutePrefix)]), throneRoutePrefix) {
		b, err := decodeBase64Flexible(string(trimmed[len(throneRoutePrefix):]))
		if err != nil {
			return ThroneRouteProfile{}, fmt.Errorf("%w: invalid route base64: %s", ErrInvalidThronePayload, RedactError(err))
		}
		jsonBytes = bytes.TrimSpace(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}))
	}
	if len(jsonBytes) == 0 {
		return ThroneRouteProfile{}, fmt.Errorf("%w: decoded route profile is empty", ErrInvalidThronePayload)
	}

	var prof ThroneRouteProfile
	var rawRules []json.RawMessage

	switch jsonBytes[0] {
	case '{':
		var env struct {
			Kind            string            `json:"kind"`
			Version         int               `json:"v"`
			Name            string            `json:"name"`
			DefaultOutbound string            `json:"default_outbound"`
			Rules           []json.RawMessage `json:"rules"`
		}
		if err := json.Unmarshal(jsonBytes, &env); err != nil {
			return ThroneRouteProfile{}, fmt.Errorf("%w: invalid JSON object: %s", ErrInvalidThronePayload, RedactError(err))
		}
		if env.Kind != "" && !strings.EqualFold(strings.TrimSpace(env.Kind), "throne-route-profile") {
			return ThroneRouteProfile{}, fmt.Errorf("%w: unsupported kind %q", ErrInvalidThronePayload, SanitizeText(env.Kind))
		}
		if env.Version != 0 && env.Version != 1 {
			return ThroneRouteProfile{}, fmt.Errorf("%w: unsupported throne route version %d (supported: 1)", ErrInvalidThronePayload, env.Version)
		}
		prof.Kind = "throne-route-profile"
		prof.Version = 1
		if env.Version > 0 {
			prof.Version = env.Version
		}
		prof.Name = SanitizeText(strings.TrimSpace(env.Name))
		if defOut := normalizeThroneOutbound(env.DefaultOutbound); defOut != "" {
			prof.DefaultOutbound = defOut
			prof.HasDefaultOutbound = true
		} else if strings.TrimSpace(env.DefaultOutbound) != "" {
			return ThroneRouteProfile{}, fmt.Errorf("%w: unsupported default_outbound %q", ErrInvalidThronePayload, SanitizeText(env.DefaultOutbound))
		}
		rawRules = env.Rules
	case '[':
		if err := json.Unmarshal(jsonBytes, &rawRules); err != nil {
			return ThroneRouteProfile{}, fmt.Errorf("%w: invalid JSON rule array: %s", ErrInvalidThronePayload, RedactError(err))
		}
		prof.Kind = "throne-rule-array"
		prof.Version = 1
		prof.HasDefaultOutbound = false
	default:
		return ThroneRouteProfile{}, fmt.Errorf("%w: expected throne://route/ or JSON payload", ErrInvalidThronePayload)
	}

	if len(rawRules) > maxThroneRulesPerProf {
		return ThroneRouteProfile{}, fmt.Errorf("%w: rule count %d exceeds limit %d", ErrInvalidThronePayload, len(rawRules), maxThroneRulesPerProf)
	}

	seenDep := make(map[string]bool)
	seenUnsupported := make(map[string]bool)
	addUnsupported := func(feat string) {
		if feat != "" && !seenUnsupported[feat] {
			seenUnsupported[feat] = true
			prof.UnsupportedFeatures = append(prof.UnsupportedFeatures, feat)
		}
	}

	knownRuleKeys := map[string]bool{
		"outbound":       true,
		"action":         true,
		"rule_set":       true,
		"domain":         true,
		"domain_suffix":  true,
		"domain_keyword": true,
		"ip_cidr":        true,
		"ip_is_private":  true,
		"protocol":       true,
		"process_name":   true,
		"process_path":   true,
		"invert":         true,
		"name":           true,
		"type":           true,
		"simple_action":  true,
		"no_drop":        true,
	}

	for _, rawRule := range rawRules {
		var rawMap map[string]json.RawMessage
		if err := json.Unmarshal(rawRule, &rawMap); err != nil {
			return ThroneRouteProfile{}, fmt.Errorf("%w: invalid rule object: %s", ErrInvalidThronePayload, RedactError(err))
		}

		var parsed struct {
			Outbound      string        `json:"outbound"`
			Action        string        `json:"action"`
			RuleSet       stringOrSlice `json:"rule_set"`
			Domain        stringOrSlice `json:"domain"`
			DomainSuffix  stringOrSlice `json:"domain_suffix"`
			DomainKeyword stringOrSlice `json:"domain_keyword"`
			IPCIDR        stringOrSlice `json:"ip_cidr"`
			IPIsPrivate   bool          `json:"ip_is_private"`
			Protocol      stringOrSlice `json:"protocol"`
			ProcessName   stringOrSlice `json:"process_name"`
			ProcessPath   stringOrSlice `json:"process_path"`
			Invert        bool          `json:"invert"`
		}
		if err := json.Unmarshal(rawRule, &parsed); err != nil {
			return ThroneRouteProfile{}, fmt.Errorf("%w: invalid rule fields: %s", ErrInvalidThronePayload, RedactError(err))
		}

		var unsupKeys []string
		for k := range rawMap {
			if !knownRuleKeys[k] {
				unsupKeys = append(unsupKeys, SanitizeText(k))
				addUnsupported(SanitizeText(k))
			}
		}
		slices.Sort(unsupKeys)
		if parsed.Invert {
			addUnsupported("invert")
		}

		outbound := normalizeThroneOutbound(parsed.Outbound)
		if outbound == "" && parsed.Action != "" {
			outbound = normalizeThroneOutbound(parsed.Action)
		}

		for _, proto := range parsed.Protocol {
			if strings.EqualFold(strings.TrimSpace(proto), "dns") {
				prof.HandlesDNS = true
			}
		}
		if parsed.IPIsPrivate {
			prof.HandlesPrivateIP = true
		}

		cleanRuleSets := make([]string, 0, len(parsed.RuleSet))
		for _, rsRef := range parsed.RuleSet {
			ref := strings.TrimSpace(rsRef)
			if ref == "" {
				continue
			}
			// If it is a URL, validate strict HTTPS!
			if strings.Contains(ref, "://") {
				if _, err := ValidateRemoteRuleSetURL(ref); err != nil {
					return ThroneRouteProfile{}, fmt.Errorf("%w: unsafe rule_set URL: %s", ErrInvalidThronePayload, RedactError(err))
				}
			}
			cleanRuleSets = append(cleanRuleSets, ref)
			key := strings.ToLower(ref)
			if !seenDep[key] {
				seenDep[key] = true
				prof.RuleSetDependencies = append(prof.RuleSetDependencies, ref)
			}
		}

		prof.Rules = append(prof.Rules, ThroneRouteRule{
			Outbound:        outbound,
			RuleSets:        cleanRuleSets,
			Domains:         slices.Clone(parsed.Domain),
			DomainSuffixes:  slices.Clone(parsed.DomainSuffix),
			DomainKeywords:  slices.Clone(parsed.DomainKeyword),
			IPCIDRs:         slices.Clone(parsed.IPCIDR),
			IPIsPrivate:     parsed.IPIsPrivate,
			Protocols:       slices.Clone(parsed.Protocol),
			ProcessNames:    slices.Clone(parsed.ProcessName),
			ProcessPaths:    slices.Clone(parsed.ProcessPath),
			Invert:          parsed.Invert,
			UnsupportedKeys: unsupKeys,
		})
	}

	return prof, nil
}

func normalizeThroneOutbound(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "proxy", "vpn", "select":
		return RouteActionProxy
	case "direct", "bypass":
		return RouteActionDirect
	case "block", "reject":
		return RouteActionBlock
	case "dns-out", "hijack-dns", "dns":
		return "dns-out"
	default:
		return ""
	}
}

// ResolveThroneRuleSetRef resolves either a direct HTTPS URL or a named Throne srslist.h tag
// (e.g. "geoip-ru", "geosite-youtube") into a RuleSetSourcePart without executing anything (R3).
func ResolveThroneRuleSetRef(ref string) (RuleSetSourcePart, bool) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return RuleSetSourcePart{}, false
	}
	if strings.Contains(trimmed, "://") {
		if _, err := ValidateRemoteRuleSetURL(trimmed); err != nil {
			return RuleSetSourcePart{}, false
		}
		return RuleSetSourcePart{
			Tag:      trimmed,
			URL:      trimmed,
			Required: true,
		}, true
	}
	if entry, ok := LookupThroneSRSIndex(trimmed); ok {
		return RuleSetSourcePart{
			Tag:      entry.Tag,
			URL:      entry.URL,
			Mirrors:  slices.Clone(entry.Mirrors),
			Required: true,
		}, true
	}
	return RuleSetSourcePart{}, false
}

// LookupThroneSRSIndex looks up a named GeoSite/GeoIP tag in the declarative Throne index.
func LookupThroneSRSIndex(tag string) (ThroneSRSEntry, bool) {
	want := strings.ToLower(strings.TrimSpace(tag))
	if want == "" {
		return ThroneSRSEntry{}, false
	}
	for _, e := range throneSRSDeclarativeIndex {
		if strings.ToLower(e.Tag) == want {
			cp := e
			cp.Tags = slices.Clone(e.Tags)
			cp.Mirrors = slices.Clone(e.Mirrors)
			return cp, true
		}
	}
	return ThroneSRSEntry{}, false
}

// ListThroneSRSIndex returns a copy of the declarative GeoSite/GeoIP service & country index
// derived from verified Throne routeprofiles srslist.h (never compiled/executed at runtime).
func ListThroneSRSIndex() []ThroneSRSEntry {
	out := make([]ThroneSRSEntry, len(throneSRSDeclarativeIndex))
	for i, e := range throneSRSDeclarativeIndex {
		cp := e
		cp.Tags = slices.Clone(e.Tags)
		cp.Mirrors = slices.Clone(e.Mirrors)
		out[i] = cp
	}
	return out
}

func throneGeoSite(slug, nameEN, nameRU, country, service string, tags ...string) ThroneSRSEntry {
	tag := "geosite-" + slug
	return ThroneSRSEntry{
		Tag:           tag,
		Kind:          "geosite",
		NameEN:        nameEN,
		NameRU:        nameRU,
		Country:       country,
		Service:       service,
		Tags:          append([]string{tag, slug, "geosite"}, tags...),
		URL:           "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/" + slug + ".srs",
		Mirrors:       []string{"https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/" + tag + ".srs"},
		SourceLicense: "GPL-3.0-only (MetaCubeX/meta-rules-dat, SagerNet/sing-geosite)",
	}
}

func throneGeoIP(slug, nameEN, nameRU, country, service string, tags ...string) ThroneSRSEntry {
	tag := "geoip-" + slug
	var mirrors []string
	// SagerNet no longer publishes these GeoIP slugs; avoid advertising dead mirrors.
	if slug != "private" && slug != "telegram" && slug != "cloudflare" {
		mirrors = []string{"https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/" + tag + ".srs"}
	}
	return ThroneSRSEntry{
		Tag:           tag,
		Kind:          "geoip",
		NameEN:        nameEN,
		NameRU:        nameRU,
		Country:       country,
		Service:       service,
		Tags:          append([]string{tag, slug, "geoip"}, tags...),
		URL:           "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/" + slug + ".srs",
		Mirrors:       mirrors,
		SourceLicense: "GPL-3.0-only (MetaCubeX/meta-rules-dat, SagerNet/sing-geoip)",
	}
}

var throneSRSDeclarativeIndex = []ThroneSRSEntry{
	// Country & Regional GeoIP / GeoSite (Throne Profile_Russia / Profile_Iran / Profile_China dependencies)
	throneGeoIP("ru", "GeoIP Russia", "GeoIP Россия (подсети РФ)", "RU", "", "russia", ".ru", ".рф"),
	{
		Tag:           "geosite-ru",
		Kind:          "geosite",
		NameEN:        "GeoSite .RU Domains",
		NameRU:        "GeoSite домены .RU",
		Country:       "RU",
		Tags:          []string{"geosite-ru", "ru", "geosite", "russia", ".ru", ".рф", "xn--p1ai"},
		URL:           "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/country/geosite-ru.srs",
		SourceLicense: "GPL-3.0-only (hiddify/hiddify-geo)",
	},
	throneGeoSite("category-ru", "GeoSite Russian Services", "GeoSite российские сервисы", "RU", "", "russia", ".ru", ".рф"),
	{
		Tag:           "geosite-ru-available-only-inside",
		Kind:          "geosite",
		NameEN:        "GeoSite RU Domestic-Only",
		NameRU:        "GeoSite доступные только из РФ",
		Country:       "RU",
		Tags:          []string{"geosite-ru-available-only-inside", "ru-available-only-inside", "geosite", "russia", ".ru", ".рф", "banks", "gov"},
		URL:           "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/rule-set-geosite/geosite-ru-available-only-inside.srs",
		SourceLicense: "GPL-3.0-only (RunetFreedom)",
	},
	{
		Tag:           "geoip-ru-blocked",
		Kind:          "geoip",
		NameEN:        "GeoIP Russia Blocked (RunetFreedom)",
		NameRU:        "GeoIP заблокированные РФ (RunetFreedom)",
		Country:       "RU",
		Tags:          []string{"geoip-ru-blocked", "russia", "blocked", "runetfreedom", "geoip"},
		URL:           "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/rule-set-geoip/geoip-ru-blocked.srs",
		SourceLicense: "GPL-3.0-only (RunetFreedom)",
	},
	{
		Tag:           "geosite-ru-blocked",
		Kind:          "geosite",
		NameEN:        "GeoSite Russia Blocked (RunetFreedom)",
		NameRU:        "GeoSite заблокированные РФ (RunetFreedom)",
		Country:       "RU",
		Tags:          []string{"geosite-ru-blocked", "russia", "blocked", "runetfreedom", "geosite"},
		URL:           "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/rule-set-geosite/geosite-ru-blocked.srs",
		SourceLicense: "GPL-3.0-only (RunetFreedom)",
	},
	{
		Tag:     "geoip-ir",
		Kind:    "geoip",
		NameEN:  "GeoIP Iran",
		NameRU:  "GeoIP Иран",
		Country: "IR",
		Tags:    []string{"geoip-ir", "ir", "geoip", "iran", ".ir"},
		URL:     "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geoip-ir.srs",
		Mirrors: []string{
			"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/ir.srs",
			"https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-ir.srs",
		},
		SourceLicense: "GPL-3.0-only (Chocolate4U/Iran-sing-box-rules, MetaCubeX/meta-rules-dat, SagerNet/sing-geoip)",
	},
	{
		Tag:           "geosite-ir",
		Kind:          "geosite",
		NameEN:        "GeoSite .IR Domains",
		NameRU:        "GeoSite домены .IR",
		Country:       "IR",
		Tags:          []string{"geosite-ir", "ir", "geosite", "iran", ".ir"},
		URL:           "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geosite-ir.srs",
		SourceLicense: "GPL-3.0-only (Chocolate4U/Iran-sing-box-rules)",
	},
	{
		Tag:     "geosite-category-ir",
		Kind:    "geosite",
		NameEN:  "GeoSite Iranian Services",
		NameRU:  "GeoSite иранские сервисы",
		Country: "IR",
		Tags:    []string{"geosite-category-ir", "category-ir", "geosite", "iran", ".ir"},
		URL:     "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geosite-category-ir.srs",
		Mirrors: []string{
			"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ir.srs",
			"https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ir.srs",
		},
		SourceLicense: "GPL-3.0-only (Chocolate4U/Iran-sing-box-rules, MetaCubeX/meta-rules-dat, SagerNet/sing-geosite)",
	},
	throneGeoIP("cn", "GeoIP China", "GeoIP Китай", "CN", "", "china", ".cn"),
	throneGeoSite("cn", "GeoSite China Domestic", "GeoSite китайские сервисы", "CN", "", "china", ".cn"),
	throneGeoSite("geolocation-!cn", "GeoSite Non-CN / International", "GeoSite зарубежные сервисы (!CN)", "CN", "", "china", "blocked", "gfw"),
	throneGeoIP("private", "GeoIP Private / LAN", "GeoIP локальные сети / LAN", "global", "", "lan", "private"),
	throneGeoSite("private", "GeoSite Private / Local", "GeoSite локальные домены", "global", "", "lan", "private"),
	throneGeoSite("category-ads-all", "GeoSite Ads & Trackers", "GeoSite реклама и трекеры", "global", "ads", "ads", "adblock", "trackers"),

	// Service Groups (R2 searchable GeoSite/GeoIP service groups)
	throneGeoSite("youtube", "YouTube (GeoSite)", "YouTube (группа доменов)", "", "youtube", "video", "google"),
	throneGeoSite("google", "Google Services (GeoSite)", "Сервисы Google (группа доменов)", "", "google", "search", "cloud"),
	throneGeoSite("telegram", "Telegram (GeoSite)", "Telegram (группа доменов)", "", "telegram", "messenger"),
	throneGeoIP("telegram", "Telegram (GeoIP)", "Telegram (IP-подсети)", "", "telegram", "messenger"),
	throneGeoSite("discord", "Discord (GeoSite)", "Discord (группа доменов)", "", "discord", "messenger", "gaming"),
	throneGeoSite("openai", "OpenAI / ChatGPT (GeoSite)", "OpenAI / ChatGPT (группа доменов)", "", "openai", "ai", "chatgpt"),
	throneGeoSite("anthropic", "Anthropic / Claude (GeoSite)", "Anthropic / Claude (группа доменов)", "", "anthropic", "ai", "claude"),
	throneGeoSite("category-ai-!cn", "AI Services Global (GeoSite)", "ИИ-сервисы (группа доменов)", "", "ai", "openai", "claude", "gemini"),
	throneGeoSite("github", "GitHub (GeoSite)", "GitHub (группа доменов)", "", "github", "dev", "git"),
	throneGeoSite("steam", "Steam (GeoSite)", "Steam (группа доменов)", "", "steam", "gaming", "games"),
	throneGeoSite("netflix", "Netflix (GeoSite)", "Netflix (группа доменов)", "", "netflix", "streaming", "video"),
	throneGeoSite("spotify", "Spotify (GeoSite)", "Spotify (группа доменов)", "", "spotify", "music", "streaming"),
	throneGeoSite("twitch", "Twitch (GeoSite)", "Twitch (группа доменов)", "", "twitch", "streaming", "gaming"),
	throneGeoSite("twitter", "X / Twitter (GeoSite)", "X / Twitter (группа доменов)", "", "twitter", "x", "social"),
	throneGeoSite("instagram", "Instagram (GeoSite)", "Instagram (группа доменов)", "", "instagram", "meta", "social"),
	throneGeoSite("facebook", "Facebook (GeoSite)", "Facebook (группа доменов)", "", "facebook", "meta", "social"),
	throneGeoSite("whatsapp", "WhatsApp (GeoSite)", "WhatsApp (группа доменов)", "", "whatsapp", "messenger", "meta"),
	throneGeoSite("apple", "Apple Services (GeoSite)", "Сервисы Apple (группа доменов)", "", "apple", "icloud"),
	throneGeoSite("microsoft", "Microsoft Services (GeoSite)", "Сервисы Microsoft (группа доменов)", "", "microsoft", "windows", "office"),
	throneGeoSite("cloudflare", "Cloudflare (GeoSite)", "Cloudflare (группа доменов)", "", "cloudflare", "cdn"),
	throneGeoIP("cloudflare", "Cloudflare (GeoIP)", "Cloudflare (IP-подсети)", "", "cloudflare", "cdn"),
	throneGeoSite("amazon", "Amazon / AWS (GeoSite)", "Amazon / AWS (группа доменов)", "", "amazon", "aws", "cloud"),
	throneGeoSite("tiktok", "TikTok (GeoSite)", "TikTok (группа доменов)", "", "tiktok", "video", "social"),
	throneGeoSite("reddit", "Reddit (GeoSite)", "Reddit (группа доменов)", "", "reddit", "social"),
	throneGeoSite("wikimedia", "Wikimedia / Wikipedia (GeoSite)", "Wikimedia / Wikipedia (группа доменов)", "", "wikipedia", "wikipedia", "wikimedia", "wiki"),
	throneGeoSite("docker", "Docker (GeoSite)", "Docker (группа доменов)", "", "docker", "dev", "containers"),
	throneGeoSite("jetbrains", "JetBrains (GeoSite)", "JetBrains (группа доменов)", "", "jetbrains", "dev", "ide"),
	throneGeoSite("yandex", "Yandex (GeoSite)", "Яндекс (группа доменов)", "RU", "yandex", "russia", ".ru"),
	throneGeoSite("vk", "VK (GeoSite)", "ВКонтакте (группа доменов)", "RU", "vk", "russia", ".ru", "social"),
	throneGeoSite("category-gov-ru", "Russian Gov Services (GeoSite)", "Госсервисы РФ (группа доменов)", "RU", "gov-ru", "russia", ".ru", ".рф", "gosuslugi"),
	throneGeoSite("category-bank-ru", "Russian Banks (GeoSite)", "Банки РФ (группа доменов)", "RU", "banks-ru", "russia", ".ru", "banks"),
	throneGeoSite("category-games", "Gaming Platforms (GeoSite)", "Игровые платформы (группа доменов)", "", "games", "gaming", "steam"),
	throneGeoSite("category-dev", "Developer Platforms (GeoSite)", "Сервисы разработки (группа доменов)", "", "dev", "github", "docker"),
}
