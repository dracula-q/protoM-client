package core

import (
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"

	config "github.com/dracula-q/protoM/apis/profile"
)

var (
	// ErrPinnedServerUnavailable is returned when a connection matches a strict
	// server rule or pin whose target server is unreachable or missing. Even when
	// general failover is enabled, pinned/server rules never silently fall back.
	ErrPinnedServerUnavailable = errors.New("core: pinned server unavailable")

	// ErrConflictingRules is returned when two enabled routing rules or legacy
	// balance.pin entries assign contradictory actions to the same matcher.
	ErrConflictingRules = errors.New("core: conflicting routing rules")
)

// RouteAction defines the disposition of a connection matching a RouteRule or
// falling through to RoutingConfig.DefaultAction.
type RouteAction string

const (
	// RouteActionDirect sends matching traffic directly over the host network.
	RouteActionDirect RouteAction = "direct"
	// RouteActionProxy sends matching traffic through the profile's default balancer.
	RouteActionProxy RouteAction = "proxy"
	// RouteActionBlock drops or rejects matching traffic.
	RouteActionBlock RouteAction = "block"
	// RouteActionServerPrefix routes matching traffic to a specific named server ("server:<name>").
	RouteActionServerPrefix = "server:"
)

// ServerAction returns a RouteAction targeting the named server.
func ServerAction(name string) RouteAction {
	return RouteAction(RouteActionServerPrefix + strings.TrimSpace(name))
}

// Normalized returns the canonical representation of a RouteAction.
// Empty action defaults to RouteActionProxy.
func (a RouteAction) Normalized() RouteAction {
	raw := strings.TrimSpace(string(a))
	if raw == "" {
		return RouteActionProxy
	}
	lower := strings.ToLower(raw)
	switch lower {
	case string(RouteActionDirect):
		return RouteActionDirect
	case string(RouteActionProxy):
		return RouteActionProxy
	case string(RouteActionBlock):
		return RouteActionBlock
	}
	if strings.HasPrefix(lower, RouteActionServerPrefix) {
		target := strings.TrimSpace(raw[len(RouteActionServerPrefix):])
		return RouteAction(RouteActionServerPrefix + target)
	}
	return RouteAction(raw)
}

// TargetServer extracts the target server name when a has the form "server:<name>".
func (a RouteAction) TargetServer() (string, bool) {
	norm := a.Normalized()
	s := string(norm)
	if len(s) > len(RouteActionServerPrefix) && strings.HasPrefix(strings.ToLower(s), RouteActionServerPrefix) {
		name := strings.TrimSpace(s[len(RouteActionServerPrefix):])
		if name != "" {
			return name, true
		}
	}
	return "", false
}

// Validate checks whether a is a syntactically valid RouteAction.
func (a RouteAction) Validate() error {
	norm := a.Normalized()
	switch norm {
	case RouteActionDirect, RouteActionProxy, RouteActionBlock:
		return nil
	}
	if name, ok := norm.TargetServer(); ok && name != "" {
		return nil
	}
	return fmt.Errorf("routing: invalid action %q (must be direct, proxy, block, or server:<name>)", a)
}

// RuleSet is a reusable named collection of domain, CIDR, and/or app matchers
// that can be referenced by one or more RouteRules.
type RuleSet struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description,omitempty"`
	BuiltIn        bool     `json:"built_in,omitempty"`
	Domains        []string `json:"domains,omitempty"`         // exact domain matches (or explicit full:/domain:/suffix:/keyword:/*./.)
	DomainSuffixes []string `json:"domain_suffixes,omitempty"` // suffix match (apex + subdomains)
	DomainKeywords []string `json:"domain_keywords,omitempty"` // case-insensitive substring match
	CIDRs          []string `json:"cidrs,omitempty"`           // IPv4/IPv6 CIDR or single IP literal
	Apps           []string `json:"apps,omitempty"`            // package names / app identifiers
}

// RouteRule is one ordered profile routing rule.
// Rules are evaluated top-to-bottom; the first enabled rule whose criteria match
// wins. Within a rule, if Network is set ("tcp" or "udp") it constrains the
// rule to that transport protocol; any populated destination/app/rule-set matcher
// matches on a union (OR) basis.
type RouteRule struct {
	ID             string      `json:"id,omitempty"`
	Name           string      `json:"name,omitempty"`
	Enabled        *bool       `json:"enabled,omitempty"` // nil means enabled
	Network        string      `json:"network,omitempty"` // "", "tcp", or "udp"
	Domains        []string    `json:"domains,omitempty"`
	DomainSuffixes []string    `json:"domain_suffixes,omitempty"`
	DomainKeywords []string    `json:"domain_keywords,omitempty"`
	CIDRs          []string    `json:"cidrs,omitempty"`
	RuleSets       []string    `json:"rule_sets,omitempty"` // references RuleSet.ID or RuleSet.Name
	Apps           []string    `json:"apps,omitempty"`
	Strict         bool        `json:"strict,omitempty"` // fail closed on ambiguous/conflicting destinations
	Action         RouteAction `json:"action"`
}

// IsEnabled reports whether the rule is active (nil Enabled defaults to true).
func (r RouteRule) IsEnabled() bool {
	return r.Enabled == nil || *r.Enabled
}

// OutboundPolicy describes a profile's default server selection strategy.
type OutboundPolicy struct {
	Mode        string   `json:"mode,omitempty"`         // "single", "site" (default), or "random"
	ServerOrder []string `json:"server_order,omitempty"` // preferred server names/IDs in order
	ActiveCount int      `json:"active_count,omitempty"` // 0 means all configured servers
	Failover    *bool    `json:"failover,omitempty"`     // nil means enabled (true)
}

// NormalizedMode returns the canonical balance mode ("single", "site", or "random").
func (p OutboundPolicy) NormalizedMode() string {
	m := strings.ToLower(strings.TrimSpace(p.Mode))
	if m == "" {
		return "site"
	}
	return m
}

// FailoverEnabled reports whether automatic failover is enabled (default true).
func (p OutboundPolicy) FailoverEnabled() bool {
	return p.Failover == nil || *p.Failover
}

// Validate checks OutboundPolicy fields.
func (p OutboundPolicy) Validate() error {
	switch p.NormalizedMode() {
	case "single", "site", "random":
	default:
		return fmt.Errorf("routing: invalid outbound mode %q (must be single, site, or random)", p.Mode)
	}
	if p.ActiveCount < 0 {
		return fmt.Errorf("routing: outbound active_count cannot be negative (%d)", p.ActiveCount)
	}
	return nil
}

// ApplyOutboundPolicy applies non-empty OutboundPolicy fields onto cfg in place
// (deep-copying cfg.Links before reordering so caller slices are never mutated).
func ApplyOutboundPolicy(cfg *config.Client, policy OutboundPolicy) error {
	if cfg == nil {
		return nil
	}
	if err := policy.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(policy.Mode) != "" {
		cfg.Balance.Mode = policy.NormalizedMode()
	}
	if policy.ActiveCount > 0 {
		cfg.Balance.Active = policy.ActiveCount
	}
	if policy.Failover != nil {
		v := *policy.Failover
		cfg.Balance.Failover = &v
	}
	if len(policy.ServerOrder) > 0 && len(cfg.Links) > 1 {
		linksCopy := append([]string(nil), cfg.Links...)
		servers, err := cfg.Servers()
		if err != nil {
			return err
		}
		if len(servers) == len(linksCopy) {
			names := make([]string, len(servers))
			for i, srv := range servers {
				names[i] = serverDisplayName(srv, i)
			}
			index := config.NewServerNameIndex(names)
			used := make([]bool, len(linksCopy))
			reordered := make([]string, 0, len(linksCopy))
			for _, want := range policy.ServerOrder {
				i, err := index.Lookup(want)
				if errors.Is(err, config.ErrAmbiguousServerName) {
					// Preserve the input order of identically named entries.
					for j, name := range names {
						if !used[j] && strings.TrimSpace(name) == strings.TrimSpace(want) {
							i = j
							break
						}
					}
					if i < 0 {
						return fmt.Errorf("routing: %w %q in server_order", err, want)
					}
				}
				if i >= 0 && !used[i] {
					reordered = append(reordered, linksCopy[i])
					used[i] = true
				}
			}
			for i, link := range linksCopy {
				if !used[i] {
					reordered = append(reordered, link)
				}
			}
			cfg.Links = reordered
		}
	}
	return nil
}

// AppIncludePolicy is an allow-list for profile routing by process. A non-nil
// policy with no apps selects nothing, rather than disabling app selection.
type AppIncludePolicy struct {
	Apps []string `json:"apps,omitempty"`
	// With a separate destination allowlist, package membership admits the
	// flow for destination evaluation; it must not override its fallback.
	UseDestinationFallback bool `json:"use_destination_fallback,omitempty"`
}

// RoutingConfig defines profile-scoped ordered routing rules, reusable rule
// sets, default action, and default outbound selection policy.
type RoutingConfig struct {
	Rules         []RouteRule       `json:"rules,omitempty"`
	RuleSets      []RuleSet         `json:"rule_sets,omitempty"`
	DefaultAction RouteAction       `json:"default_action,omitempty"`
	Outbound      OutboundPolicy    `json:"outbound,omitempty"`
	AppInclude    *AppIncludePolicy `json:"app_include,omitempty"`
	AppExclude    []string          `json:"app_exclude,omitempty"` // outside profile routing entirely
}

