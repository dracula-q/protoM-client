package profiles

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

// Route rule match types (evaluated top-to-bottom per profile; first match wins).
const (
	RouteMatchDomain        = "domain"         // domain and all subdomains (e.g. "twitch.tv")
	RouteMatchDomainExact   = "domain_exact"   // exact host match only
	RouteMatchDomainSuffix  = "domain_suffix"  // domain suffix (domain and subdomains)
	RouteMatchDomainKeyword = "domain_keyword" // substring keyword in domain
	RouteMatchCIDR          = "cidr"           // IPv4/IPv6 literal or CIDR prefix
	RouteMatchRuleSet       = "rule_set"       // named RuleSet reference (Value = RuleSet.ID)
	RouteMatchApp           = "app"            // OS package name or app identifier
)

// Route rule actions.
const (
	RouteActionDirect = "direct" // bypass VPN directly over physical interface
	RouteActionProxy  = "proxy"  // route via profile's default VPN server/balancer
	RouteActionServer = "server" // pin to specific profile/library server (ServerID / ServerName)
	RouteActionBlock  = "block"  // block/drop traffic
)

// RuleSet sources.
const (
	RuleSetSourceBuiltin = "builtin" // built-in catalog template ("Каталог")
	RuleSetSourceManual  = "manual"  // user-authored manual list ("Вручную")
	RuleSetSourceFile    = "file"    // imported from local file ("Файл")
	RuleSetSourceRemote  = "remote"  // manually updated over HTTPS ("Удалённый HTTPS")
)

// Per-app split-tunnel modes on a profile.
const (
	AppSplitDisabled = "disabled"
	AppSplitExclude  = "exclude"
	AppSplitInclude  = "include"
)

// Built-in rule set IDs.
const (
	BuiltinRuleSetBypassLANID         = "builtin-bypass-lan"
	BuiltinRuleSetBypassRUID          = "builtin-bypass-ru"
	BuiltinRuleSetProxyAntiZapretID   = "builtin-proxy-antizapret"
	BuiltinRuleSetProxyRefilterID     = "builtin-proxy-refilter"
	BuiltinRuleSetProxyRUBlockedID    = "builtin-proxy-ru-blocked"
	BuiltinRuleSetBypassIranID        = "builtin-bypass-iran"
	BuiltinRuleSetBypassChinaID       = "builtin-bypass-china"
	BuiltinRuleSetProxyChinaBlockedID = "builtin-proxy-china-blocked"
	BuiltinRuleSetBlockAdsID          = "builtin-block-ads"
)

// Catch-all handling modes for layered routing add-ons (R1).
const (
	LayerCatchAllInherit  = "inherit"  // matches only; keep profile's own catch-all policy
	LayerCatchAllOverride = "override" // layer proposes its own catch-all policy
)

// Migration hints for lossless catalog upgrades (R3).
const (
	MigrationHintLegacyAntiZapretRefilter = "legacy_antizapret_refilter"
)

// ProfileRuleSetLink binds a shared library RuleSet to one connection profile with
// per-profile activation, visible order, and optional action override (R1).
// Toggling or re-ordering a ProfileRuleSetLink NEVER mutates other profiles or global RuleSet.Enabled.
type ProfileRuleSetLink struct {
	RuleSetID  string `json:"rule_set_id"`
	Enabled    bool   `json:"enabled"`
	Action     string `json:"action,omitempty"` // "", "direct", "proxy", "block", or "server"
	ServerID   string `json:"server_id,omitempty"`
	ServerName string `json:"server_name,omitempty"`
}

// Clone returns a copy of l.
func (l ProfileRuleSetLink) Clone() ProfileRuleSetLink {
	return l
}

// RoutingLayer represents an attached routing preset/add-on layer applied on top of a profile (R1).
// Disabling a layer cleanly restores the profile's personal RoutingRules, AppSplit, RuleSetLinks,
// and DefaultRouteAction without requiring re-entry.
type RoutingLayer struct {
	ID                 string            `json:"id"`
	PresetID           string            `json:"preset_id,omitempty"`
	Name               string            `json:"name,omitempty"`
	Enabled            bool              `json:"enabled"`
	RuleSetIDs         []string          `json:"rule_set_ids,omitempty"`
	RuleActions        map[string]string `json:"rule_actions,omitempty"`
	CatchAllMode       string            `json:"catch_all_mode,omitempty"` // "inherit" (matches only) or "override"
	DefaultRouteAction string            `json:"default_route_action,omitempty"`
	BypassLAN          bool              `json:"bypass_lan,omitempty"`
	DNSMode            string            `json:"dns_mode,omitempty"`
	PrivateIPMode      string            `json:"private_ip_mode,omitempty"`
	SourceVersion      string            `json:"source_version,omitempty"`
}

// Clone returns a deep copy of l.
func (l RoutingLayer) Clone() RoutingLayer {
	cp := l
	cp.RuleSetIDs = slices.Clone(l.RuleSetIDs)
	if len(l.RuleActions) > 0 {
		cp.RuleActions = make(map[string]string, len(l.RuleActions))
		for k, v := range l.RuleActions {
			cp.RuleActions[k] = v
		}
	}
	return cp
}

// NormalizedCatchAllMode returns "override" or "inherit" (default "inherit").
func (l RoutingLayer) NormalizedCatchAllMode() string {
	if strings.EqualFold(strings.TrimSpace(l.CatchAllMode), LayerCatchAllOverride) {
		return LayerCatchAllOverride
	}
	return LayerCatchAllInherit
}

// RuleSetSourcePart describes one logical constituent part of a multi-part RuleSet
// (e.g., geosite + geoip) with optional mirrors for the SAME part (R3).
// Failure of ANY required part aborts the update so partial results are never applied.
type RuleSetSourcePart struct {
	Tag      string   `json:"tag,omitempty"`
	URL      string   `json:"url"`
	Mirrors  []string `json:"mirrors,omitempty"`
	Required bool     `json:"required"`
}

