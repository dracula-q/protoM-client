package core

import (
	"encoding/binary"
	"fmt"
	"math"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"
)

// SplitTunnelMode selects how split tunneling routes destinations.
type SplitTunnelMode string

const (
	// SplitTunnelDisabled sends all traffic through the VPN (default; "" is equivalent).
	SplitTunnelDisabled SplitTunnelMode = "disabled"
	// SplitTunnelExclude sends matching domains/CIDRs directly and everything else via VPN.
	SplitTunnelExclude SplitTunnelMode = "exclude"
	// SplitTunnelInclude sends ONLY matching domains/CIDRs via VPN and everything else directly.
	SplitTunnelInclude SplitTunnelMode = "include"
)

// SplitTunnelConfig configures domain, CIDR, and per-app split tunneling.
type SplitTunnelConfig struct {
	Mode    SplitTunnelMode `json:"mode,omitempty"`
	Domains []string        `json:"domains,omitempty"`
	CIDRs   []string        `json:"cidrs,omitempty"`
	Apps    []string        `json:"apps,omitempty"`
}

const (
	defaultSplitIPCacheCap = 4096
	maxSplitDNSTTL         = 1 * time.Hour
)

// NormalizedMode returns the canonical lowercase SplitTunnelMode.
// Empty mode is treated as SplitTunnelDisabled.
func (c SplitTunnelConfig) NormalizedMode() SplitTunnelMode {
	m := SplitTunnelMode(strings.ToLower(strings.TrimSpace(string(c.Mode))))
	if m == "" {
		return SplitTunnelDisabled
	}
	return m
}

// Validate checks that Mode, Domains, and CIDRs are syntactically valid.
func (c SplitTunnelConfig) Validate() error {
	_, err := parseSplitRules(c)
	return err
}

// ValidateSplitTunnel validates a SplitTunnelConfig without creating a runtime session.
func ValidateSplitTunnel(cfg SplitTunnelConfig) error {
	return cfg.Validate()
}

// ExcludePrefixes returns deduplicated IP prefixes that should be installed as
// OS-level TUN bypass routes when split tunneling is in exclude mode.
// Single IP entries are normalized to /32 (IPv4) or /128 (IPv6).
// Returns nil when Mode is not SplitTunnelExclude.
func (c SplitTunnelConfig) ExcludePrefixes() ([]netip.Prefix, error) {
	if c.NormalizedMode() != SplitTunnelExclude {
		return nil, nil
	}
	rules, err := parseSplitRules(c)
	if err != nil {
		return nil, err
	}
	if len(rules.cidrs) == 0 {
		return nil, nil
	}
	seen := make(map[netip.Prefix]struct{}, len(rules.cidrs))
	out := make([]netip.Prefix, 0, len(rules.cidrs))
	for _, pfx := range rules.cidrs {
		pfx = pfx.Masked()
		if _, ok := seen[pfx]; ok {
			continue
		}
		seen[pfx] = struct{}{}
		out = append(out, pfx)
	}
	return out, nil
}

type domainRule struct {
	base        string
	includeApex bool
}

type parsedSplitRules struct {
	mode    SplitTunnelMode
	domains []domainRule
	cidrs   []netip.Prefix
}

func parseSplitRules(cfg SplitTunnelConfig) (parsedSplitRules, error) {
	mode := cfg.NormalizedMode()
	switch mode {
	case SplitTunnelDisabled, SplitTunnelExclude, SplitTunnelInclude:
	default:
		return parsedSplitRules{}, fmt.Errorf("split tunnel: invalid mode %q (must be disabled, exclude, or include)", cfg.Mode)
	}

	var domains []domainRule
	for _, raw := range cfg.Domains {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		rule, err := parseDomainRule(trimmed)
		if err != nil {
			return parsedSplitRules{}, fmt.Errorf("split tunnel: invalid domain %q: %w", raw, err)
		}
		domains = append(domains, rule)
	}

	var cidrs []netip.Prefix
	for _, raw := range cfg.CIDRs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		pfx, err := parseCIDROrIP(trimmed)
		if err != nil {
			return parsedSplitRules{}, fmt.Errorf("split tunnel: invalid CIDR/IP %q: %w", raw, err)
		}
		cidrs = append(cidrs, pfx)
	}

	return parsedSplitRules{
		mode:    mode,
		domains: domains,
		cidrs:   cidrs,
	}, nil
}