// RouteTarget describes a connection target for route evaluation and dry-run testing.
type RouteTarget struct {
	Network    string     `json:"network,omitempty"` // "tcp", "udp", or ""
	Host       string     `json:"host,omitempty"`    // domain name or IP literal
	IP         netip.Addr `json:"-"`                 // optional parsed destination IP
	Port       uint16     `json:"port,omitempty"`
	App        string     `json:"app,omitempty"`
	AppUnknown bool       `json:"app_unknown,omitempty"` // true when OS process attribution was attempted and owner could not be determined (R4)
}

// RouteDecision is the explainable result of evaluating a RouteTarget.
type RouteDecision struct {
	Action           RouteAction `json:"action"`                      // "direct", "proxy", "server:<name>", or "block"
	Outbound         string      `json:"outbound"`                    // "direct", "block", server name, or "proxy" (never claims balancer group is a chosen server!)
	RuleID           string      `json:"rule_id,omitempty"`           // matched RouteRule.ID if Matched is true
	Rule             string      `json:"rule,omitempty"`              // matched rule or rule-set label
	RuleSet          string      `json:"rule_set,omitempty"`          // matched RuleSet name if matched via a RuleSet
	Reason           string      `json:"reason"`                      // e.g. "profile default", "rule:direct", "rule:server", "rule:proxy", "rule:block", "pin", "conflict:shared_ip_pin", "unknown_app_owner"
	Matched          bool        `json:"matched"`                     // true if an explicit rule matched
	Ambiguous        bool        `json:"ambiguous,omitempty"`         // true if evaluated over a shared IP with multiple active DNS domains
	Conflict         bool        `json:"conflict,omitempty"`          // true if failed closed due to conflicting strict/pin rules on a shared IP
	PolicySource     string      `json:"policy_source,omitempty"`     // "active" (live Engine session) or "draft" (dry-run preview)
	InsufficientData bool        `json:"insufficient_data,omitempty"` // true when IP lacks DNS/SNI or process owner is unknown (R2/R4)
	ExplanationEN    string      `json:"explanation_en,omitempty"`
	ExplanationRU    string      `json:"explanation_ru,omitempty"`
}

// BuiltInRuleSets returns standard, technical built-in RuleSets (e.g. LAN/Private).
func BuiltInRuleSets() []RuleSet {
	return []RuleSet{
		{
			ID:             "bypass-lan",
			Name:           "LAN / Private",
			Description:    "Loopback, RFC 1918 private networks, link-local, CGNAT, and local hostnames",
			BuiltIn:        true,
			Domains:        []string{"localhost"},
			DomainSuffixes: []string{"local", "lan", "home.arpa", "localdomain"},
			CIDRs: []string{
				"127.0.0.0/8",
				"10.0.0.0/8",
				"172.16.0.0/12",
				"192.168.0.0/16",
				"169.254.0.0/16",
				"100.64.0.0/10",
				"::1/128",
				"fc00::/7",
				"fe80::/10",
			},
		},
	}
}

// RoutingConfigFromSplit losslessly converts a legacy SplitTunnelConfig into
// an equivalent ordered RoutingConfig.
func RoutingConfigFromSplit(cfg SplitTunnelConfig) RoutingConfig {
	mode := cfg.NormalizedMode()
	if mode == SplitTunnelDisabled {
		return RoutingConfig{
			DefaultAction: RouteActionProxy,
		}
	}

	var exactOrWild []string
	var suffixes []string
	for _, raw := range cfg.Domains {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "*."):
			// Preserve subdomains-only legacy semantics.
			exactOrWild = append(exactOrWild, trimmed)
		case strings.HasPrefix(trimmed, "+."):
			suffixes = append(suffixes, strings.TrimPrefix(trimmed, "+."))
		case strings.HasPrefix(trimmed, "."):
			suffixes = append(suffixes, strings.TrimPrefix(trimmed, "."))
		default:
			// Legacy SplitTunnelConfig bare domains match apex + subdomains.
			suffixes = append(suffixes, trimmed)
		}
	}

	cidrs := make([]string, 0, len(cfg.CIDRs))
	for _, raw := range cfg.CIDRs {
		if t := strings.TrimSpace(raw); t != "" {
			cidrs = append(cidrs, t)
		}
	}
	apps := make([]string, 0, len(cfg.Apps))
	for _, raw := range cfg.Apps {
		if t := strings.TrimSpace(raw); t != "" {
			apps = append(apps, t)
		}
	}

	hasMatchers := len(exactOrWild) > 0 || len(suffixes) > 0 || len(cidrs) > 0 || len(apps) > 0

	switch mode {
	case SplitTunnelExclude:
		out := RoutingConfig{
			DefaultAction: RouteActionProxy,
		}
		if hasMatchers {
			out.Rules = []RouteRule{
				{
					ID:             "split-exclude",
					Name:           "Split Tunnel Exclude",
					Domains:        exactOrWild,
					DomainSuffixes: suffixes,
					CIDRs:          cidrs,
					Apps:           apps,
					Action:         RouteActionDirect,
				},
			}
		}
		return out
	case SplitTunnelInclude:
		out := RoutingConfig{
			DefaultAction: RouteActionDirect,
		}
		if hasMatchers {
			out.Rules = []RouteRule{
				{
					ID:             "split-include",
					Name:           "Split Tunnel Include",
					Domains:        exactOrWild,
					DomainSuffixes: suffixes,
					CIDRs:          cidrs,
					Apps:           apps,
					Action:         RouteActionProxy,
				},
			}
		}
		return out
	default:
		return RoutingConfig{
			DefaultAction: RouteActionProxy,
		}
	}
}

// Validate checks that all rule sets, ordered rules, actions, and outbound policy
// in c are syntactically valid.
func (c RoutingConfig) Validate() error {
	_, err := NewRouter(c)
	return err
}

// ValidateWithServers validates c and additionally verifies that any
// "server:<name>" action references one of knownServers.
func (c RoutingConfig) ValidateWithServers(knownServers []string) error {
	_, err := NewRouter(c, knownServers...)
	return err
}

// ValidateRouting validates cfg (and optionally verifies server:<name> targets
// against knownServers when provided).
func ValidateRouting(cfg RoutingConfig, knownServers ...string) error {
	_, err := NewRouter(cfg, knownServers...)
	return err
}

// EvaluateRoute validates cfg and performs a stateless dry-run route evaluation
// for target.
func EvaluateRoute(cfg RoutingConfig, target RouteTarget) (RouteDecision, error) {
	r, err := NewRouter(cfg)
	if err != nil {
		return RouteDecision{}, err
	}
	return r.Evaluate(target), nil
}

type domainMatchKind int

const (
	domainMatchExact domainMatchKind = iota
	domainMatchSuffix
	domainMatchSubdomainOnly
	domainMatchKeyword
)

type compiledDomainMatcher struct {
	kind  domainMatchKind
	value string
}

func (d *domainSet) single() (compiledDomainMatcher, bool) {
	if d.count() != 1 {
		return compiledDomainMatcher{}, false
	}
	for v := range d.exact {
		return compiledDomainMatcher{kind: domainMatchExact, value: v}, true
	}
	for v := range d.suffix {
		return compiledDomainMatcher{kind: domainMatchSuffix, value: v}, true
	}
	for v := range d.subdomainOnly {
		return compiledDomainMatcher{kind: domainMatchSubdomainOnly, value: v}, true
	}
	if len(d.keywords) == 1 {
		return compiledDomainMatcher{kind: domainMatchKeyword, value: d.keywords[0]}, true
	}
	return compiledDomainMatcher{}, false
}

// appSet matches Android package names and Desktop process names/paths:
//   - Case-insensitive executable basename match with or without ".exe"
//   - Case-insensitive exact path match with normalized "/" separators
//   - Case-insensitive normalized "/" path suffix match at path boundaries
type appSet struct {
	basenames    map[string]struct{} // bare executable names / Android package IDs (lowercase, with & without .exe)
	exactPaths   map[string]struct{} // exact normalized path entries containing "/"
	pathSuffixes []string            // "/..." boundary suffixes for path-qualified entries
	suffixSet    map[string]struct{}
	rawSet       map[string]struct{}
	firstRaw     string
}

func normalizeAppPath(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	for len(s) > 1 && strings.HasSuffix(s, "/") {
		s = strings.TrimSuffix(s, "/")
	}
	return s
}

func appBasenameAndStem(norm string) (base, stem string) {
	base = norm
	if idx := strings.LastIndexByte(norm, '/'); idx >= 0 {
		base = norm[idx+1:]
	}
	stem = strings.TrimSuffix(base, ".exe")
	if stem == "" {
		stem = base
	}
	return base, stem
}