// Clone returns a deep copy of p.
func (p RuleSetSourcePart) Clone() RuleSetSourcePart {
	cp := p
	cp.Mirrors = slices.Clone(p.Mirrors)
	return cp
}

// Canonical RuleSet attachment & activation statuses relative to an active profile.
const (
	RuleSetStatusNotAttached      = "not_attached"
	RuleSetStatusAttachedDisabled = "attached_disabled"
	RuleSetStatusActive           = "active"
)

// RuleSetAttachmentStatus returns the synchronized status of rs relative to meta:
//   - "not_attached": rs is not linked to meta via RuleSetLinks, RoutingLayers, RuleSetIDs, or enabled RouteMatchRuleSet rules
//   - "attached_disabled": rs is attached to meta, but disabled globally OR disabled on this profile's link/layer
//   - "active": rs is attached and enabled on meta AND not globally disabled
func RuleSetAttachmentStatus(rs RuleSet, meta ProfileMeta) string {
	rsID := strings.TrimSpace(rs.ID)
	rsName := strings.TrimSpace(rs.Name)
	if rsID == "" && rsName == "" {
		return RuleSetStatusNotAttached
	}
	attached := false
	enabledOnProfile := false

	// 1. Check explicit per-profile RuleSetLinks (R1 decoupled model).
	for _, link := range meta.RuleSetLinks {
		if strings.EqualFold(strings.TrimSpace(link.RuleSetID), rsID) {
			attached = true
			if link.Enabled {
				enabledOnProfile = true
			}
		}
	}

	// 2. Check attached RoutingLayers (R1 layered preset add-ons).
	for _, layer := range meta.RoutingLayers {
		matchesLayer := false
		for _, sid := range layer.RuleSetIDs {
			if strings.EqualFold(strings.TrimSpace(sid), rsID) {
				matchesLayer = true
				break
			}
		}
		if !matchesLayer && layer.BypassLAN && strings.EqualFold(rsID, BuiltinRuleSetBypassLANID) {
			matchesLayer = true
		}
		if matchesLayer {
			attached = true
			if layer.Enabled {
				enabledOnProfile = true
			}
		}
	}

	// 3. Check explicit RouteMatchRuleSet rules in profile.RoutingRules.
	for _, rr := range meta.RoutingRules {
		if !rr.Enabled || rr.MatchType != RouteMatchRuleSet {
			continue
		}
		val := strings.TrimSpace(rr.Value)
		if val == "" {
			continue
		}
		if (rsID != "" && strings.EqualFold(val, rsID)) || (rsName != "" && strings.EqualFold(val, rsName)) {
			attached = true
			if rs.Enabled {
				enabledOnProfile = true
			}
		}
	}

	// 4. Legacy RuleSetIDs fallback when not already represented in RuleSetLinks/RoutingLayers.
	if !attached {
		for _, id := range meta.RuleSetIDs {
			trimmed := strings.TrimSpace(id)
			if trimmed != "" && rsID != "" && strings.EqualFold(trimmed, rsID) {
				attached = true
				if rs.Enabled {
					enabledOnProfile = true
				}
				break
			}
		}
	}

	if !attached {
		return RuleSetStatusNotAttached
	}
	if rs.GloballyDisabled || !enabledOnProfile {
		return RuleSetStatusAttachedDisabled
	}
	return RuleSetStatusActive
}

// RouteRule defines a single ordered routing rule scoped to a connection profile.
type RouteRule struct {
	ID         string `json:"id"`
	Enabled    bool   `json:"enabled"`
	MatchType  string `json:"match_type"`
	Value      string `json:"value"`
	Action     string `json:"action"`
	ServerID   string `json:"server_id,omitempty"`
	ServerName string `json:"server_name,omitempty"`
	Strict     bool   `json:"strict,omitempty"`
	Comment    string `json:"comment,omitempty"`
}

// Clone returns a copy of r.
func (r RouteRule) Clone() RouteRule {
	return r
}

// AppSplitConfig stores per-profile application split-tunnel rules.
type AppSplitConfig struct {
	Mode string   `json:"mode,omitempty"`
	Apps []string `json:"apps,omitempty"`
}

// Clone returns a deep copy of a.
func (a AppSplitConfig) Clone() AppSplitConfig {
	return AppSplitConfig{
		Mode: a.Mode,
		Apps: slices.Clone(a.Apps),
	}
}

// NormalizedMode returns the canonical app split mode ("disabled", "exclude", or "include").
func (a AppSplitConfig) NormalizedMode() string {
	m := strings.ToLower(strings.TrimSpace(a.Mode))
	switch m {
	case "", "off", AppSplitDisabled:
		return AppSplitDisabled
	case "bypass", AppSplitExclude:
		return AppSplitExclude
	case "only", AppSplitInclude:
		return AppSplitInclude
	default:
		return m
	}
}

// RuleSet is a reusable named collection of domain, suffix, keyword, and CIDR matchers.
type RuleSet struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	Description      string              `json:"description,omitempty"`
	CoverageNote     string              `json:"coverage_note,omitempty"`
	Source           string              `json:"source"`
	TemplateKey      string              `json:"template_key,omitempty"`
	BuiltIn          bool                `json:"built_in,omitempty"`
	Enabled          bool                `json:"enabled"`
	GloballyDisabled bool                `json:"globally_disabled,omitempty"`
	LocalEdited      bool                `json:"local_edited,omitempty"`
	DefaultAction    string              `json:"default_action,omitempty"`
	RemoteURL        string              `json:"remote_url,omitempty"`
	RemoteURLs       []string            `json:"remote_urls,omitempty"`
	SourceParts      []RuleSetSourcePart `json:"source_parts,omitempty"`
	Country          string              `json:"country,omitempty"`
	Tags             []string            `json:"tags,omitempty"`
	MigrationHint    string              `json:"migration_hint,omitempty"`
	SourceVersion    string              `json:"source_version,omitempty"`
	SourceLicense    string              `json:"source_license,omitempty"`
	LastFetchedAt    time.Time           `json:"last_fetched_at,omitempty"`
	LastBytes        int                 `json:"last_bytes,omitempty"`
	LastError        string              `json:"last_error,omitempty"`
	Domains          []string            `json:"domains,omitempty"`
	Suffixes         []string            `json:"suffixes,omitempty"`
	Keywords         []string            `json:"keywords,omitempty"`
	CIDRs            []string            `json:"cidrs,omitempty"`
	UpdatedAt        time.Time           `json:"updated_at"`
}