func parseDomainRule(raw string) (domainRule, error) {
	s := strings.TrimSpace(raw)
	includeApex := true
	switch {
	case strings.HasPrefix(s, "*."):
		includeApex = false
		s = strings.TrimPrefix(s, "*.")
	case strings.HasPrefix(s, "+."):
		includeApex = true
		s = strings.TrimPrefix(s, "+.")
	case strings.HasPrefix(s, "."):
		includeApex = true
		s = strings.TrimPrefix(s, ".")
	}
	s = strings.TrimSuffix(s, ".")
	if s == "" {
		return domainRule{}, fmt.Errorf("empty or oversized domain")
	}
	if strings.ContainsAny(s, "*:/\\@ \t\r\n") {
		return domainRule{}, fmt.Errorf("contains invalid domain characters")
	}
	if !isASCII(s) {
		ascii, err := idna.Lookup.ToASCII(s)
		if err != nil {
			return domainRule{}, fmt.Errorf("invalid IDN domain: %w", err)
		}
		s = strings.TrimSuffix(ascii, ".")
	}
	s = strings.ToLower(s)
	if s == "" || len(s) > 253 {
		return domainRule{}, fmt.Errorf("empty or oversized domain")
	}
	labels := strings.Split(s, ".")
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 {
			return domainRule{}, fmt.Errorf("invalid label %q", lbl)
		}
		if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return domainRule{}, fmt.Errorf("label %q cannot start or end with '-'", lbl)
		}
		for i := 0; i < len(lbl); i++ {
			ch := lbl[i]
			ok := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_'
			if !ok {
				return domainRule{}, fmt.Errorf("invalid character %q in label %q", ch, lbl)
			}
		}
	}
	return domainRule{base: s, includeApex: includeApex}, nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// domainSet stores exact, suffix (apex+subdomains), subdomain-only, and keyword
// domain matchers for O(1) exact and O(labels) suffix lookup at 50,000+ scale.
type domainSet struct {
	exact         map[string]struct{}
	suffix        map[string]struct{}
	subdomainOnly map[string]struct{}
	keywords      []string
	keywordSet    map[string]struct{}
}

func (d *domainSet) addExact(v string) {
	if v == "" {
		return
	}
	if d.exact == nil {
		d.exact = make(map[string]struct{})
	}
	d.exact[v] = struct{}{}
}

func (d *domainSet) addSuffix(v string) {
	if v == "" {
		return
	}
	if d.suffix == nil {
		d.suffix = make(map[string]struct{})
	}
	d.suffix[v] = struct{}{}
}

func (d *domainSet) addSubdomainOnly(v string) {
	if v == "" {
		return
	}
	if d.subdomainOnly == nil {
		d.subdomainOnly = make(map[string]struct{})
	}
	d.subdomainOnly[v] = struct{}{}
}

func (d *domainSet) addKeyword(v string) {
	if v == "" {
		return
	}
	if d.keywordSet == nil {
		d.keywordSet = make(map[string]struct{})
	}
	if _, exists := d.keywordSet[v]; exists {
		return
	}
	d.keywordSet[v] = struct{}{}
	d.keywords = append(d.keywords, v)
}

func (d *domainSet) count() int {
	return len(d.exact) + len(d.suffix) + len(d.subdomainOnly) + len(d.keywords)
}

func (d *domainSet) empty() bool {
	return d.count() == 0
}