func (a *appSet) add(raw string) {
	norm := normalizeAppPath(raw)
	if norm == "" {
		return
	}
	if a.rawSet == nil {
		a.rawSet = make(map[string]struct{})
	}
	if _, dup := a.rawSet[norm]; !dup {
		if a.firstRaw == "" {
			a.firstRaw = norm
		}
		a.rawSet[norm] = struct{}{}
	}
	if strings.ContainsRune(norm, '/') {
		if a.exactPaths == nil {
			a.exactPaths = make(map[string]struct{})
		}
		a.exactPaths[norm] = struct{}{}
		// Absolute paths (Windows drive-letter "c:/..." or Unix leading "/...") match
		// exact path ONLY so two binaries at different paths (e.g. /usr/bin/app vs
		// /opt/chroot/usr/bin/app) are NEVER confused (R4).
		// Relative path suffixes (e.g. "mozilla firefox/firefox.exe") match at "/" boundaries.
		isWinDrive := len(norm) >= 2 && norm[0] >= 'a' && norm[0] <= 'z' && norm[1] == ':'
		isAbsUnix := strings.HasPrefix(norm, "/")
		if !isWinDrive && !isAbsUnix {
			sfx := "/" + norm
			if a.suffixSet == nil {
				a.suffixSet = make(map[string]struct{})
			}
			if _, ok := a.suffixSet[sfx]; !ok {
				a.suffixSet[sfx] = struct{}{}
				a.pathSuffixes = append(a.pathSuffixes, sfx)
			}
		}
		return
	}
	if a.basenames == nil {
		a.basenames = make(map[string]struct{})
	}
	base, stem := appBasenameAndStem(norm)
	a.basenames[base] = struct{}{}
	a.basenames[stem] = struct{}{}
}

func (a *appSet) count() int {
	return len(a.rawSet)
}

func (a *appSet) empty() bool {
	return len(a.rawSet) == 0
}

func (a *appSet) match(targetNorm string) bool {
	if targetNorm == "" || a.empty() {
		return false
	}
	if len(a.exactPaths) > 0 {
		if _, ok := a.exactPaths[targetNorm]; ok {
			return true
		}
	}
	if len(a.basenames) > 0 {
		base, stem := appBasenameAndStem(targetNorm)
		if _, ok := a.basenames[base]; ok {
			return true
		}
		if stem != base {
			if _, ok := a.basenames[stem]; ok {
				return true
			}
		}
	}
	for _, sfx := range a.pathSuffixes {
		if strings.HasSuffix(targetNorm, sfx) {
			return true
		}
	}
	return false
}

type compiledMatcherGroup struct {
	label   string
	domains domainSet
	cidrs   []netip.Prefix
	cidrIdx cidrSet
	apps    appSet
}

func (g *compiledMatcherGroup) hasAny() bool {
	return !g.domains.empty() || len(g.cidrs) > 0 || !g.apps.empty()
}

func (g *compiledMatcherGroup) hasDomains() bool {
	return !g.domains.empty()
}

func (g *compiledMatcherGroup) hasApps() bool {
	return !g.apps.empty()
}

func (g *compiledMatcherGroup) matchDomain(host string) bool {
	return g.domains.match(host)
}

func (g *compiledMatcherGroup) matchIP(ip netip.Addr) bool {
	if !ip.IsValid() || g.cidrIdx.empty() {
		return false
	}
	return g.cidrIdx.contains(ip)
}

func (g *compiledMatcherGroup) matchApp(app string) bool {
	return g.apps.match(app)
}

type compiledRule struct {
	id         string
	label      string
	network    string // "", "tcp", "udp"
	action     RouteAction
	direct     compiledMatcherGroup
	ruleSets   []*compiledMatcherGroup
	matchAll   bool // true if network-only catch-all rule
	hasDomains bool
	strict     bool
	isPin      bool
	appOnly    bool
}

func (r *compiledRule) matchNetwork(netName string) bool {
	if r.network == "" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(netName), r.network)
}

func (r *compiledRule) matchHost(host string) (matched bool, matchedSet string) {
	if host == "" {
		return false, ""
	}
	if r.direct.matchDomain(host) {
		return true, ""
	}
	for _, rs := range r.ruleSets {
		if rs.matchDomain(host) {
			return true, rs.label
		}
	}
	return false, ""
}

func (r *compiledRule) matchIP(ip netip.Addr) (matched bool, matchedSet string) {
	if !ip.IsValid() {
		return false, ""
	}
	if r.direct.matchIP(ip) {
		return true, ""
	}
	for _, rs := range r.ruleSets {
		if rs.matchIP(ip) {
			return true, rs.label
		}
	}
	return false, ""
}

func (r *compiledRule) matchApp(app string) (matched bool, matchedSet string) {
	if app == "" {
		return false, ""
	}
	if r.direct.matchApp(app) {
		return true, ""
	}
	for _, rs := range r.ruleSets {
		if rs.matchApp(app) {
			return true, rs.label
		}
	}
	return false, ""
}

type routerDNSEntry struct {
	domain string
	expiry time.Time
}

const (
	defaultRouterDNSCap   = 4096
	maxRouterDomainsPerIP = 8
	maxRouterDNSTTL       = 1 * time.Hour
)

// Router is a compiled, thread-safe routing evaluator supporting ordered
// profile rules, named rule sets, and a bounded TTL-aware DNS domain cache.
type Router struct {
	cfg           RoutingConfig
	rules         []compiledRule
	defaultAction RouteAction
	hasDomains    bool
	hasApps       bool
	appInclude    *appSet
	appExclude    *appSet

	cacheMu  sync.RWMutex
	ipCache  map[netip.Addr][]routerDNSEntry
	maxCache int
	now      func() time.Time
}

// NewRouter validates and compiles cfg into a thread-safe Router.
// If knownServers is non-empty, every "server:<name>" action is also checked
// against knownServers and resolved to its canonical spelling.
func NewRouter(cfg RoutingConfig, knownServers ...string) (*Router, error) {
	if err := cfg.Outbound.Validate(); err != nil {
		return nil, err
	}
	defaultAction := cfg.DefaultAction.Normalized()
	if err := defaultAction.Validate(); err != nil {
		return nil, fmt.Errorf("routing default_action: %w", err)
	}

	serverIndex := config.NewServerNameIndex(knownServers)
	resolveServer := func(a RouteAction) (RouteAction, error) {
		if srv, ok := a.TargetServer(); ok && len(knownServers) > 0 {
			i, err := serverIndex.Lookup(srv)
			if err != nil {
				return "", fmt.Errorf("routing: action %q references %w %q", a, err, srv)
			}
			return ServerAction(knownServers[i]), nil
		}
		return a, nil
	}
	defaultAction, err := resolveServer(defaultAction)
	if err != nil {
		return nil, err
	}

	// Compile RuleSets (by ID and by Name, case-insensitive).
	setsByKey := make(map[string]*compiledMatcherGroup, len(cfg.RuleSets)*2)
	for i, rs := range cfg.RuleSets {
		id := strings.TrimSpace(rs.ID)
		name := strings.TrimSpace(rs.Name)
		if id == "" && name == "" {
			return nil, fmt.Errorf("routing: rule_set[%d] must have id or name", i)
		}
		label := name
		if label == "" {
			label = id
		}
		grp, err := compileMatcherGroup(label, rs.Domains, rs.DomainSuffixes, rs.DomainKeywords, rs.CIDRs, rs.Apps)
		if err != nil {
			return nil, fmt.Errorf("routing: rule_set %q: %w", label, err)
		}
		if id != "" {
			key := strings.ToLower(id)
			if _, dup := setsByKey[key]; dup {
				return nil, fmt.Errorf("routing: duplicate rule_set id %q", id)
			}
			setsByKey[key] = &grp
		}
		if name != "" {
			key := strings.ToLower(name)
			if _, exists := setsByKey[key]; !exists {
				setsByKey[key] = &grp
			}
		}
	}

	// Also allow referencing built-in rule sets by ID/name if not explicitly overridden.
	for _, bi := range BuiltInRuleSets() {
		idKey := strings.ToLower(bi.ID)
		nameKey := strings.ToLower(bi.Name)
		if _, exists := setsByKey[idKey]; exists {
			continue
		}
		grp, err := compileMatcherGroup(bi.Name, bi.Domains, bi.DomainSuffixes, bi.DomainKeywords, bi.CIDRs, bi.Apps)
		if err != nil {
			continue
		}
		setsByKey[idKey] = &grp
		if _, exists := setsByKey[nameKey]; !exists {
			setsByKey[nameKey] = &grp
		}
	}

	compiled := make([]compiledRule, 0, len(cfg.Rules))
	anyDomains := false
	anyApps := false
	for i, rr := range cfg.Rules {
		action := rr.Action.Normalized()
		if err := action.Validate(); err != nil {
			return nil, fmt.Errorf("routing: rule[%d]: %w", i, err)
		}
		action, err := resolveServer(action)
		if err != nil {
			return nil, fmt.Errorf("routing: rule[%d]: %w", i, err)
		}
		netName := strings.ToLower(strings.TrimSpace(rr.Network))
		switch netName {
		case "", "tcp", "udp":
		default:
			return nil, fmt.Errorf("routing: rule[%d]: invalid network %q (must be empty, tcp, or udp)", i, rr.Network)
		}

		label := strings.TrimSpace(rr.Name)
		if label == "" {
			label = strings.TrimSpace(rr.ID)
		}
		if label == "" {
			label = fmt.Sprintf("rule-%d", i+1)
		}

		directGrp, err := compileMatcherGroup(label, rr.Domains, rr.DomainSuffixes, rr.DomainKeywords, rr.CIDRs, rr.Apps)
		if err != nil {
			return nil, fmt.Errorf("routing: rule[%d] (%s): %w", i, label, err)
		}

		var refSets []*compiledMatcherGroup
		for _, ref := range rr.RuleSets {
			refKey := strings.ToLower(strings.TrimSpace(ref))
			if refKey == "" {
				continue
			}
			grp, ok := setsByKey[refKey]
			if !ok {
				return nil, fmt.Errorf("routing: rule[%d] (%s): unknown rule_set %q", i, label, ref)
			}
			refSets = append(refSets, grp)
		}

		hasAnyMatcher := directGrp.hasAny() || len(refSets) > 0
		if !hasAnyMatcher && netName == "" {
			return nil, fmt.Errorf("routing: rule[%d] (%s): rule has no match criteria", i, label)
		}

		if !rr.IsEnabled() {
			continue
		}

		ruleHasDomains := directGrp.hasDomains()
		if !ruleHasDomains {
			for _, rs := range refSets {
				if rs.hasDomains() {
					ruleHasDomains = true
					break
				}
			}
		}
		if ruleHasDomains {
			anyDomains = true
		}
		ruleHasApps := directGrp.hasApps()
		if !ruleHasApps {
			for _, rs := range refSets {
				if rs.hasApps() {
					ruleHasApps = true
					break
				}
			}
		}
		if ruleHasApps {
			anyApps = true
		}

		idStr := strings.TrimSpace(rr.ID)
		_, isServerTarget := action.TargetServer()
		isPin := strings.HasPrefix(idStr, "pin:")
		appOnly := !directGrp.apps.empty() && directGrp.domains.empty() && len(directGrp.cidrs) == 0 && len(refSets) == 0
		compiled = append(compiled, compiledRule{
			id:         idStr,
			label:      label,
			network:    netName,
			action:     action,
			direct:     directGrp,
			ruleSets:   refSets,
			matchAll:   !hasAnyMatcher && netName != "",
			hasDomains: ruleHasDomains,
			strict:     rr.Strict || isServerTarget || isPin,
			isPin:      isPin,
			appOnly:    appOnly,
		})
	}

	if err := detectRuleConflicts(compiled); err != nil {
		return nil, err
	}

	var include *appSet
	var exclude *appSet
	if len(cfg.AppExclude) > 0 {
		if cfg.AppInclude != nil {
			return nil, errors.New("routing: application allowlist and exclusion list are mutually exclusive")
		}
		exclude = new(appSet)
		for _, raw := range cfg.AppExclude {
			exclude.add(raw)
		}
		anyApps = anyApps || !exclude.empty()
	}
	if cfg.AppInclude != nil {
		include = new(appSet)
		for _, raw := range cfg.AppInclude.Apps {
			include.add(raw)
		}
		anyApps = anyApps || !include.empty()
	}

	return &Router{
		cfg:           cloneRoutingConfig(cfg, defaultAction),
		rules:         compiled,
		defaultAction: defaultAction,
		hasDomains:    anyDomains,
		hasApps:       anyApps,
		appInclude:    include,
		appExclude:    exclude,
		ipCache:       make(map[netip.Addr][]routerDNSEntry),
		maxCache:      defaultRouterDNSCap,
		now:           time.Now,
	}, nil
}