// EffectiveRemoteURLs returns the deduplicated list of remote HTTPS URLs configured
// on rs (combining RemoteURL and RemoteURLs while preserving order).
func (rs RuleSet) EffectiveRemoteURLs() []string {
	var out []string
	seen := make(map[string]bool)
	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, u := range rs.RemoteURLs {
		add(u)
	}
	if len(out) == 0 {
		add(rs.RemoteURL)
	} else if u := strings.TrimSpace(rs.RemoteURL); u != "" && !seen[u] {
		// Prepend explicit RemoteURL override if it wasn't already part of RemoteURLs.
		out = append([]string{u}, out...)
	}
	return out
}

func isRegionalStarterTemplate(templateKey string) bool {
	switch strings.ToLower(strings.TrimSpace(templateKey)) {
	case "bypass_ru", "bypass_iran", "bypass_china", "proxy_antizapret", "proxy_refilter", "proxy_ru_blocked", "proxy_china_blocked":
		return true
	default:
		return false
	}
}

// CoverageSummary returns an honest, localized description of what rs actually covers
// (explicitly flagging when a regional starter template has offline domain suffixes only
// without GeoIP CIDRs, noting 1-click HTTPS/mirror updates, and showing actual counts + fetch date once updated).
func (rs RuleSet) CoverageSummary(lang string) string {
	isRU := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "ru")
	if isRegionalStarterTemplate(rs.TemplateKey) && len(rs.CIDRs) == 0 && rs.LastFetchedAt.IsZero() {
		if isRU {
			return fmt.Sprintf(
				"Офлайн-стартовый шаблон: только суффиксы доменов (%d доменов, без GeoIP-подсетей). Полную базу GeoSite + GeoIP можно скачать в 1 клик по HTTPS или через зеркало.",
				len(rs.Suffixes)+len(rs.Domains),
			)
		}
		return fmt.Sprintf(
			"Offline starter template: domain suffixes only (%d domains, no GeoIP CIDRs). Full GeoSite + GeoIP database can be fetched in 1 click via HTTPS or mirror.",
			len(rs.Suffixes)+len(rs.Domains),
		)
	}
	if rs.TemplateKey == "block_ads" && rs.LastFetchedAt.IsZero() && len(rs.CIDRs) == 0 && len(rs.Suffixes)+len(rs.Domains) <= 32 {
		if isRU {
			return fmt.Sprintf(
				"Офлайн-стартовый шаблон: %d рекламных доменов. Полный список category-ads-all можно скачать в 1 клик по HTTPS или через зеркало.",
				len(rs.Suffixes)+len(rs.Domains),
			)
		}
		return fmt.Sprintf(
			"Offline starter template: %d ad domains. Full category-ads-all list can be fetched in 1 click via HTTPS or mirror.",
			len(rs.Suffixes)+len(rs.Domains),
		)
	}

	var metaParts []string
	if v := strings.TrimSpace(rs.SourceVersion); v != "" {
		if isRU {
			metaParts = append(metaParts, "версия "+v)
		} else {
			metaParts = append(metaParts, "version "+v)
		}
	}
	if lic := strings.TrimSpace(rs.SourceLicense); lic != "" {
		if isRU {
			metaParts = append(metaParts, "лицензия "+lic)
		} else {
			metaParts = append(metaParts, "license "+lic)
		}
	}
	if !rs.LastFetchedAt.IsZero() {
		d := rs.LastFetchedAt.UTC().Format("2006-01-02")
		if isRU {
			metaParts = append(metaParts, "обновлено "+d)
		} else {
			metaParts = append(metaParts, "fetched "+d)
		}
	}

	var base string
	if isRU {
		base = fmt.Sprintf("Суффиксы: %d · Точные: %d · Ключевые слова: %d · IP/CIDR: %d",
			len(rs.Suffixes), len(rs.Domains), len(rs.Keywords), len(rs.CIDRs))
	} else {
		base = fmt.Sprintf("Suffixes: %d · Exact: %d · Keywords: %d · IP/CIDR: %d",
			len(rs.Suffixes), len(rs.Domains), len(rs.Keywords), len(rs.CIDRs))
	}
	if len(metaParts) > 0 {
		return base + " (" + strings.Join(metaParts, ", ") + ")"
	}
	return base
}

// Clone returns a deep copy of rs.
func (rs RuleSet) Clone() RuleSet {
	cp := rs
	cp.RemoteURLs = slices.Clone(rs.RemoteURLs)
	if len(rs.SourceParts) > 0 {
		cp.SourceParts = make([]RuleSetSourcePart, len(rs.SourceParts))
		for i, p := range rs.SourceParts {
			cp.SourceParts[i] = p.Clone()
		}
	}
	cp.Tags = slices.Clone(rs.Tags)
	cp.Domains = slices.Clone(rs.Domains)
	cp.Suffixes = slices.Clone(rs.Suffixes)
	cp.Keywords = slices.Clone(rs.Keywords)
	cp.CIDRs = slices.Clone(rs.CIDRs)
	return cp
}

// EntryCount returns the total number of match entries in rs.
func (rs RuleSet) EntryCount() int {
	return len(rs.Domains) + len(rs.Suffixes) + len(rs.Keywords) + len(rs.CIDRs)
}