// match reports whether normalized lowercase ASCII/Punycode host matches d.
func (d *domainSet) match(host string) bool {
	if host == "" {
		return false
	}
	if len(d.exact) > 0 {
		if _, ok := d.exact[host]; ok {
			return true
		}
	}
	if len(d.suffix) > 0 {
		if _, ok := d.suffix[host]; ok {
			return true
		}
		for i := 0; i < len(host); i++ {
			if host[i] == '.' {
				if _, ok := d.suffix[host[i+1:]]; ok {
					return true
				}
			}
		}
	}
	if len(d.subdomainOnly) > 0 {
		for i := 0; i < len(host); i++ {
			if host[i] == '.' {
				if _, ok := d.subdomainOnly[host[i+1:]]; ok {
					return true
				}
			}
		}
	}
	for _, kw := range d.keywords {
		if strings.Contains(host, kw) {
			return true
		}
	}
	return false
}

type ipv4Range struct {
	start uint32
	end   uint32
}

type uint128 struct {
	hi uint64
	lo uint64
}

func cmp128(a, b uint128) int {
	if a.hi < b.hi {
		return -1
	}
	if a.hi > b.hi {
		return 1
	}
	if a.lo < b.lo {
		return -1
	}
	if a.lo > b.lo {
		return 1
	}
	return 0
}

func addOne128(a uint128) (uint128, bool) {
	if a.lo < math.MaxUint64 {
		return uint128{hi: a.hi, lo: a.lo + 1}, true
	}
	if a.hi < math.MaxUint64 {
		return uint128{hi: a.hi + 1, lo: 0}, true
	}
	return uint128{}, false
}

type ipv6Range struct {
	start uint128
	end   uint128
}

// cidrSet stores IPv4 and IPv6 prefixes as sorted, merged non-overlapping
// intervals for O(log N) binary-search lookup at 10,000+ CIDR scale.
type cidrSet struct {
	v4 []ipv4Range
	v6 []ipv6Range
}

func buildCIDRSet(prefixes []netip.Prefix) cidrSet {
	if len(prefixes) == 0 {
		return cidrSet{}
	}
	var raw4 []ipv4Range
	var raw6 []ipv6Range
	for _, pfx := range prefixes {
		if !pfx.IsValid() {
			continue
		}
		addr := pfx.Addr()
		bits := pfx.Bits()
		if addr.Is4In6() {
			if bits < 96 {
				continue
			}
			addr = addr.Unmap()
			bits -= 96
		}
		if addr.Is4() {
			a4 := addr.As4()
			ip := binary.BigEndian.Uint32(a4[:])
			var start, end uint32
			if bits <= 0 {
				start, end = 0, math.MaxUint32
			} else if bits >= 32 {
				start, end = ip, ip
			} else {
				mask := ^uint32(0) << uint(32-bits)
				start = ip & mask
				end = start | ^mask
			}
			raw4 = append(raw4, ipv4Range{start: start, end: end})
		} else if addr.Is6() {
			a16 := addr.As16()
			hi := binary.BigEndian.Uint64(a16[:8])
			lo := binary.BigEndian.Uint64(a16[8:])
			var start, end uint128
			switch {
			case bits <= 0:
				start = uint128{0, 0}
				end = uint128{math.MaxUint64, math.MaxUint64}
			case bits < 64:
				mask := ^uint64(0) << uint(64-bits)
				start = uint128{hi: hi & mask, lo: 0}
				end = uint128{hi: (hi & mask) | ^mask, lo: math.MaxUint64}
			case bits == 64:
				start = uint128{hi: hi, lo: 0}
				end = uint128{hi: hi, lo: math.MaxUint64}
			case bits < 128:
				mask := ^uint64(0) << uint(128-bits)
				start = uint128{hi: hi, lo: lo & mask}
				end = uint128{hi: hi, lo: (lo & mask) | ^mask}
			default:
				start = uint128{hi: hi, lo: lo}
				end = uint128{hi: hi, lo: lo}
			}
			raw6 = append(raw6, ipv6Range{start: start, end: end})
		}
	}

	var out cidrSet
	if len(raw4) > 0 {
		sort.Slice(raw4, func(i, j int) bool {
			if raw4[i].start != raw4[j].start {
				return raw4[i].start < raw4[j].start
			}
			return raw4[i].end > raw4[j].end
		})
		merged := raw4[:1]
		for _, r := range raw4[1:] {
			cur := &merged[len(merged)-1]
			if cur.end == math.MaxUint32 || r.start <= cur.end || r.start == cur.end+1 {
				if r.end > cur.end {
					cur.end = r.end
				}
			} else {
				merged = append(merged, r)
			}
		}
		out.v4 = merged
	}
	if len(raw6) > 0 {
		sort.Slice(raw6, func(i, j int) bool {
			if c := cmp128(raw6[i].start, raw6[j].start); c != 0 {
				return c < 0
			}
			return cmp128(raw6[i].end, raw6[j].end) > 0
		})
		merged := raw6[:1]
		for _, r := range raw6[1:] {
			cur := &merged[len(merged)-1]
			nextEnd, canInc := addOne128(cur.end)
			if !canInc || cmp128(r.start, cur.end) <= 0 || cmp128(r.start, nextEnd) == 0 {
				if cmp128(r.end, cur.end) > 0 {
					cur.end = r.end
				}
			} else {
				merged = append(merged, r)
			}
		}
		out.v6 = merged
	}
	return out
}