func compileMatcherGroup(label string, domains, suffixes, keywords, cidrs, apps []string) (compiledMatcherGroup, error) {
	grp := compiledMatcherGroup{label: label}

	for _, raw := range domains {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		m, err := parseRouteDomainEntry(trimmed)
		if err != nil {
			return compiledMatcherGroup{}, fmt.Errorf("invalid domain %q: %w", raw, err)
		}
		switch m.kind {
		case domainMatchExact:
			grp.domains.addExact(m.value)
		case domainMatchSuffix:
			grp.domains.addSuffix(m.value)
		case domainMatchSubdomainOnly:
			grp.domains.addSubdomainOnly(m.value)
		case domainMatchKeyword:
			grp.domains.addKeyword(m.value)
		}
	}
	for _, raw := range suffixes {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimPrefix(trimmed, "+.")
		dr, err := parseDomainRule("." + strings.TrimPrefix(trimmed, "."))
		if err != nil {
			return compiledMatcherGroup{}, fmt.Errorf("invalid domain suffix %q: %w", raw, err)
		}
		grp.domains.addSuffix(dr.base)
	}
	for _, raw := range keywords {
		kw := normalizeKeyword(raw)
		if kw == "" {
			continue
		}
		if strings.ContainsAny(kw, " \t\r\n/\\") {
			return compiledMatcherGroup{}, fmt.Errorf("invalid domain keyword %q", raw)
		}
		grp.domains.addKeyword(kw)
	}
	if len(cidrs) > 0 {
		grp.cidrs = make([]netip.Prefix, 0, len(cidrs))
		for _, raw := range cidrs {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			pfx, err := parseCIDROrIP(trimmed)
			if err != nil {
				return compiledMatcherGroup{}, fmt.Errorf("invalid CIDR/IP %q: %w", raw, err)
			}
			grp.cidrs = append(grp.cidrs, pfx)
		}
		grp.cidrIdx = buildCIDRSet(grp.cidrs)
	}
	for _, raw := range apps {
		grp.apps.add(raw)
	}
	return grp, nil
}

func normalizeKeyword(raw string) string {
	kw := strings.TrimSpace(raw)
	if kw == "" {
		return ""
	}
	if isASCII(kw) {
		return strings.ToLower(kw)
	}
	if ascii, err := idna.Lookup.ToASCII(kw); err == nil && ascii != "" {
		return strings.ToLower(ascii)
	}
	return strings.ToLower(kw)
}

func parseRouteDomainEntry(raw string) (compiledDomainMatcher, error) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "keyword:"):
		kw := normalizeKeyword(s[len("keyword:"):])
		if kw == "" || strings.ContainsAny(kw, " \t\r\n/\\") {
			return compiledDomainMatcher{}, fmt.Errorf("invalid keyword matcher")
		}
		return compiledDomainMatcher{kind: domainMatchKeyword, value: kw}, nil
	case strings.HasPrefix(lower, "suffix:"):
		rest := strings.TrimSpace(s[len("suffix:"):])
		rest = strings.TrimPrefix(rest, "+.")
		dr, err := parseDomainRule("." + strings.TrimPrefix(rest, "."))
		if err != nil {
			return compiledDomainMatcher{}, err
		}
		return compiledDomainMatcher{kind: domainMatchSuffix, value: dr.base}, nil
	case strings.HasPrefix(lower, "domain:"):
		rest := strings.TrimSpace(s[len("domain:"):])
		rest = strings.TrimPrefix(rest, "+.")
		dr, err := parseDomainRule("." + strings.TrimPrefix(rest, "."))
		if err != nil {
			return compiledDomainMatcher{}, err
		}
		return compiledDomainMatcher{kind: domainMatchSuffix, value: dr.base}, nil
	case strings.HasPrefix(lower, "full:"):
		rest := strings.TrimSpace(s[len("full:"):])
		dr, err := parseDomainRule(rest)
		if err != nil {
			return compiledDomainMatcher{}, err
		}
		return compiledDomainMatcher{kind: domainMatchExact, value: dr.base}, nil
	case strings.HasPrefix(s, "*."):
		dr, err := parseDomainRule(s)
		if err != nil {
			return compiledDomainMatcher{}, err
		}
		return compiledDomainMatcher{kind: domainMatchSubdomainOnly, value: dr.base}, nil
	case strings.HasPrefix(s, "+."):
		dr, err := parseDomainRule(s)
		if err != nil {
			return compiledDomainMatcher{}, err
		}
		return compiledDomainMatcher{kind: domainMatchSuffix, value: dr.base}, nil
	case strings.HasPrefix(s, "."):
		dr, err := parseDomainRule(s)
		if err != nil {
			return compiledDomainMatcher{}, err
		}
		return compiledDomainMatcher{kind: domainMatchSuffix, value: dr.base}, nil
	default:
		dr, err := parseDomainRule(s)
		if err != nil {
			return compiledDomainMatcher{}, err
		}
		return compiledDomainMatcher{kind: domainMatchExact, value: dr.base}, nil
	}
}

func normalizeAppID(raw string) string {
	return normalizeAppPath(raw)
}

// Active reports whether r has app selection, enabled rules, or a non-proxy default action.
func (r *Router) Active() bool {
	if r == nil {
		return false
	}
	return r.appInclude != nil || r.appExclude != nil || len(r.rules) > 0 || r.defaultAction != RouteActionProxy
}

// HasDomainRules reports whether r has at least one enabled rule with domain,
// suffix, or keyword matchers.
func (r *Router) HasDomainRules() bool {
	return r != nil && r.hasDomains
}

// HasAppRules reports whether r has at least one enabled rule with application
// or process matchers.
func (r *Router) HasAppRules() bool {
	return r != nil && r.hasApps
}