// FormatLines serializes rs into the canonical one-entry-per-line text format
// used by the Rule Sets multiline editor (sets.svg).
// Suffixes are written as plain domains (since domain entries match subdomains by default),
// exact domains as "exact:<domain>", keywords as "keyword:<kw>", and CIDRs as plain CIDR/IP.
func (rs RuleSet) FormatLines() string {
	return (RuleSetEntries{
		Domains:  rs.Domains,
		Suffixes: rs.Suffixes,
		Keywords: rs.Keywords,
		CIDRs:    rs.CIDRs,
	}).FormatLines()
}

// RuleSetEntries holds parsed, normalized entries from a multiline RuleSet text input.
type RuleSetEntries struct {
	Domains  []string `json:"domains,omitempty"`
	Suffixes []string `json:"suffixes,omitempty"`
	Keywords []string `json:"keywords,omitempty"`
	CIDRs    []string `json:"cidrs,omitempty"`
}

// EntryCount returns the total number of parsed entries.
func (e RuleSetEntries) EntryCount() int {
	return len(e.Domains) + len(e.Suffixes) + len(e.Keywords) + len(e.CIDRs)
}

// FormatLines serializes e into canonical lossless one-entry-per-line text preserving
// exact, suffix, keyword, and CIDR types across round-trips.
func (e RuleSetEntries) FormatLines() string {
	var lines []string
	for _, s := range e.Suffixes {
		if t := strings.TrimSpace(s); t != "" {
			if _, err := normalizeAndValidateCIDR(t); err == nil {
				lines = append(lines, "suffix:"+t)
			} else {
				lines = append(lines, t)
			}
		}
	}
	for _, d := range e.Domains {
		if t := strings.TrimSpace(d); t != "" {
			lines = append(lines, "exact:"+t)
		}
	}
	for _, kw := range e.Keywords {
		if t := strings.TrimSpace(kw); t != "" {
			lines = append(lines, "keyword:"+t)
		}
	}
	for _, c := range e.CIDRs {
		if t := strings.TrimSpace(c); t != "" {
			lines = append(lines, t)
		}
	}
	return strings.Join(lines, "\n")
}

// RuleSetDuplicate records a duplicate entry encountered during multiline RuleSet inspection.
type RuleSetDuplicate struct {
	Line          int    `json:"line"`
	FirstSeenLine int    `json:"first_seen_line"`
	Kind          string `json:"kind"` // "exact", "suffix", "keyword", or "cidr"
	Value         string `json:"value"`
}

// RuleSetLineReport contains full line-by-line validation, duplicate diagnostics,
// detected header metadata, unsupported predicate warnings, and deduplicated canonical text.
type RuleSetLineReport struct {
	Entries               RuleSetEntries        `json:"entries"`
	Duplicates            []RuleSetDuplicate    `json:"duplicates,omitempty"`
	Errors                []LineValidationError `json:"errors,omitempty"`
	UnsupportedPredicates []string              `json:"unsupported_predicates,omitempty"`
	DetectedVersion       string                `json:"detected_version,omitempty"`
	DetectedLicense       string                `json:"detected_license,omitempty"`
	CleanedText           string                `json:"cleaned_text"`
}

// DeduplicateRuleSetLines removes duplicate lines while preserving valid entry types
// and returning the cleaned canonical text along with the number of duplicates removed.
func DeduplicateRuleSetLines(text string) (string, int) {
	rep := InspectRuleSetLines(text)
	return rep.CleanedText, len(rep.Duplicates)
}

// ParseRuleSetLines parses multiline text (one domain, IP, CIDR, exact:<domain>,
// suffix:<domain>, or keyword:<text> per line; blank lines and '#'/'//' comments ignored)
// and collects line-numbered sanitized errors without aborting on the first bad line.
func ParseRuleSetLines(text string) (RuleSetEntries, []LineValidationError) {
	rep := InspectRuleSetLines(text)
	return rep.Entries, rep.Errors
}