func (s *cidrSet) empty() bool {
	return len(s.v4) == 0 && len(s.v6) == 0
}

func (s *cidrSet) contains(ip netip.Addr) bool {
	if !ip.IsValid() || s.empty() {
		return false
	}
	uip := ip.Unmap()
	if uip.Is4() {
		if len(s.v4) == 0 {
			return false
		}
		a4 := uip.As4()
		v := binary.BigEndian.Uint32(a4[:])
		idx := sort.Search(len(s.v4), func(i int) bool {
			return s.v4[i].start > v
		}) - 1
		return idx >= 0 && v <= s.v4[idx].end
	}
	if len(s.v6) == 0 {
		return false
	}
	a16 := uip.As16()
	v := uint128{
		hi: binary.BigEndian.Uint64(a16[:8]),
		lo: binary.BigEndian.Uint64(a16[8:]),
	}
	idx := sort.Search(len(s.v6), func(i int) bool {
		return cmp128(s.v6[i].start, v) > 0
	}) - 1
	return idx >= 0 && cmp128(v, s.v6[idx].end) <= 0
}

func parseCIDROrIP(raw string) (netip.Prefix, error) {
	if strings.Contains(raw, "/") {
		pfx, err := netip.ParsePrefix(raw)
		if err != nil {
			return netip.Prefix{}, err
		}
		addr := pfx.Addr()
		bits := pfx.Bits()
		if addr.Is4In6() {
			if bits < 96 {
				return netip.Prefix{}, fmt.Errorf("IPv4-mapped IPv6 CIDR %q must have prefix length >= 96", raw)
			}
			addr = addr.Unmap()
			bits -= 96
		}
		out := netip.PrefixFrom(addr, bits).Masked()
		if !out.IsValid() {
			return netip.Prefix{}, fmt.Errorf("invalid CIDR prefix %q", raw)
		}
		return out, nil
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]")
	ip, err := netip.ParseAddr(trimmed)
	if err != nil {
		return netip.Prefix{}, err
	}
	ip = ip.Unmap()
	return netip.PrefixFrom(ip, ip.BitLen()), nil
}

// SplitMatcher evaluates domain, CIDR, and DNS-learned IP split-tunnel rules
// safely from multiple goroutines.
type SplitMatcher struct {
	cfg       SplitTunnelConfig
	mode      SplitTunnelMode
	domains   []domainRule
	domainIdx domainSet
	cidrs     []netip.Prefix
	cidrIdx   cidrSet

	cacheMu  sync.RWMutex
	ipCache  map[netip.Addr]dnsRoute
	maxCache int
	now      func() time.Time
}