// HasStrictAppOnlyRules reports whether r has any enabled strict rule that
// matches solely by application identifier (without domain, CIDR, or rule-set matchers).
func (r *Router) HasStrictAppOnlyRules() bool {
	if r == nil {
		return false
	}
	for i := range r.rules {
		if r.rules[i].strict && r.rules[i].appOnly {
			return true
		}
	}
	return false
}

// Config returns a defensive copy of the Router's RoutingConfig.
func (r *Router) Config() RoutingConfig {
	if r == nil {
		return RoutingConfig{DefaultAction: RouteActionProxy}
	}
	return cloneRoutingConfig(r.cfg, r.defaultAction)
}

// EvaluateRoute evaluates target against r's ordered routing rules.
func (r *Router) EvaluateRoute(target RouteTarget) RouteDecision {
	return r.Evaluate(target)
}

// Evaluate evaluates target against r's ordered routing rules and returns an
// explainable RouteDecision.
func (r *Router) Evaluate(target RouteTarget) RouteDecision {
	if r == nil {
		return RouteDecision{
			Action:   RouteActionProxy,
			Outbound: string(RouteActionProxy),
			Reason:   "profile default",
		}
	}

	host := normalizeMatchHost(target.Host)
	ip := target.IP
	if ip.IsValid() {
		ip = ip.Unmap()
	}
	if host != "" {
		if parsedIP, err := netip.ParseAddr(host); err == nil {
			parsedIP = parsedIP.Unmap()
			if !ip.IsValid() {
				ip = parsedIP
			}
			host = "" // IP literal, not a domain name
		}
	}
	app := normalizeAppID(target.App)
	if (r.appInclude != nil || r.appExclude != nil) && target.AppUnknown {
		// Treat attributed and unattributed as distinct, even if a caller
		// accidentally supplied a name together with the unknown-owner flag.
		app = ""
	}
	if r.appExclude != nil && app != "" && r.appExclude.match(app) {
		// Match Android's native bypass: an attributed excluded process is
		// outside VPN scope, even when a destination would otherwise be pinned.
		return r.enrichDecision(RouteDecision{
			Action: RouteActionDirect, Outbound: "direct", RuleID: "app-split-exclude",
			Rule: "App Split Exclude", Reason: "rule:direct", Matched: true,
		}, false)
	}
	if r.appInclude != nil && (r.appInclude.empty() || (app != "" && !r.appInclude.match(app))) {
		// Destination rules only apply inside a selected application's
		// policy. Preserve an explicitly blocked catch-all for other apps.
		if r.defaultAction == RouteActionBlock {
			return r.enrichDecision(r.defaultDecision(), false)
		}
		return r.enrichDecision(RouteDecision{
			Action:   RouteActionDirect,
			Outbound: "direct",
			RuleID:   "app-split-outside",
			Rule:     "Outside App Split Include",
			Reason:   "rule:direct",
			Matched:  true,
		}, false)
	}
	netName := strings.ToLower(strings.TrimSpace(target.Network))

	// Fast/exact path when we have an explicit domain name (SOCKS5, HTTP, or TUN SNI/Host).
	if host != "" || !ip.IsValid() {
		dec, _, _ := r.evalConcrete(netName, host, ip, app)
		dec = r.applyUnknownAppSafety(dec, target.AppUnknown)
		return r.enrichDecision(dec, false)
	}

	// IP-only target (e.g. TUN connection without SNI/Host): consult DNS-learned domains.
	dnsDomains := r.lookupActiveDNSDomains(ip)
	if len(dnsDomains) == 0 {
		dec, _, _ := r.evalConcrete(netName, "", ip, app)
		dec = r.applyUnknownAppSafety(dec, target.AppUnknown)
		// R2: If domain rules exist and an IP-only query has no DNS/SNI context and no static IP rule matched,
		// honestly report insufficient data rather than pretending domain rules were evaluated.
		insuff := !dec.Matched && r.hasDomains
		return r.enrichDecision(dec, insuff)
	}
	if len(dnsDomains) == 1 {
		dec, _, _ := r.evalConcrete(netName, dnsDomains[0], ip, app)
		dec = r.applyUnknownAppSafety(dec, target.AppUnknown)
		return r.enrichDecision(dec, false)
	}

	// Shared IP across multiple active domains (unknown exact domain because no SNI/Host):
	// 1. Check whether a static rule (IP/CIDR, App, or network catch-all) wins BEFORE
	//    any domain-based rule across all active domains sharing this IP.
	staticDec, staticIdx, _ := r.evalConcrete(netName, "", ip, app)
	type domEval struct {
		dec    RouteDecision
		idx    int
		strict bool
	}
	evals := make([]domEval, len(dnsDomains))
	staticWinsAll := staticDec.Matched
	for i, dom := range dnsDomains {
		d, idx, strict := r.evalConcrete(netName, dom, ip, app)
		evals[i] = domEval{dec: d, idx: idx, strict: strict}
		if staticWinsAll && idx < staticIdx {
			staticWinsAll = false
		}
	}
	if staticWinsAll {
		return staticDec
	}

	// 2. Check whether all active domains on this shared IP agree on the exact same action.
	firstAct := evals[0].dec.Action.Normalized()
	allSame := true
	for i := 1; i < len(evals); i++ {
		if !routeActionsEqual(firstAct, evals[i].dec.Action.Normalized()) {
			allSame = false
			break
		}
	}
	if allSame {
		dec := evals[0].dec
		dec.Ambiguous = true
		if r.appInclude != nil && target.AppUnknown {
			// A matched direct domain must not hide an unmatched direct
			// fallback on the same IP when the owner could be selected.
			for _, ev := range evals {
				if !ev.dec.Matched {
					fallback := r.applyUnknownAppSafety(ev.dec, true)
					fallback.Ambiguous = true
					return fallback
				}
			}
		}
		return dec
	}

	// 3. Disagreement on a shared IP with unknown domain:
	//    - If ANY candidate domain matched a strict rule, a server:<name> pin, or block,
	//      fail closed (RouteActionBlock) with an explicit conflict reason so we NEVER
	//      pick a random exit, guess a random domain, or leak direct!
	//    - If only non-strict direct vs proxy disagree (e.g. split-tunnel bypass domain
	//      sharing an IP with a regular VPN domain), VPN/proxy takes precedence over direct.
	hasStrictOrBlock := false
	var conflictRules []string
	seenRule := make(map[string]struct{})
	var firstProxy *RouteDecision
	for i := range evals {
		ev := &evals[i]
		act := ev.dec.Action.Normalized()
		if ev.strict || act == RouteActionBlock {
			hasStrictOrBlock = true
		}
		if ev.dec.Rule != "" {
			if _, ok := seenRule[ev.dec.Rule]; !ok {
				seenRule[ev.dec.Rule] = struct{}{}
				conflictRules = append(conflictRules, ev.dec.Rule)
			}
		}
		if act == RouteActionProxy && firstProxy == nil {
			cp := ev.dec
			cp.Ambiguous = true
			firstProxy = &cp
		}
	}
	if hasStrictOrBlock {
		ruleLabel := strings.Join(conflictRules, " / ")
		return r.enrichDecision(RouteDecision{
			Action:           RouteActionBlock,
			Outbound:         "block",
			Rule:             ruleLabel,
			Reason:           "conflict:shared_ip_pin",
			Matched:          true,
			Ambiguous:        true,
			Conflict:         true,
			InsufficientData: true,
		}, true)
	}
	if firstProxy != nil {
		d := r.applyUnknownAppSafety(*firstProxy, target.AppUnknown)
		d.Ambiguous = true
		d.InsufficientData = true
		return r.enrichDecision(d, true)
	}
	dec := r.defaultDecision()
	dec.Ambiguous = true
	dec = r.applyUnknownAppSafety(dec, target.AppUnknown)
	return r.enrichDecision(dec, true)
}

// applyUnknownAppSafety enforces R4 fail-closed behavior when OS process attribution
// fails (AppUnknown == true) on a profile with strict app-only rules or AppSplitInclude:
// never silently leak direct traffic when a strict block/pin/include app policy could apply!
func (r *Router) applyUnknownAppSafety(dec RouteDecision, appUnknown bool) RouteDecision {
	if r == nil || !appUnknown || !r.hasApps {
		return dec
	}
	if dec.Matched && dec.Action != RouteActionDirect {
		return dec
	}
	needsFailClosed := r.appInclude != nil || r.HasStrictAppOnlyRules()
	if !needsFailClosed {
		for i := range r.rules {
			if r.rules[i].id == "app-split-include" || (r.rules[i].appOnly && r.rules[i].action == RouteActionBlock) {
				needsFailClosed = true
				break
			}
		}
	}
	if !needsFailClosed {
		return dec
	}
	// Explicit non-app direct rules (e.g. LAN bypass) may still pass; fail-closed triggers
	// when falling through to default direct or non-matched fallback!
	if dec.Matched {
		return dec
	}
	return RouteDecision{
		Action:           RouteActionBlock,
		Outbound:         "block",
		Rule:             "Unknown Process Owner",
		Reason:           "unknown_app_owner",
		Matched:          true,
		InsufficientData: true,
		ExplanationEN:    "Process owner could not be determined (Unknown); blocked fail-closed to protect active app routing rules.",
		ExplanationRU:    "Владелец процесса не определён («Не определено»); соединение заблокировано для защиты правил приложений от утечки.",
	}
}