// InspectRuleSetLines validates multiline RuleSet input line-by-line, preserving
// exact/suffix/keyword/CIDR distinctions, reporting duplicate lines and validation
// errors, extracting optional "# version:" / "# license:" header tags, and generating
// deduplicated CleanedText.
func InspectRuleSetLines(text string) RuleSetLineReport {
	var rep RuleSetLineReport

	firstDomain := make(map[string]int)
	firstSuffix := make(map[string]int)
	firstKeyword := make(map[string]int)
	firstCIDR := make(map[string]int)

	addExact := func(lineNum int, rawVal string) {
		dom, err := normalizeAndValidateDomain(rawVal, false)
		if err != nil {
			rep.Errors = append(rep.Errors, LineValidationError{
				Line:    lineNum,
				Code:    CodeInvalidConfig,
				Field:   fmt.Sprintf("line %d", lineNum),
				Message: SanitizeText(err.Error()),
			})
			return
		}
		if first, dup := firstDomain[dom]; dup {
			rep.Duplicates = append(rep.Duplicates, RuleSetDuplicate{
				Line:          lineNum,
				FirstSeenLine: first,
				Kind:          "exact",
				Value:         dom,
			})
			return
		}
		firstDomain[dom] = lineNum
		rep.Entries.Domains = append(rep.Entries.Domains, dom)
	}

	addSuffix := func(lineNum int, rawVal string) {
		val := strings.TrimSpace(rawVal)
		if strings.HasPrefix(val, "+.") {
			val = strings.TrimPrefix(val, "+.")
		}
		dom, err := normalizeAndValidateDomain(val, true)
		if err != nil {
			rep.Errors = append(rep.Errors, LineValidationError{
				Line:    lineNum,
				Code:    CodeInvalidConfig,
				Field:   fmt.Sprintf("line %d", lineNum),
				Message: SanitizeText(err.Error()),
			})
			return
		}
		if first, dup := firstSuffix[dom]; dup {
			rep.Duplicates = append(rep.Duplicates, RuleSetDuplicate{
				Line:          lineNum,
				FirstSeenLine: first,
				Kind:          "suffix",
				Value:         dom,
			})
			return
		}
		firstSuffix[dom] = lineNum
		rep.Entries.Suffixes = append(rep.Entries.Suffixes, dom)
	}

	addKeyword := func(lineNum int, rawVal string) {
		kw, err := normalizeAndValidateKeyword(rawVal)
		if err != nil {
			rep.Errors = append(rep.Errors, LineValidationError{
				Line:    lineNum,
				Code:    CodeInvalidConfig,
				Field:   fmt.Sprintf("line %d", lineNum),
				Message: SanitizeText(err.Error()),
			})
			return
		}
		if first, dup := firstKeyword[kw]; dup {
			rep.Duplicates = append(rep.Duplicates, RuleSetDuplicate{
				Line:          lineNum,
				FirstSeenLine: first,
				Kind:          "keyword",
				Value:         kw,
			})
			return
		}
		firstKeyword[kw] = lineNum
		rep.Entries.Keywords = append(rep.Entries.Keywords, kw)
	}

	addCIDR := func(lineNum int, rawVal string) {
		pfx, err := normalizeAndValidateCIDR(rawVal)
		if err != nil {
			rep.Errors = append(rep.Errors, LineValidationError{
				Line:    lineNum,
				Code:    CodeInvalidConfig,
				Field:   fmt.Sprintf("line %d", lineNum),
				Message: SanitizeText(err.Error()),
			})
			return
		}
		if first, dup := firstCIDR[pfx]; dup {
			rep.Duplicates = append(rep.Duplicates, RuleSetDuplicate{
				Line:          lineNum,
				FirstSeenLine: first,
				Kind:          "cidr",
				Value:         pfx,
			})
			return
		}
		firstCIDR[pfx] = lineNum
		rep.Entries.CIDRs = append(rep.Entries.CIDRs, pfx)
	}

	normalized := strings.TrimPrefix(text, "\xef\xbb\xbf")
	normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")

	for i, rawLine := range rawLines {
		lineNum := i + 1
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, ";") {
			commentBody := strings.TrimSpace(strings.TrimLeft(line, "#/; \t"))
			lowerComment := strings.ToLower(commentBody)
			switch {
			case strings.HasPrefix(lowerComment, "version:") || strings.HasPrefix(lowerComment, "@version:") || strings.HasPrefix(lowerComment, "@version "):
				if idx := strings.IndexAny(commentBody, ": "); idx >= 0 && rep.DetectedVersion == "" {
					rep.DetectedVersion = SanitizeText(strings.TrimSpace(commentBody[idx+1:]))
				}
			case strings.HasPrefix(lowerComment, "license:") || strings.HasPrefix(lowerComment, "@license:") || strings.HasPrefix(lowerComment, "@license "):
				if idx := strings.IndexAny(commentBody, ": "); idx >= 0 && rep.DetectedLicense == "" {
					rep.DetectedLicense = SanitizeText(strings.TrimSpace(commentBody[idx+1:]))
				}
			case strings.HasPrefix(lowerComment, "spdx-license-identifier:"):
				if idx := strings.IndexByte(commentBody, ':'); idx >= 0 && rep.DetectedLicense == "" {
					rep.DetectedLicense = SanitizeText(strings.TrimSpace(commentBody[idx+1:]))
				}
			}
			continue
		}
		line = stripTrailingLineComment(line)
		if line == "" {
			continue
		}

		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lower, "exact:") || strings.HasPrefix(lower, "full:"):
			idx := strings.IndexByte(line, ':')
			addExact(lineNum, line[idx+1:])

		case strings.HasPrefix(lower, "keyword:"):
			addKeyword(lineNum, line[len("keyword:"):])

		case strings.HasPrefix(lower, "suffix:") || strings.HasPrefix(lower, "domain:"):
			idx := strings.IndexByte(line, ':')
			addSuffix(lineNum, line[idx+1:])

		case strings.HasPrefix(lower, "cidr:") || strings.HasPrefix(lower, "ip:"):
			idx := strings.IndexByte(line, ':')
			addCIDR(lineNum, line[idx+1:])

		case strings.HasPrefix(lower, "domain-suffix,"):
			parts := strings.Split(line, ",")
			if len(parts) >= 2 {
				addSuffix(lineNum, parts[1])
			} else {
				addSuffix(lineNum, "")
			}

		case strings.HasPrefix(lower, "domain,"):
			parts := strings.Split(line, ",")
			if len(parts) >= 2 {
				addExact(lineNum, parts[1])
			} else {
				addExact(lineNum, "")
			}

		case strings.HasPrefix(lower, "domain-keyword,"):
			parts := strings.Split(line, ",")
			if len(parts) >= 2 {
				addKeyword(lineNum, parts[1])
			} else {
				addKeyword(lineNum, "")
			}

		case strings.HasPrefix(lower, "ip-cidr,") || strings.HasPrefix(lower, "ip-cidr6,"):
			parts := strings.Split(line, ",")
			if len(parts) >= 2 {
				addCIDR(lineNum, parts[1])
			} else {
				addCIDR(lineNum, "")
			}

		case strings.HasPrefix(lower, "+."):
			addSuffix(lineNum, line[2:])

		default:
			// Auto-detect CIDR/IP first, otherwise domain suffix.
			if pfx, err := normalizeAndValidateCIDR(line); err == nil {
				if first, dup := firstCIDR[pfx]; dup {
					rep.Duplicates = append(rep.Duplicates, RuleSetDuplicate{
						Line:          lineNum,
						FirstSeenLine: first,
						Kind:          "cidr",
						Value:         pfx,
					})
				} else {
					firstCIDR[pfx] = lineNum
					rep.Entries.CIDRs = append(rep.Entries.CIDRs, pfx)
				}
				continue
			}
			if strings.Contains(line, "/") || strings.Contains(line, ":") {
				rep.Errors = append(rep.Errors, LineValidationError{
					Line:    lineNum,
					Code:    CodeInvalidConfig,
					Field:   fmt.Sprintf("line %d", lineNum),
					Message: "invalid IP address or CIDR prefix",
				})
				continue
			}
			addSuffix(lineNum, line)
		}
	}

	rep.CleanedText = rep.Entries.FormatLines()
	return rep
}