// NewSplitMatcher validates cfg and constructs a thread-safe SplitMatcher.
func NewSplitMatcher(cfg SplitTunnelConfig) (*SplitMatcher, error) {
	rules, err := parseSplitRules(cfg)
	if err != nil {
		return nil, err
	}
	var domIdx domainSet
	for _, r := range rules.domains {
		if r.includeApex {
			domIdx.addSuffix(r.base)
		} else {
			domIdx.addSubdomainOnly(r.base)
		}
	}
	cfgCopy := SplitTunnelConfig{
		Mode:    rules.mode,
		Domains: append([]string(nil), cfg.Domains...),
		CIDRs:   append([]string(nil), cfg.CIDRs...),
		Apps:    append([]string(nil), cfg.Apps...),
	}
	return &SplitMatcher{
		cfg:       cfgCopy,
		mode:      rules.mode,
		domains:   rules.domains,
		domainIdx: domIdx,
		cidrs:     rules.cidrs,
		cidrIdx:   buildCIDRSet(rules.cidrs),
		ipCache:   make(map[netip.Addr]dnsRoute),
		maxCache:  defaultSplitIPCacheCap,
		now:       time.Now,
	}, nil
}

// Validate checks the underlying SplitTunnelConfig for validity.
func (m *SplitMatcher) Validate() error {
	if m == nil {
		return nil
	}
	return m.cfg.Validate()
}

// Mode returns the canonical split-tunnel mode.
func (m *SplitMatcher) Mode() SplitTunnelMode {
	if m == nil {
		return SplitTunnelDisabled
	}
	return m.mode
}

// Active reports whether split tunneling is enabled (exclude or include mode).
func (m *SplitMatcher) Active() bool {
	if m == nil {
		return false
	}
	return m.mode == SplitTunnelExclude || m.mode == SplitTunnelInclude
}

// HasDomainRules reports whether split tunneling is active and has at least one
// configured domain matcher.
func (m *SplitMatcher) HasDomainRules() bool {
	if m == nil || !m.Active() {
		return false
	}
	return len(m.domains) > 0
}

// Config returns a defensive copy of the matcher's SplitTunnelConfig.
func (m *SplitMatcher) Config() SplitTunnelConfig {
	if m == nil {
		return SplitTunnelConfig{Mode: SplitTunnelDisabled}
	}
	return SplitTunnelConfig{
		Mode:    m.cfg.Mode,
		Domains: append([]string(nil), m.cfg.Domains...),
		CIDRs:   append([]string(nil), m.cfg.CIDRs...),
		Apps:    append([]string(nil), m.cfg.Apps...),
	}
}

// MatchesDomain reports whether host matches any configured domain rule.
func (m *SplitMatcher) MatchesDomain(host string) bool {
	if m == nil || m.domainIdx.empty() {
		return false
	}
	norm := normalizeMatchHost(host)
	if norm == "" {
		return false
	}
	return m.domainIdx.match(norm)
}

// MatchesIP reports whether ip matches any configured static CIDR or IP rule.
func (m *SplitMatcher) MatchesIP(ip netip.Addr) bool {
	if m == nil || !ip.IsValid() || m.cidrIdx.empty() {
		return false
	}
	return m.cidrIdx.contains(ip)
}

type dnsRoute struct {
	expiry time.Time
	match  bool
}