func (r *Router) enrichDecision(dec RouteDecision, insufficient bool) RouteDecision {
	if insufficient {
		dec.InsufficientData = true
	}
	if dec.ExplanationEN != "" && dec.ExplanationRU != "" {
		return dec
	}
	balMode := r.cfg.Outbound.NormalizedMode()
	switch dec.Action.Normalized() {
	case RouteActionDirect:
		if dec.Matched {
			dec.ExplanationEN = fmt.Sprintf("Direct bypass matched rule %q", dec.Rule)
			dec.ExplanationRU = fmt.Sprintf("Напрямую по правилу «%s»", dec.Rule)
		} else {
			dec.ExplanationEN = "Direct via profile catch-all policy"
			dec.ExplanationRU = "Напрямую по политике профиля («Остальное»)"
		}
	case RouteActionBlock:
		if dec.Conflict {
			dec.ExplanationEN = fmt.Sprintf("Blocked fail-closed due to conflicting rules (%s) on a shared IP without SNI/Host", dec.Rule)
			dec.ExplanationRU = fmt.Sprintf("Заблокировано из-за конфликта строгих правил (%s) на общем IP без SNI/Host", dec.Rule)
		} else if dec.Matched {
			dec.ExplanationEN = fmt.Sprintf("Blocked by rule %q", dec.Rule)
			dec.ExplanationRU = fmt.Sprintf("Заблокировано правилом «%s»", dec.Rule)
		} else {
			dec.ExplanationEN = "Blocked by profile catch-all policy"
			dec.ExplanationRU = "Заблокировано политикой профиля («Остальное»)"
		}
	case RouteActionProxy:
		// R2: Never claim a balancer group name is an already-chosen server before flow creation!
		balNoteEN := "VPN (profile balancer: " + balMode + ", server selected when flow opens)"
		balNoteRU := "Через VPN (балансировка профиля: " + balMode + ", сервер выбирается при создании потока)"
		if balMode == "single" && dec.Outbound != "" && dec.Outbound != "proxy" {
			balNoteEN = fmt.Sprintf("VPN via single profile server %q", dec.Outbound)
			balNoteRU = fmt.Sprintf("Через единственный сервер профиля «%s»", dec.Outbound)
		}
		if dec.Matched {
			dec.ExplanationEN = fmt.Sprintf("%s (matched rule %q)", balNoteEN, dec.Rule)
			dec.ExplanationRU = fmt.Sprintf("%s (совпало правило «%s»)", balNoteRU, dec.Rule)
		} else {
			dec.ExplanationEN = fmt.Sprintf("%s (catch-all)", balNoteEN)
			dec.ExplanationRU = fmt.Sprintf("%s («Остальное»)", balNoteRU)
		}
	default:
		if srv, ok := dec.Action.TargetServer(); ok {
			if dec.Matched {
				dec.ExplanationEN = fmt.Sprintf("Pinned to server %q via rule %q", srv, dec.Rule)
				dec.ExplanationRU = fmt.Sprintf("Привязано к серверу «%s» по правилу «%s»", srv, dec.Rule)
			} else {
				dec.ExplanationEN = fmt.Sprintf("Routed to server %q via profile catch-all policy", srv)
				dec.ExplanationRU = fmt.Sprintf("Через сервер «%s» по политике профиля («Остальное»)", srv)
			}
		}
	}
	if dec.InsufficientData && !dec.Conflict {
		dec.ExplanationEN += " — insufficient data (IP-only target without SNI/DNS context)"
		dec.ExplanationRU += " — недостаточно данных (только IP без SNI/DNS)"
	}
	return dec
}

// CopyDNSCacheFrom copies active non-expired DNS IP -> domain mappings from src into r
// so an atomic live router reload preserves learned domain mappings for in-flight apps (R1).
func (r *Router) CopyDNSCacheFrom(src *Router) {
	if r == nil || src == nil || r == src {
		return
	}
	now := src.nowFn()()
	src.cacheMu.RLock()
	snapshot := make(map[netip.Addr][]routerDNSEntry, len(src.ipCache))
	for ip, entries := range src.ipCache {
		var live []routerDNSEntry
		for _, e := range entries {
			if e.expiry.After(now) {
				live = append(live, e)
			}
		}
		if len(live) > 0 {
			snapshot[ip] = live
		}
	}
	src.cacheMu.RUnlock()

	if len(snapshot) == 0 {
		return
	}
	r.cacheMu.Lock()
	if r.ipCache == nil {
		r.ipCache = make(map[netip.Addr][]routerDNSEntry, len(snapshot))
	}
	for ip, entries := range snapshot {
		r.ipCache[ip] = entries
	}
	r.cacheMu.Unlock()
}

func routeActionsEqual(a, b RouteAction) bool {
	// NewRouter canonicalizes server references before comparing actions.
	return a.Normalized() == b.Normalized()
}

func (r *Router) evalConcrete(netName, host string, ip netip.Addr, app string) (RouteDecision, int, bool) {
	for i := range r.rules {
		rule := &r.rules[i]
		if !rule.matchNetwork(netName) {
			continue
		}
		if rule.matchAll {
			return r.decisionForRule(rule, ""), i, rule.strict
		}
		if ok, setName := rule.matchApp(app); ok {
			return r.decisionForRule(rule, setName), i, rule.strict
		}
		if ok, setName := rule.matchHost(host); ok {
			return r.decisionForRule(rule, setName), i, rule.strict
		}
		if ok, setName := rule.matchIP(ip); ok {
			return r.decisionForRule(rule, setName), i, rule.strict
		}
	}
	if r.appInclude != nil && r.appInclude.match(app) {
		if r.cfg.AppInclude.UseDestinationFallback {
			return r.defaultDecision(), len(r.rules), false
		}
		// For a selected app, VPN is only the fallback: explicit profile,
		// layer, destination split and server rules have already been checked.
		// Honor the profile's pinned VPN exit, not just its balancing policy.
		if _, pinned := r.defaultAction.TargetServer(); pinned {
			return r.decisionForRule(&compiledRule{id: "app-split-include", label: "App Split Include", action: r.defaultAction}, ""), len(r.rules), true
		}
		return RouteDecision{
			Action:   RouteActionProxy,
			Outbound: "proxy",
			RuleID:   "app-split-include",
			Rule:     "App Split Include",
			Reason:   "rule:proxy",
			Matched:  true,
		}, len(r.rules), false
	}
	return r.defaultDecision(), len(r.rules), false
}

func (r *Router) decisionForRule(rule *compiledRule, matchedSet string) RouteDecision {
	action := rule.action
	outbound := string(action)
	reason := "rule:proxy"
	switch action {
	case RouteActionDirect:
		outbound = "direct"
		reason = "rule:direct"
	case RouteActionBlock:
		outbound = "block"
		reason = "rule:block"
	case RouteActionProxy:
		outbound = "proxy"
		reason = "rule:proxy"
	default:
		if srv, ok := action.TargetServer(); ok {
			outbound = srv
			if rule.isPin {
				reason = "pin"
			} else {
				reason = "rule:server"
			}
		}
	}
	ruleLabel := rule.label
	if matchedSet != "" && (ruleLabel == "" || strings.HasPrefix(ruleLabel, "rule-")) {
		ruleLabel = matchedSet
	}
	return RouteDecision{
		Action:   action,
		Outbound: outbound,
		RuleID:   rule.id,
		Rule:     ruleLabel,
		RuleSet:  matchedSet,
		Reason:   reason,
		Matched:  true,
	}
}

func (r *Router) defaultDecision() RouteDecision {
	action := r.defaultAction
	outbound := string(action)
	if action == RouteActionProxy {
		if r.cfg.Outbound.NormalizedMode() == "single" && len(r.cfg.Outbound.ServerOrder) > 0 {
			outbound = strings.TrimSpace(r.cfg.Outbound.ServerOrder[0])
			if outbound == "" {
				outbound = "proxy"
			}
		} else {
			outbound = "proxy"
		}
	} else if srv, ok := action.TargetServer(); ok {
		outbound = srv
	}
	return RouteDecision{
		Action:   action,
		Outbound: outbound,
		Reason:   "profile default",
		Matched:  false,
	}
}