// stripTrailingLineComment strips an inline "# ..." or "// ..." comment only when
// preceded by whitespace so invalid tokens like "bad//host" still report validation errors.
func stripTrailingLineComment(line string) string {
	for i := 1; i < len(line); i++ {
		prev := line[i-1]
		if prev != ' ' && prev != '\t' {
			continue
		}
		if line[i] == '#' || (line[i] == '/' && i+1 < len(line) && line[i+1] == '/') {
			return strings.TrimSpace(line[:i])
		}
	}
	return line
}

// ProfileImpactRef describes how a single profile references a shared Server or RuleSet.
type ProfileImpactRef struct {
	ProfileID    string `json:"profile_id"`
	ProfileName  string `json:"profile_name"`
	InServers    bool   `json:"in_servers,omitempty"`
	InRules      bool   `json:"in_rules,omitempty"`
	IsOnlyServer bool   `json:"is_only_server,omitempty"`
	IsActive     bool   `json:"is_active,omitempty"`
}

// ServerImpact lists all profiles affected by editing or deleting a library server.
type ServerImpact struct {
	ServerID   string             `json:"server_id"`
	ServerName string             `json:"server_name"`
	Profiles   []ProfileImpactRef `json:"profiles,omitempty"`
}

// RuleSetImpact lists all profiles affected by editing or deleting a shared RuleSet.
type RuleSetImpact struct {
	RuleSetID   string             `json:"rule_set_id"`
	RuleSetName string             `json:"rule_set_name"`
	Profiles    []ProfileImpactRef `json:"profiles,omitempty"`
}

// DeleteServerOptions controls safety guards and profile updates when deleting a library server.
type DeleteServerOptions struct {
	// ActiveProfileID identifies the currently active/running profile so its last
	// remaining server can never be deleted silently without explicit replacement or force.
	ActiveProfileID string `json:"active_profile_id,omitempty"`
	// ReplacementServerID replaces the deleted server across all referencing profiles and rules.
	ReplacementServerID string `json:"replacement_server_id,omitempty"`
	// UnlinkFromProfiles removes the server from referencing profiles and cleanly strips
	// any routing rules targeting it when ReplacementServerID is empty.
	UnlinkFromProfiles bool `json:"unlink_from_profiles,omitempty"`
	// DeleteEmptyProfiles removes non-active profiles whose server list becomes empty after unlinking.
	DeleteEmptyProfiles bool `json:"delete_empty_profiles,omitempty"`
	// ForceDeleteActiveLastServer allows deleting/unlinking the last server of ActiveProfileID
	// only after explicit user confirmation.
	ForceDeleteActiveLastServer bool `json:"force_delete_active_last_server,omitempty"`
}

// NormalizeDomainInput normalizes and validates a domain or domain-zone matcher,
// converting Unicode IDN labels (such as ".рф" or "госуслуги.рф") to lowercase
// Punycode ASCII ("xn--p1ai", "xn--c1aaceme9acfqh.xn--p1ai") and stripping
// Throne/sing-box prefixes when allowWildcardPrefix is true ("domain:", "suffix:", "+.", "*.", ".")
// or exact prefixes ("full:", "exact:") when allowWildcardPrefix is false.
func NormalizeDomainInput(raw string, allowWildcardPrefix bool) (string, error) {
	return normalizeAndValidateDomain(raw, allowWildcardPrefix)
}