// RecordDNS gives VPN destinations precedence when two observed domains
// share an IP. An excluded name cannot overwrite a live VPN decision.
func (m *SplitMatcher) RecordDNS(domain string, ips []netip.Addr, ttl time.Duration) {
	if m == nil || !m.Active() || len(ips) == 0 {
		return
	}
	match := m.MatchesDomain(domain)
	if len(m.domains) == 0 || (!match && m.mode != SplitTunnelExclude) || ttl <= 0 {
		return
	}
	if ttl > maxSplitDNSTTL {
		ttl = maxSplitDNSTTL
	}
	now := m.nowFn()()
	exp := now.Add(ttl)

	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	if m.ipCache == nil {
		m.ipCache = make(map[netip.Addr]dnsRoute)
	}
	capLimit := m.maxCache
	if capLimit <= 0 {
		capLimit = defaultSplitIPCacheCap
	}

	for _, rawIP := range ips {
		if !rawIP.IsValid() {
			continue
		}
		ip := rawIP.Unmap()
		if _, exists := m.ipCache[ip]; !exists && len(m.ipCache) >= capLimit {
			m.evictCacheLocked(now, capLimit)
		}
		if cur, exists := m.ipCache[ip]; exists && cur.expiry.After(now) {
			if !cur.match && match || (cur.match == match && !exp.After(cur.expiry)) {
				continue
			}
		}
		m.ipCache[ip] = dnsRoute{expiry: exp, match: match}
	}
}

func (m *SplitMatcher) evictCacheLocked(now time.Time, capLimit int) {
	for k, exp := range m.ipCache {
		if !exp.expiry.After(now) {
			delete(m.ipCache, k)
		}
	}
	if len(m.ipCache) < capLimit {
		return
	}
	// Evict the entry expiring soonest so the cache remains strictly bounded.
	var oldestKey netip.Addr
	var oldestExp time.Time
	first := true
	for k, exp := range m.ipCache {
		if first || exp.expiry.Before(oldestExp) {
			oldestKey = k
			oldestExp = exp.expiry
			first = false
		}
	}
	if !first {
		delete(m.ipCache, oldestKey)
	}
}

// HasCachedIP reports whether ip is currently cached via a prior DNS answer for
// a matching domain rule.
func (m *SplitMatcher) HasCachedIP(ip netip.Addr) bool {
	if m == nil || !ip.IsValid() {
		return false
	}
	uip := ip.Unmap()
	now := m.nowFn()()
	m.cacheMu.RLock()
	exp, ok := m.ipCache[uip]
	m.cacheMu.RUnlock()
	return ok && exp.match && exp.expiry.After(now)
}

// ShouldDirect reports whether traffic to (host, ip) should bypass the VPN and
// go directly over the OS network.
//
// Either host (a domain name or IP literal) or ip (a parsed netip.Addr) may be
// empty/invalid; both are evaluated when present.
func (m *SplitMatcher) ShouldDirect(host string, ip netip.Addr) bool {
	if m == nil || !m.Active() {
		return false
	}
	matched := false
	norm := normalizeMatchHost(host)
	if norm != "" {
		if parsedIP, err := netip.ParseAddr(norm); err == nil {
			parsedIP = parsedIP.Unmap()
			if !ip.IsValid() {
				ip = parsedIP
			} else if m.MatchesIP(parsedIP) || m.HasCachedIP(parsedIP) {
				matched = true
			}
		} else if m.MatchesDomain(norm) {
			matched = true
		}
	}
	if !matched && ip.IsValid() {
		uip := ip.Unmap()
		if m.MatchesIP(uip) || m.HasCachedIP(uip) {
			matched = true
		}
	}

	switch m.mode {
	case SplitTunnelExclude:
		return matched
	case SplitTunnelInclude:
		return !matched
	default:
		return false
	}
}

func (m *SplitMatcher) nowFn() func() time.Time {
	if m != nil && m.now != nil {
		return m.now
	}
	return time.Now
}

func normalizeMatchHost(host string) string {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return ""
	}
	if isASCII(h) {
		return strings.ToLower(h)
	}
	if ascii, err := idna.Lookup.ToASCII(h); err == nil && ascii != "" {
		return strings.ToLower(strings.TrimSuffix(ascii, "."))
	}
	return strings.ToLower(h)
}