// RecordDNS stores a bounded TTL-scoped IP -> domain mapping learned from DNS
// answers so IP-only TUN traffic can match domain/suffix/keyword rules.
func (r *Router) RecordDNS(domain string, ips []netip.Addr, ttl time.Duration) {
	if r == nil || len(ips) == 0 || ttl <= 0 {
		return
	}
	norm := normalizeMatchHost(domain)
	if norm == "" {
		return
	}
	if _, err := netip.ParseAddr(norm); err == nil {
		return // ignore IP literals as domain names
	}
	if ttl > maxRouterDNSTTL {
		ttl = maxRouterDNSTTL
	}
	now := r.nowFn()()
	exp := now.Add(ttl)

	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	if r.ipCache == nil {
		r.ipCache = make(map[netip.Addr][]routerDNSEntry)
	}
	capLimit := r.maxCache
	if capLimit <= 0 {
		capLimit = defaultRouterDNSCap
	}

	for _, rawIP := range ips {
		if !rawIP.IsValid() {
			continue
		}
		ip := rawIP.Unmap()
		if _, exists := r.ipCache[ip]; !exists && len(r.ipCache) >= capLimit {
			r.evictCacheLocked(now, capLimit)
		}
		entries := r.ipCache[ip]
		// Prune expired entries and update existing domain if present.
		kept := entries[:0]
		updated := false
		for _, e := range entries {
			if !e.expiry.After(now) {
				continue
			}
			if e.domain == norm {
				if exp.After(e.expiry) {
					e.expiry = exp
				}
				updated = true
			}
			kept = append(kept, e)
		}
		if !updated {
			if len(kept) >= maxRouterDomainsPerIP {
				// Replace oldest entry for this IP.
				copy(kept, kept[1:])
				kept[len(kept)-1] = routerDNSEntry{domain: norm, expiry: exp}
			} else {
				kept = append(kept, routerDNSEntry{domain: norm, expiry: exp})
			}
		}
		r.ipCache[ip] = kept
	}
}

func (r *Router) evictCacheLocked(now time.Time, capLimit int) {
	for ip, list := range r.ipCache {
		live := list[:0]
		for _, e := range list {
			if e.expiry.After(now) {
				live = append(live, e)
			}
		}
		if len(live) == 0 {
			delete(r.ipCache, ip)
		} else {
			r.ipCache[ip] = live
		}
	}
	if len(r.ipCache) < capLimit {
		return
	}
	var oldestIP netip.Addr
	var oldestExp time.Time
	first := true
	for ip, list := range r.ipCache {
		var maxExp time.Time
		for _, e := range list {
			if e.expiry.After(maxExp) {
				maxExp = e.expiry
			}
		}
		if first || maxExp.Before(oldestExp) {
			oldestIP = ip
			oldestExp = maxExp
			first = false
		}
	}
	if !first {
		delete(r.ipCache, oldestIP)
	}
}

// LookupDNSDomain returns the most recently recorded non-expired domain for ip.
func (r *Router) LookupDNSDomain(ip netip.Addr) (string, bool) {
	if r == nil || !ip.IsValid() {
		return "", false
	}
	domains := r.lookupActiveDNSDomains(ip.Unmap())
	if len(domains) == 0 {
		return "", false
	}
	return domains[len(domains)-1], true
}

// LookupDNSDomains returns all active non-expired DNS domains recorded for ip.
func (r *Router) LookupDNSDomains(ip netip.Addr) []string {
	if r == nil || !ip.IsValid() {
		return nil
	}
	return r.lookupActiveDNSDomains(ip.Unmap())
}

// LookupUnambiguousDNSDomain returns the active DNS domain for ip ONLY when
// exactly one non-expired domain maps to ip. If zero or multiple domains share
// ip, it returns ("", false) so callers never guess a random domain.
func (r *Router) LookupUnambiguousDNSDomain(ip netip.Addr) (string, bool) {
	if r == nil || !ip.IsValid() {
		return "", false
	}
	domains := r.lookupActiveDNSDomains(ip.Unmap())
	if len(domains) != 1 {
		return "", false
	}
	return domains[0], true
}

// ClearDNSCache removes all learned DNS IP -> domain mappings (for example on
// a network change or session reset).
func (r *Router) ClearDNSCache() {
	if r == nil {
		return
	}
	r.cacheMu.Lock()
	clear(r.ipCache)
	r.cacheMu.Unlock()
}

func (r *Router) lookupActiveDNSDomains(ip netip.Addr) []string {
	now := r.nowFn()()
	r.cacheMu.RLock()
	entries := r.ipCache[ip]
	if len(entries) == 0 {
		r.cacheMu.RUnlock()
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.expiry.After(now) {
			out = append(out, e.domain)
		}
	}
	r.cacheMu.RUnlock()
	return out
}

// IsDNSBypassed reports whether a port-53 destination IP matches an explicit
// static CIDR/IP direct rule before any non-direct IP rule.
func (r *Router) IsDNSBypassed(ip netip.Addr) bool {
	if r == nil || !ip.IsValid() || !r.Active() {
		return false
	}
	uip := ip.Unmap()
	for i := range r.rules {
		rule := &r.rules[i]
		if ok, _ := rule.matchIP(uip); ok {
			return rule.action == RouteActionDirect
		}
	}
	return false
}

// DirectPrefixes returns deduplicated static CIDR prefixes from enabled direct
// rules that are not preceded by non-direct rules.
func (r *Router) DirectPrefixes() []netip.Prefix {
	if r == nil || len(r.rules) == 0 {
		return nil
	}
	seen := make(map[netip.Prefix]struct{})
	var out []netip.Prefix
	for i := range r.rules {
		rule := &r.rules[i]
		if rule.action != RouteActionDirect || rule.network != "" {
			continue
		}
		for _, pfx := range rule.direct.cidrs {
			m := pfx.Masked()
			if _, ok := seen[m]; !ok {
				seen[m] = struct{}{}
				out = append(out, m)
			}
		}
		for _, rs := range rule.ruleSets {
			for _, pfx := range rs.cidrs {
				m := pfx.Masked()
				if _, ok := seen[m]; !ok {
					seen[m] = struct{}{}
					out = append(out, m)
				}
			}
		}
	}
	return out
}

func (r *Router) nowFn() func() time.Time {
	if r != nil && r.now != nil {
		return r.now
	}
	return time.Now
}

func cloneRoutingConfig(cfg RoutingConfig, defaultAction RouteAction) RoutingConfig {
	out := RoutingConfig{
		DefaultAction: defaultAction,
		Outbound: OutboundPolicy{
			Mode:        cfg.Outbound.NormalizedMode(),
			ServerOrder: append([]string(nil), cfg.Outbound.ServerOrder...),
			ActiveCount: cfg.Outbound.ActiveCount,
		},
	}
	if cfg.AppInclude != nil {
		out.AppInclude = &AppIncludePolicy{
			Apps:                   append([]string(nil), cfg.AppInclude.Apps...),
			UseDestinationFallback: cfg.AppInclude.UseDestinationFallback,
		}
	}
	out.AppExclude = append([]string(nil), cfg.AppExclude...)
	if cfg.Outbound.Failover != nil {
		v := *cfg.Outbound.Failover
		out.Outbound.Failover = &v
	}
	if len(cfg.RuleSets) > 0 {
		out.RuleSets = make([]RuleSet, len(cfg.RuleSets))
		for i, rs := range cfg.RuleSets {
			out.RuleSets[i] = RuleSet{
				ID:             rs.ID,
				Name:           rs.Name,
				Description:    rs.Description,
				BuiltIn:        rs.BuiltIn,
				Domains:        append([]string(nil), rs.Domains...),
				DomainSuffixes: append([]string(nil), rs.DomainSuffixes...),
				DomainKeywords: append([]string(nil), rs.DomainKeywords...),
				CIDRs:          append([]string(nil), rs.CIDRs...),
				Apps:           append([]string(nil), rs.Apps...),
			}
		}
	}
	if len(cfg.Rules) > 0 {
		out.Rules = make([]RouteRule, len(cfg.Rules))
		for i, rr := range cfg.Rules {
			cp := RouteRule{
				ID:             rr.ID,
				Name:           rr.Name,
				Network:        rr.Network,
				Domains:        append([]string(nil), rr.Domains...),
				DomainSuffixes: append([]string(nil), rr.DomainSuffixes...),
				DomainKeywords: append([]string(nil), rr.DomainKeywords...),
				CIDRs:          append([]string(nil), rr.CIDRs...),
				RuleSets:       append([]string(nil), rr.RuleSets...),
				Apps:           append([]string(nil), rr.Apps...),
				Strict:         rr.Strict,
				Action:         rr.Action.Normalized(),
			}
			if rr.Enabled != nil {
				v := *rr.Enabled
				cp.Enabled = &v
			}
			out.Rules[i] = cp
		}
	}
	return out
}

// singleMatcherKey returns a canonical key when r has exactly one matcher
// criterion (one domain/suffix/keyword/CIDR/app or one rule set), so identical
// contradictory rules can be rejected during pre-flight validation while still
// permitting ordered specificity (e.g. exact api.example.com before suffix example.com).
func singleMatcherKey(r *compiledRule) (string, bool) {
	if r == nil || r.matchAll {
		return "", false
	}
	domCount := r.direct.domains.count()
	appCount := r.direct.apps.count()
	count := domCount + len(r.direct.cidrs) + appCount + len(r.ruleSets)
	if count != 1 {
		return "", false
	}
	prefix := r.network + "|"
	switch {
	case domCount == 1:
		d, ok := r.direct.domains.single()
		if !ok {
			return "", false
		}
		switch d.kind {
		case domainMatchExact:
			return prefix + "exact:" + d.value, true
		case domainMatchSuffix:
			return prefix + "suffix:" + d.value, true
		case domainMatchSubdomainOnly:
			return prefix + "sub:" + d.value, true
		case domainMatchKeyword:
			return prefix + "keyword:" + d.value, true
		}
	case len(r.direct.cidrs) == 1:
		return prefix + "cidr:" + r.direct.cidrs[0].Masked().String(), true
	case appCount == 1:
		return prefix + "app:" + r.direct.apps.firstRaw, true
	case len(r.ruleSets) == 1:
		return prefix + "ruleset:" + strings.ToLower(strings.TrimSpace(r.ruleSets[0].label)), true
	}
	return "", false
}