// NormalizeRouteRuleInput normalizes a RouteRule (matchType, value) pair, supporting
// Throne-style prefixes ("domain:", "suffix:", "full:", "exact:", "keyword:", "ip:", "cidr:", "+.", "*.", ".tld")
// and IDN Punycode conversion.
func NormalizeRouteRuleInput(matchType, value string) (string, string, error) {
	mt := strings.ToLower(strings.TrimSpace(matchType))
	val := strings.TrimSpace(value)
	lowerVal := strings.ToLower(val)

	if mt == "" || mt == RouteMatchDomain || mt == RouteMatchDomainSuffix {
		switch {
		case strings.HasPrefix(lowerVal, "full:") || strings.HasPrefix(lowerVal, "exact:"):
			idx := strings.IndexByte(val, ':')
			mt = RouteMatchDomainExact
			val = strings.TrimSpace(val[idx+1:])
		case strings.HasPrefix(lowerVal, "keyword:"):
			mt = RouteMatchDomainKeyword
			val = strings.TrimSpace(val[len("keyword:"):])
		case strings.HasPrefix(lowerVal, "ip:") || strings.HasPrefix(lowerVal, "cidr:"):
			idx := strings.IndexByte(val, ':')
			mt = RouteMatchCIDR
			val = strings.TrimSpace(val[idx+1:])
		case strings.HasPrefix(lowerVal, "domain:") || strings.HasPrefix(lowerVal, "suffix:"):
			idx := strings.IndexByte(val, ':')
			if mt == "" {
				mt = RouteMatchDomain
			}
			val = strings.TrimSpace(val[idx+1:])
		case strings.HasPrefix(lowerVal, "+."):
			if mt == "" {
				mt = RouteMatchDomain
			}
			val = strings.TrimSpace(val[2:])
		case strings.Contains(val, "/"):
			if pfx, err := normalizeAndValidateCIDR(val); err == nil {
				return RouteMatchCIDR, pfx, nil
			}
		default:
			unbr := strings.TrimSuffix(strings.TrimPrefix(val, "["), "]")
			if ip, err := netip.ParseAddr(unbr); err == nil {
				ip = ip.Unmap()
				return RouteMatchCIDR, netip.PrefixFrom(ip, ip.BitLen()).String(), nil
			}
		}
		if mt == "" {
			mt = RouteMatchDomain
		}
	}

	switch mt {
	case RouteMatchDomain, RouteMatchDomainSuffix:
		dom, err := normalizeAndValidateDomain(val, true)
		if err != nil {
			return "", "", err
		}
		return mt, dom, nil
	case RouteMatchDomainExact:
		dom, err := normalizeAndValidateDomain(val, false)
		if err != nil {
			return "", "", err
		}
		return mt, dom, nil
	case RouteMatchDomainKeyword:
		if strings.HasPrefix(strings.ToLower(val), "keyword:") {
			val = strings.TrimSpace(val[len("keyword:"):])
		}
		kw, err := normalizeAndValidateKeyword(val)
		if err != nil {
			return "", "", err
		}
		return mt, kw, nil
	case RouteMatchCIDR:
		lv := strings.ToLower(val)
		if strings.HasPrefix(lv, "ip:") || strings.HasPrefix(lv, "cidr:") {
			idx := strings.IndexByte(val, ':')
			val = strings.TrimSpace(val[idx+1:])
		}
		cidr, err := normalizeAndValidateCIDR(val)
		if err != nil {
			return "", "", err
		}
		return mt, cidr, nil
	case RouteMatchApp:
		appID, err := normalizeAndValidateAppID(val)
		if err != nil {
			return "", "", err
		}
		return mt, appID, nil
	case RouteMatchRuleSet:
		return mt, strings.TrimSpace(val), nil
	default:
		return "", "", fmt.Errorf("unsupported rule match_type %q", SanitizeText(matchType))
	}
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

func normalizeAndValidateDomain(raw string, allowWildcardPrefix bool) (string, error) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	if allowWildcardPrefix {
		switch {
		case strings.HasPrefix(lower, "domain:"):
			s = strings.TrimSpace(s[len("domain:"):])
		case strings.HasPrefix(lower, "suffix:"):
			s = strings.TrimSpace(s[len("suffix:"):])
		}
		if strings.HasPrefix(s, "+.") {
			s = strings.TrimPrefix(s, "+.")
		} else if strings.HasPrefix(s, "*.") {
			s = strings.TrimPrefix(s, "*.")
		} else if strings.HasPrefix(s, ".") {
			s = strings.TrimPrefix(s, ".")
		}
	} else {
		switch {
		case strings.HasPrefix(lower, "full:"):
			s = strings.TrimSpace(s[len("full:"):])
		case strings.HasPrefix(lower, "exact:"):
			s = strings.TrimSpace(s[len("exact:"):])
		}
	}
	s = strings.TrimSuffix(s, ".")
	if s == "" {
		return "", fmt.Errorf("empty or oversized domain")
	}
	if strings.ContainsAny(s, "*:/\\@ \t\r\n") {
		return "", fmt.Errorf("domain contains invalid characters")
	}
	rawLabels := strings.Split(s, ".")
	labels := make([]string, len(rawLabels))
	for li, rawLbl := range rawLabels {
		if len(rawLbl) == 0 {
			return "", fmt.Errorf("invalid domain label")
		}
		lbl := rawLbl
		if hasNonASCII(lbl) {
			asciiLbl, err := idna.Lookup.ToASCII(lbl)
			if err != nil || asciiLbl == "" {
				return "", fmt.Errorf("invalid IDN domain label")
			}
			lbl = strings.ToLower(asciiLbl)
		} else {
			lbl = strings.ToLower(lbl)
		}
		if len(lbl) == 0 || len(lbl) > 63 {
			return "", fmt.Errorf("invalid domain label")
		}
		if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return "", fmt.Errorf("domain label cannot start or end with '-'")
		}
		for i := 0; i < len(lbl); i++ {
			ch := lbl[i]
			ok := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_'
			if !ok {
				return "", fmt.Errorf("invalid character in domain")
			}
		}
		labels[li] = lbl
	}
	joined := strings.Join(labels, ".")
	if len(joined) == 0 || len(joined) > 253 {
		return "", fmt.Errorf("empty or oversized domain")
	}
	return joined, nil
}

func normalizeAndValidateKeyword(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(s), "keyword:") {
		s = strings.TrimSpace(s[len("keyword:"):])
	}
	if hasNonASCII(s) {
		asciiKw, err := idna.Lookup.ToASCII(s)
		if err != nil || asciiKw == "" {
			return "", fmt.Errorf("keyword contains invalid character")
		}
		s = asciiKw
	}
	s = strings.ToLower(s)
	if s == "" || len(s) > 128 {
		return "", fmt.Errorf("keyword must be 1..128 characters")
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.'
		if !ok {
			return "", fmt.Errorf("keyword contains invalid character")
		}
	}
	return s, nil
}

func normalizeAndValidateCIDR(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("empty IP/CIDR")
	}
	if strings.Contains(s, "/") {
		pfx, err := netip.ParsePrefix(s)
		if err != nil {
			return "", fmt.Errorf("invalid CIDR prefix")
		}
		addr := pfx.Addr()
		bits := pfx.Bits()
		if addr.Is4In6() {
			if bits < 96 {
				return "", fmt.Errorf("IPv4-mapped IPv6 CIDR must have prefix >= 96")
			}
			addr = addr.Unmap()
			bits -= 96
		}
		masked := netip.PrefixFrom(addr, bits).Masked()
		if !masked.IsValid() {
			return "", fmt.Errorf("invalid CIDR prefix")
		}
		return masked.String(), nil
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	ip, err := netip.ParseAddr(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid IP address")
	}
	ip = ip.Unmap()
	return netip.PrefixFrom(ip, ip.BitLen()).String(), nil
}

func normalizeAndValidateAppID(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 256 {
		return "", fmt.Errorf("invalid application identifier")
	}
	if strings.ContainsAny(s, " \t\r\n") {
		return "", fmt.Errorf("application identifier must not contain whitespace")
	}
	return SanitizeText(s), nil
}

func normalizeAndValidateRuleSet(rs RuleSet) (RuleSet, error) {
	cp := rs.Clone()
	cp.ID = strings.TrimSpace(cp.ID)
	cp.Name = SanitizeText(strings.TrimSpace(cp.Name))
	if cp.Name == "" {
		return RuleSet{}, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "rule_set.name",
			Message: "rule set name is required",
		}
	}
	cp.Description = SanitizeText(strings.TrimSpace(cp.Description))
	cp.CoverageNote = SanitizeText(strings.TrimSpace(cp.CoverageNote))
	cp.SourceVersion = SanitizeText(strings.TrimSpace(cp.SourceVersion))
	cp.SourceLicense = SanitizeText(strings.TrimSpace(cp.SourceLicense))
	cp.RemoteURL = strings.TrimSpace(cp.RemoteURL)
	normURLs := make([]string, 0, len(cp.RemoteURLs))
	seenURL := make(map[string]bool, len(cp.RemoteURLs))
	for _, rawU := range cp.RemoteURLs {
		u := strings.TrimSpace(rawU)
		if u == "" || seenURL[u] {
			continue
		}
		if _, uerr := ValidateRemoteRuleSetURL(u); uerr != nil {
			return RuleSet{}, &ValidationError{
				Code:    CodeInvalidConfig,
				Field:   "rule_set.remote_urls",
				Message: SanitizeText(uerr.Error()),
			}
		}
		seenURL[u] = true
		normURLs = append(normURLs, u)
	}
	cp.RemoteURLs = normURLs
	if cp.RemoteURL == "" && len(cp.RemoteURLs) > 0 {
		cp.RemoteURL = cp.RemoteURLs[0]
	}
	if !cp.LastFetchedAt.IsZero() {
		cp.LastFetchedAt = cp.LastFetchedAt.UTC()
	}

	src := strings.ToLower(strings.TrimSpace(cp.Source))
	switch src {
	case "":
		switch {
		case cp.BuiltIn:
			cp.Source = RuleSetSourceBuiltin
		case cp.RemoteURL != "" || len(cp.RemoteURLs) > 0:
			cp.Source = RuleSetSourceRemote
		default:
			cp.Source = RuleSetSourceManual
		}
	case RuleSetSourceBuiltin, RuleSetSourceManual, RuleSetSourceFile, RuleSetSourceRemote:
		cp.Source = src
	default:
		return RuleSet{}, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "rule_set.source",
			Message: "invalid rule set source",
		}
	}
	if cp.Source == RuleSetSourceRemote && cp.RemoteURL == "" && len(cp.RemoteURLs) == 0 {
		return RuleSet{}, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "rule_set.remote_url",
			Message: "remote_url is required for remote rule sets",
		}
	}
	if cp.RemoteURL != "" {
		if _, uerr := ValidateRemoteRuleSetURL(cp.RemoteURL); uerr != nil {
			return RuleSet{}, &ValidationError{
				Code:    CodeInvalidConfig,
				Field:   "rule_set.remote_url",
				Message: SanitizeText(uerr.Error()),
			}
		}
	}
	act := strings.ToLower(strings.TrimSpace(cp.DefaultAction))
	switch act {
	case "":
		cp.DefaultAction = RouteActionDirect
	case RouteActionDirect, RouteActionProxy, RouteActionBlock:
		cp.DefaultAction = act
	default:
		return RuleSet{}, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "rule_set.default_action",
			Message: "default_action must be direct, proxy, or block",
		}
	}

	normDomains := make([]string, 0, len(cp.Domains))
	seenD := make(map[string]bool)
	for _, raw := range cp.Domains {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		d, err := normalizeAndValidateDomain(raw, false)
		if err != nil {
			return RuleSet{}, &ValidationError{Code: CodeInvalidConfig, Field: "rule_set.domains", Message: SanitizeText(err.Error())}
		}
		if !seenD[d] {
			seenD[d] = true
			normDomains = append(normDomains, d)
		}
	}
	cp.Domains = normDomains

	normSuffixes := make([]string, 0, len(cp.Suffixes))
	seenS := make(map[string]bool)
	for _, raw := range cp.Suffixes {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		d, err := normalizeAndValidateDomain(raw, true)
		if err != nil {
			return RuleSet{}, &ValidationError{Code: CodeInvalidConfig, Field: "rule_set.suffixes", Message: SanitizeText(err.Error())}
		}
		if !seenS[d] {
			seenS[d] = true
			normSuffixes = append(normSuffixes, d)
		}
	}
	cp.Suffixes = normSuffixes

	normKeywords := make([]string, 0, len(cp.Keywords))
	seenK := make(map[string]bool)
	for _, raw := range cp.Keywords {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		kw, err := normalizeAndValidateKeyword(raw)
		if err != nil {
			return RuleSet{}, &ValidationError{Code: CodeInvalidConfig, Field: "rule_set.keywords", Message: SanitizeText(err.Error())}
		}
		if !seenK[kw] {
			seenK[kw] = true
			normKeywords = append(normKeywords, kw)
		}
	}
	cp.Keywords = normKeywords

	normCIDRs := make([]string, 0, len(cp.CIDRs))
	seenC := make(map[string]bool)
	for _, raw := range cp.CIDRs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		c, err := normalizeAndValidateCIDR(raw)
		if err != nil {
			return RuleSet{}, &ValidationError{Code: CodeInvalidConfig, Field: "rule_set.cidrs", Message: SanitizeText(err.Error())}
		}
		if !seenC[c] {
			seenC[c] = true
			normCIDRs = append(normCIDRs, c)
		}
	}
	cp.CIDRs = normCIDRs

	return cp, nil
}