func detectRuleConflicts(rules []compiledRule) error {
	seen := make(map[string]*compiledRule, len(rules))
	for i := range rules {
		cur := &rules[i]
		key, ok := singleMatcherKey(cur)
		if !ok {
			continue
		}
		if prev, dup := seen[key]; dup {
			if !routeActionsEqual(prev.action, cur.action) {
				return fmt.Errorf(
					"%w: %q (%s) conflicts with %q (%s) on %s",
					ErrConflictingRules, prev.label, prev.action, cur.label, cur.action, key,
				)
			}
		} else {
			seen[key] = cur
		}
	}
	return nil
}

func validatePinHost(raw string) (norm string, isIP bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false, errors.New("routing: balance.pin has an empty site")
	}
	unbracketed := strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
	if ip, perr := netip.ParseAddr(unbracketed); perr == nil {
		return ip.Unmap().WithZone("").String(), true, nil
	}
	if strings.HasPrefix(trimmed, "*.") || strings.Contains(trimmed, "*") {
		return "", false, fmt.Errorf("routing: balance.pin entry %q uses unsupported wildcard syntax (use bare domain for suffix pin)", raw)
	}
	dom := strings.TrimSuffix(trimmed, ".")
	dr, perr := parseDomainRule(dom)
	if perr != nil {
		return "", false, fmt.Errorf("routing: invalid balance.pin host %q: %w", raw, perr)
	}
	return dr.base, false, nil
}

// NormalizeRoutingConfig merges legacy config.Client balance.pin entries,
// optional profile RoutingConfig rules, legacy SplitTunnelConfig, and balancer
// outbound settings into a single validated RoutingConfig with consistent
// precedence for both pre-flight validation (including TUN mode) and live sessions.
//
// Precedence:
//  1. Explicit ordered RoutingConfig.Rules (top-to-bottom; exact vs suffix preserved).
//  2. Legacy cfg.Balance.Pin rules (IP literals as /32 or /128 strict server rules;
//     domains as suffix strict server rules, longest domain first to match
//     balance.Balancer semantics). Duplicate identical rules are deduplicated;
//     contradictory rules are rejected with ErrConflictingRules.
//  3. Legacy SplitTunnelConfig when routing is nil.
//  4. DefaultAction (default "proxy") with merged OutboundPolicy.
func NormalizeRoutingConfig(cfg *config.Client, servers []config.Link, routing *RoutingConfig, split SplitTunnelConfig) (RoutingConfig, []string, error) {
	if cfg == nil && routing == nil {
		return RoutingConfig{DefaultAction: RouteActionProxy}, nil, nil
	}

	resolvedServers := servers
	if len(resolvedServers) == 0 && cfg != nil && len(cfg.Links) > 0 {
		var err error
		resolvedServers, err = cfg.Servers()
		if err != nil {
			return RoutingConfig{}, nil, err
		}
	}
	serverNames := make([]string, len(resolvedServers))
	for i, s := range resolvedServers {
		serverNames[i] = serverDisplayName(s, i)
	}

	var pinIndexes map[string]int
	if cfg != nil && len(cfg.Balance.Pin) > 0 {
		if len(resolvedServers) == 0 {
			return RoutingConfig{}, nil, errors.New("routing: balance.pin requires configured servers")
		}
		var err error
		pinIndexes, err = cfg.PinIndexes(resolvedServers)
		if err != nil {
			return RoutingConfig{}, nil, err
		}
	}

	var base RoutingConfig
	if routing != nil {
		base = cloneRoutingConfig(*routing, routing.DefaultAction.Normalized())
	} else if err := ValidateSplitTunnel(split); err != nil {
		return RoutingConfig{}, nil, err
	} else {
		base = RoutingConfigFromSplit(split)
	}

	// Merge OutboundPolicy from cfg.Balance and routing.Outbound without clobbering
	// explicit values (preserving ActiveCount == 0 as "all servers").
	if cfg != nil {
		if routing == nil || strings.TrimSpace(routing.Outbound.Mode) == "" {
			if strings.TrimSpace(cfg.Balance.Mode) != "" {
				base.Outbound.Mode = cfg.Balance.Mode
			}
		}
		if routing == nil || routing.Outbound.ActiveCount == 0 {
			if cfg.Balance.Active > 0 {
				base.Outbound.ActiveCount = cfg.Balance.Active
			}
		}
		if routing == nil || routing.Outbound.Failover == nil {
			if cfg.Balance.Failover != nil {
				v := *cfg.Balance.Failover
				base.Outbound.Failover = &v
			}
		}
	}
	if len(base.Outbound.ServerOrder) == 0 && len(serverNames) > 0 {
		base.Outbound.ServerOrder = append([]string(nil), serverNames...)
	}

	// Validate base routing first (catches invalid matchers, unknown servers,
	// unknown rule sets, and internal contradictions among RoutingConfig.Rules).
	baseRouter, err := NewRouter(base, serverNames...)
	if err != nil {
		return RoutingConfig{}, nil, err
	}

	// Fold legacy balance.pin entries into strict normalized rules without
	// duplicating identical rules or allowing contradictory actions.
	if len(pinIndexes) > 0 {
		type pinEntry struct {
			norm       string
			isIP       bool
			serverName string
			cidr       netip.Prefix
		}
		entries := make([]pinEntry, 0, len(cfg.Balance.Pin))
		for rawSite := range cfg.Balance.Pin {
			norm, isIP, perr := validatePinHost(rawSite)
			if perr != nil {
				return RoutingConfig{}, nil, perr
			}
			idx, ok := pinIndexes[config.NormalizePinHost(rawSite)]
			if !ok || idx < 0 || idx >= len(serverNames) {
				return RoutingConfig{}, nil, fmt.Errorf("routing: balance.pin %q references unknown server", rawSite)
			}
			pe := pinEntry{
				norm:       norm,
				isIP:       isIP,
				serverName: serverNames[idx],
			}
			if isIP {
				ip := netip.MustParseAddr(norm)
				bits := 32
				if ip.Is6() {
					bits = 128
				}
				pe.cidr = netip.PrefixFrom(ip, bits)
			}
			entries = append(entries, pe)
		}

		// Deterministic ordering: IP pins first, then longest domain suffix first
		// (matches balance.Balancer.pinned closest-parent precedence).
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].isIP != entries[j].isIP {
				return entries[i].isIP
			}
			if !entries[i].isIP && len(entries[i].norm) != len(entries[j].norm) {
				return len(entries[i].norm) > len(entries[j].norm)
			}
			return entries[i].norm < entries[j].norm
		})

		for _, pe := range entries {
			pinAction := ServerAction(pe.serverName)
			duplicate := false
			for i := range baseRouter.rules {
				cr := &baseRouter.rules[i]
				if cr.network != "" {
					continue
				}
				if pe.isIP {
					if len(cr.direct.cidrs) == 1 && cr.direct.domains.empty() && cr.direct.apps.empty() && len(cr.ruleSets) == 0 && cr.direct.cidrs[0].Masked() == pe.cidr {
						if !routeActionsEqual(cr.action, pinAction) {
							return RoutingConfig{}, nil, fmt.Errorf(
								"%w: balance.pin %q -> %s conflicts with routing rule %q (%s)",
								ErrConflictingRules, pe.norm, pe.serverName, cr.label, cr.action,
							)
						}
						duplicate = true
						break
					}
				} else {
					if cr.direct.domains.count() == 1 && len(cr.direct.cidrs) == 0 && cr.direct.apps.empty() && len(cr.ruleSets) == 0 {
						dm, ok := cr.direct.domains.single()
						if ok && dm.value == pe.norm && (dm.kind == domainMatchSuffix || dm.kind == domainMatchExact) {
							if !routeActionsEqual(cr.action, pinAction) {
								return RoutingConfig{}, nil, fmt.Errorf(
									"%w: balance.pin %q -> %s conflicts with routing rule %q (%s)",
									ErrConflictingRules, pe.norm, pe.serverName, cr.label, cr.action,
								)
							}
							if dm.kind == domainMatchSuffix {
								duplicate = true
								break
							}
						}
					}
				}
			}
			if duplicate {
				continue
			}

			en := true
			rr := RouteRule{
				ID:      "pin:" + pe.norm,
				Name:    "pin:" + pe.norm,
				Enabled: &en,
				Strict:  true,
				Action:  pinAction,
			}
			if pe.isIP {
				rr.CIDRs = []string{pe.cidr.String()}
			} else {
				rr.DomainSuffixes = []string{pe.norm}
			}
			base.Rules = append(base.Rules, rr)
		}
	}

	// Final validation pass on the unified RoutingConfig.
	if _, err := NewRouter(base, serverNames...); err != nil {
		return RoutingConfig{}, nil, err
	}
	return base, serverNames, nil
}
