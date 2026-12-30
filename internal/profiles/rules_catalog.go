package profiles

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// Throne-style 1-click routing preset IDs.
const (
	PresetGlobalProxy       = "preset-global-proxy"
	PresetBypassRussia      = "preset-bypass-russia"
	PresetProxyAntiZapret   = "preset-proxy-antizapret"
	PresetProxyRefilter     = "preset-proxy-refilter"
	PresetProxyRUBlocked    = "preset-proxy-ru-blocked"
	PresetBypassIran        = "preset-bypass-iran"
	PresetBypassChina       = "preset-bypass-china"
	PresetProxyChinaBlocked = "preset-proxy-china-blocked"
)

// ErrPresetNotFound is returned when ApplyRoutingPreset/ApplyRoutingLayer receives an unknown presetID.
var ErrPresetNotFound = errors.New("profiles: routing preset not found")

// RoutingPreset defines a Throne-style 1-click profile routing add-on layer
// combining curated built-in RuleSetIDs with a suggested catch-all DefaultRouteAction,
// explicit dependency tags, DNS/private-IP handling metadata, and search tags (R1/R2/R3).
type RoutingPreset struct {
	ID                 string   `json:"id"`
	NameEN             string   `json:"name_en"`
	NameRU             string   `json:"name_ru"`
	DescriptionEN      string   `json:"description_en"`
	DescriptionRU      string   `json:"description_ru"`
	Country            string   `json:"country,omitempty"`
	Tags               []string `json:"tags,omitempty"`
	Dependencies       []string `json:"dependencies,omitempty"`
	DefaultRouteAction string   `json:"default_route_action"`
	MatchAction        string   `json:"match_action"`
	RuleSetIDs         []string `json:"rule_set_ids"`
	DNSMode            string   `json:"dns_mode,omitempty"`        // e.g. "hijack_proxy", "direct_domestic"
	PrivateIPMode      string   `json:"private_ip_mode,omitempty"` // e.g. "direct"
	SourceVersion      string   `json:"source_version,omitempty"`
}

// Clone returns a deep copy of p.
func (p RoutingPreset) Clone() RoutingPreset {
	cp := p
	cp.Tags = slices.Clone(p.Tags)
	cp.Dependencies = slices.Clone(p.Dependencies)
	cp.RuleSetIDs = slices.Clone(p.RuleSetIDs)
	return cp
}

// LocalizedName returns NameRU for Russian locales and NameEN otherwise.
func (p RoutingPreset) LocalizedName(lang string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "ru") && p.NameRU != "" {
		return p.NameRU
	}
	return p.NameEN
}

// LocalizedDescription returns DescriptionRU for Russian locales and DescriptionEN otherwise.
func (p RoutingPreset) LocalizedDescription(lang string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "ru") && p.DescriptionRU != "" {
		return p.DescriptionRU
	}
	return p.DescriptionEN
}

// CommonDomainZones returns common country/IDN TLD zones for quick rule chips.
func CommonDomainZones() []string {
	return []string{".ru", ".рф", ".ir", ".cn", ".by", ".kz"}
}

// RoutingPresetCatalog returns all Throne-style 1-click routing presets (R1/R3).
func RoutingPresetCatalog() []RoutingPreset {
	return []RoutingPreset{
		{
			ID:                 PresetGlobalProxy,
			NameEN:             "Global Proxy",
			NameRU:             "Весь трафик",
			DescriptionEN:      "Route all internet traffic through VPN while bypassing local LAN/private subnets",
			DescriptionRU:      "Весь трафик через VPN, локальная сеть (LAN) — напрямую",
			Country:            "global",
			Tags:               []string{"global", "all", "lan", "private"},
			Dependencies:       []string{"bypass-lan"},
			DefaultRouteAction: RouteActionProxy,
			MatchAction:        RouteActionDirect,
			RuleSetIDs:         []string{BuiltinRuleSetBypassLANID},
			DNSMode:            "hijack_proxy",
			PrivateIPMode:      "direct",
			SourceVersion:      "throne-preset-2026.12",
		},
		{
			ID:                 PresetBypassRussia,
			NameEN:             "Bypass Russia",
			NameRU:             "Обход РФ",
			DescriptionEN:      "Send .ru/.рф, Russian services, and RU GeoIP directly (geoip-ru + geosite-ru + geosite-category-ru + geosite-ru-available-only-inside); route remaining traffic via VPN",
			DescriptionRU:      "Сайты .ru/.рф, российские сервисы и подсети РФ — напрямую (все 4 зависимости Throne), остальное — через VPN",
			Country:            "RU",
			Tags:               []string{"russia", "ru", ".ru", ".рф", "xn--p1ai", "bypass", "geosite-ru", "geoip-ru"},
			Dependencies:       []string{"geoip-ru", "geosite-ru", "geosite-category-ru", "geosite-ru-available-only-inside"},
			DefaultRouteAction: RouteActionProxy,
			MatchAction:        RouteActionDirect,
			RuleSetIDs:         []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetBypassRUID},
			DNSMode:            "hijack_proxy",
			PrivateIPMode:      "direct",
			SourceVersion:      "throne-ru-2026.12",
		},
		{
			ID:                 PresetProxyRUBlocked,
			NameEN:             "Proxy Russia Blocked",
			NameRU:             "Заблокированные РФ",
			DescriptionEN:      "Route blocked domains & IPs (geoip-ru-blocked + geosite-ru-blocked) via VPN; other destinations use the VPN fallback unless another rule matches",
			DescriptionRU:      "Заблокированные домены и IP (RunetFreedom) через VPN, остальное идёт через VPN, если нет другого правила",
			Country:            "RU",
			Tags:               []string{"russia", "ru", "blocked", "runetfreedom", "geosite-ru-blocked", "geoip-ru-blocked"},
			Dependencies:       []string{"geoip-ru-blocked", "geosite-ru-blocked"},
			DefaultRouteAction: RouteActionProxy,
			MatchAction:        RouteActionProxy,
			RuleSetIDs:         []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetProxyRUBlockedID},
			DNSMode:            "hijack_proxy",
			PrivateIPMode:      "direct",
			SourceVersion:      "throne-ru-2026.12",
		},
		{
			ID:                 PresetProxyAntiZapret,
			NameEN:             "Proxy Antizapret",
			NameRU:             "Антизапрет (Antizapret)",
			DescriptionEN:      "Route Antizapret blocked registry (antizapret.srs) via VPN; other destinations use the VPN fallback unless another rule matches",
			DescriptionRU:      "Реестр Antizapret (antizapret.srs) через VPN, остальное идёт через VPN, если нет другого правила",
			Country:            "RU",
			Tags:               []string{"russia", "ru", "antizapret", "blocked", "srs"},
			Dependencies:       []string{"antizapret.srs"},
			DefaultRouteAction: RouteActionProxy,
			MatchAction:        RouteActionProxy,
			RuleSetIDs:         []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetProxyAntiZapretID},
			DNSMode:            "hijack_proxy",
			PrivateIPMode:      "direct",
			SourceVersion:      "throne-ru-2026.12",
		},
		{
			ID:                 PresetProxyRefilter,
			NameEN:             "Proxy Refilter",
			NameRU:             "Re:filter (Заблокированные)",
			DescriptionEN:      "Route Re:filter blocked domains & IP ranges (ruleset-domain-refilter_domains.srs + ruleset-ip-refilter_ipsum.srs) via VPN; other destinations use the VPN fallback unless another rule matches",
			DescriptionRU:      "Списки Re:filter (домены + IP .srs) через VPN, остальное идёт через VPN, если нет другого правила",
			Country:            "RU",
			Tags:               []string{"russia", "ru", "refilter", "re:filter", "blocked", "srs"},
			Dependencies:       []string{"ruleset-domain-refilter_domains.srs", "ruleset-ip-refilter_ipsum.srs"},
			DefaultRouteAction: RouteActionProxy,
			MatchAction:        RouteActionProxy,
			RuleSetIDs:         []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetProxyRefilterID},
			DNSMode:            "hijack_proxy",
			PrivateIPMode:      "direct",
			SourceVersion:      "throne-ru-2026.12",
		},
		{
			ID:                 PresetBypassIran,
			NameEN:             "Bypass Iran",
			NameRU:             "Обход Ирана",
			DescriptionEN:      "Send .ir, domestic Iranian services, and IR GeoIP directly (geoip-ir + geosite-ir + geosite-category-ir); route remaining traffic via VPN",
			DescriptionRU:      "Сайты .ir, локальные сервисы и подсети Ирана — напрямую, остальное — через VPN",
			Country:            "IR",
			Tags:               []string{"iran", "ir", ".ir", "bypass", "geosite-ir", "geoip-ir"},
			Dependencies:       []string{"geoip-ir", "geosite-ir", "geosite-category-ir"},
			DefaultRouteAction: RouteActionProxy,
			MatchAction:        RouteActionDirect,
			RuleSetIDs:         []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetBypassIranID},
			DNSMode:            "hijack_proxy",
			PrivateIPMode:      "direct",
			SourceVersion:      "throne-ir-2026.12",
		},
		{
			ID:                 PresetBypassChina,
			NameEN:             "Bypass China",
			NameRU:             "Обход Китая",
			DescriptionEN:      "Send .cn, domestic Chinese services, and CN GeoIP directly (geoip-cn + geosite-cn); route remaining traffic via VPN",
			DescriptionRU:      "Сайты .cn, локальные сервисы и подсети Китая — напрямую, остальное — через VPN",
			Country:            "CN",
			Tags:               []string{"china", "cn", ".cn", "bypass", "geosite-cn", "geoip-cn"},
			Dependencies:       []string{"geoip-cn", "geosite-cn"},
			DefaultRouteAction: RouteActionProxy,
			MatchAction:        RouteActionDirect,
			RuleSetIDs:         []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetBypassChinaID},
			DNSMode:            "hijack_proxy",
			PrivateIPMode:      "direct",
			SourceVersion:      "throne-cn-2026.12",
		},
		{
			ID:                 PresetProxyChinaBlocked,
			NameEN:             "Proxy China Blocked",
			NameRU:             "Заблокированные КНР",
			DescriptionEN:      "Route non-CN / blocked international services (geosite-geolocation-!cn) via VPN; other destinations use the VPN fallback unless another rule matches",
			DescriptionRU:      "Зарубежные/заблокированные сервисы в Китае (geosite-geolocation-!cn) через VPN, остальное идёт через VPN, если нет другого правила",
			Country:            "CN",
			Tags:               []string{"china", "cn", "blocked", "gfw", "geosite-geolocation-!cn"},
			Dependencies:       []string{"geosite-geolocation-!cn"},
			DefaultRouteAction: RouteActionProxy,
			MatchAction:        RouteActionProxy,
			RuleSetIDs:         []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetProxyChinaBlockedID},
			DNSMode:            "hijack_proxy",
			PrivateIPMode:      "direct",
			SourceVersion:      "throne-cn-2026.12",
		},
	}
}

// Match only obsolete stock copy so edited descriptions survive upgrades.
func isObsoleteBuiltinDescription(id, desc string) bool {
	switch id {
	case BuiltinRuleSetProxyAntiZapretID:
		return desc == "Route Antizapret blocked domains & IP ranges via VPN (antizapret.srs; best paired with Default = Direct)."
	case BuiltinRuleSetProxyChinaBlockedID:
		return desc == "Route blocked/international services outside China (geosite-geolocation-!cn) via VPN; send domestic traffic direct."
	}
	return false
}

// GetRoutingPreset looks up a routing preset by ID (case-insensitive).
func GetRoutingPreset(presetID string) (RoutingPreset, bool) {
	want := strings.ToLower(strings.TrimSpace(presetID))
	if want == "" {
		return RoutingPreset{}, false
	}
	for _, p := range RoutingPresetCatalog() {
		if strings.ToLower(p.ID) == want {
			return p.Clone(), true
		}
	}
	return RoutingPreset{}, false
}

// DetectActiveRoutingPreset returns the catalog preset ID currently active on meta
// (checking attached enabled RoutingLayers first, then falling back to legacy RuleSetIDs
// + DefaultRouteAction matching), or "" when customized.
func DetectActiveRoutingPreset(meta ProfileMeta, ruleSets []RuleSet) string {
	// 1. New R1 layered model: check enabled RoutingLayers.
	var enabledLayers []RoutingLayer
	for _, layer := range meta.RoutingLayers {
		if layer.Enabled {
			enabledLayers = append(enabledLayers, layer)
		}
	}
	if len(enabledLayers) == 1 {
		pid := strings.TrimSpace(enabledLayers[0].PresetID)
		if pid == "" {
			pid = strings.TrimSpace(enabledLayers[0].ID)
		}
		if p, ok := GetRoutingPreset(pid); ok {
			return p.ID
		}
	}
	if len(meta.RoutingLayers) > 0 {
		// Multiple layers or all layers disabled -> customized/layered state.
		return ""
	}

	// 2. Legacy pre-R1 profile matching.
	effDef := meta.NormalizedDefaultRouteAction()
	if effDef == "" {
		effDef = RouteActionProxy
	}
	rsEnabled := make(map[string]bool, len(ruleSets))
	for _, rs := range ruleSets {
		rsEnabled[strings.ToLower(strings.TrimSpace(rs.ID))] = rs.Enabled && !rs.GloballyDisabled
	}
	var activeAttached []string
	if len(meta.RuleSetLinks) > 0 {
		for _, l := range meta.RuleSetLinks {
			if !l.Enabled {
				continue
			}
			id := strings.ToLower(strings.TrimSpace(l.RuleSetID))
			if id == "" || slices.Contains(activeAttached, id) {
				continue
			}
			activeAttached = append(activeAttached, id)
		}
	} else {
		for _, rawID := range meta.RuleSetIDs {
			id := strings.ToLower(strings.TrimSpace(rawID))
			if id == "" {
				continue
			}
			if en, known := rsEnabled[id]; known && !en {
				continue
			}
			if !slices.Contains(activeAttached, id) {
				activeAttached = append(activeAttached, id)
			}
		}
	}
	for _, p := range RoutingPresetCatalog() {
		if p.DefaultRouteAction != effDef || len(p.RuleSetIDs) != len(activeAttached) {
			continue
		}
		allMatch := true
		for _, wantID := range p.RuleSetIDs {
			if !slices.Contains(activeAttached, strings.ToLower(wantID)) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return p.ID
		}
	}
	return ""
}

// ApplyRoutingPreset atomically applies a Throne-style routing preset as a decoupled layer
// on profileID (R1):
//   - attaches/enables the preset as a RoutingLayer on profileID,
//   - NEVER mutates global RuleSet.Enabled or affects any other profile,
//   - NEVER overwrites the user's personal DefaultRouteAction, RoutingRules, AppSplit, or RuleSetLinks!
func (s *Store) ApplyRoutingPreset(profileID, presetID string) (ProfileMeta, error) {
	return s.ApplyRoutingLayer(profileID, presetID, ApplyPresetOptions{
		MatchesOnly:        false,
		KeepExistingLayers: false,
	})
}

// MigrateLegacyAntiZapretSource performs an explicit user-confirmed migration for an
// existing store whose builtin-proxy-antizapret previously pointed to Re:filter lists (R3).
// target must be "antizapret" (switch builtin-proxy-antizapret to real antizapret.srs)
// or "refilter" (keep Re:filter via builtin-proxy-refilter and update profile references).
func (s *Store) MigrateLegacyAntiZapretSource(target string) (RuleSet, error) {
	mode := strings.ToLower(strings.TrimSpace(target))
	if mode != "antizapret" && mode != "refilter" {
		return RuleSet{}, errors.New("profiles: migration target must be \"antizapret\" or \"refilter\"")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return RuleSet{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return RuleSet{}, err
	}

	next := s.cloneIndexLocked()
	ensureBuiltinsInIndex(&next)

	var azTpl, rfTpl RuleSet
	for _, tpl := range BuiltinRuleSetTemplates() {
		switch tpl.ID {
		case BuiltinRuleSetProxyAntiZapretID:
			azTpl = tpl.Clone()
		case BuiltinRuleSetProxyRefilterID:
			rfTpl = tpl.Clone()
		}
	}

	now := time.Now().UTC()
	var result RuleSet
	for i := range next.RuleSets {
		if strings.EqualFold(next.RuleSets[i].ID, BuiltinRuleSetProxyAntiZapretID) {
			next.RuleSets[i].Name = azTpl.Name
			next.RuleSets[i].Description = azTpl.Description
			next.RuleSets[i].RemoteURL = azTpl.RemoteURL
			next.RuleSets[i].RemoteURLs = slices.Clone(azTpl.RemoteURLs)
			next.RuleSets[i].SourceParts = make([]RuleSetSourcePart, len(azTpl.SourceParts))
			for pi, part := range azTpl.SourceParts {
				next.RuleSets[i].SourceParts[pi] = part.Clone()
			}
			next.RuleSets[i].SourceLicense = azTpl.SourceLicense
			next.RuleSets[i].MigrationHint = ""
			next.RuleSets[i].UpdatedAt = now
			if mode == "antizapret" {
				result = next.RuleSets[i].Clone()
			}
		}
	}

	if mode == "refilter" {
		// Copy any previously fetched entries from legacy AntiZapret to Refilter if Refilter has none yet,
		// and re-point profiles that used legacy AntiZapret to Proxy Refilter.
		for i := range next.RuleSets {
			if strings.EqualFold(next.RuleSets[i].ID, BuiltinRuleSetProxyRefilterID) {
				next.RuleSets[i].RemoteURL = rfTpl.RemoteURL
				next.RuleSets[i].RemoteURLs = slices.Clone(rfTpl.RemoteURLs)
				next.RuleSets[i].UpdatedAt = now
				result = next.RuleSets[i].Clone()
				break
			}
		}
		for i := range next.Profiles {
			p := &next.Profiles[i]
			for li := range p.RuleSetLinks {
				if strings.EqualFold(p.RuleSetLinks[li].RuleSetID, BuiltinRuleSetProxyAntiZapretID) {
					p.RuleSetLinks[li].RuleSetID = BuiltinRuleSetProxyRefilterID
				}
			}
			for li := range p.RoutingLayers {
				if strings.EqualFold(p.RoutingLayers[li].PresetID, PresetProxyAntiZapret) || strings.EqualFold(p.RoutingLayers[li].ID, PresetProxyAntiZapret) {
					p.RoutingLayers[li].ID = PresetProxyRefilter
					p.RoutingLayers[li].PresetID = PresetProxyRefilter
					p.RoutingLayers[li].Name = "Proxy Refilter"
				}
				for si := range p.RoutingLayers[li].RuleSetIDs {
					if strings.EqualFold(p.RoutingLayers[li].RuleSetIDs[si], BuiltinRuleSetProxyAntiZapretID) {
						p.RoutingLayers[li].RuleSetIDs[si] = BuiltinRuleSetProxyRefilterID
					}
				}
			}
			for si := range p.RuleSetIDs {
				if strings.EqualFold(p.RuleSetIDs[si], BuiltinRuleSetProxyAntiZapretID) {
					p.RuleSetIDs[si] = BuiltinRuleSetProxyRefilterID
				}
			}
		}
	}

	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		return RuleSet{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	return result, nil
}

// BuiltinRuleSetTemplates returns fresh copies of the Throne-style built-in catalog RuleSets (R3).
// Only "Bypass LAN / Private" is enabled by default for legacy profiles; per-profile links and
// RoutingLayers activate any set strictly for that profile without mutating other profiles.
func BuiltinRuleSetTemplates() []RuleSet {
	epoch := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// R3: Bypass Russia includes all 4 Throne dependencies:
	// geoip-ru, geosite-ru, geosite-category-ru, geosite-ru-available-only-inside.
	ruParts := []RuleSetSourcePart{
		{
			Tag:      "geoip-ru",
			URL:      "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/ru.srs",
			Mirrors:  []string{"https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-ru.srs"},
			Required: true,
		},
		{
			// SagerNet/MetaCubeX no longer publish geosite-ru; Throne's current
			// routeprofiles srslist maps it to hiddify-geo's country rule-set.
			Tag:      "geosite-ru",
			URL:      "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/country/geosite-ru.srs",
			Required: true,
		},
		{
			Tag:      "geosite-category-ru",
			URL:      "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ru.srs",
			Mirrors:  []string{"https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ru.srs"},
			Required: true,
		},
		{
			// Removed from SagerNet/MetaCubeX; current source per Throne srslist.
			Tag:      "geosite-ru-available-only-inside",
			URL:      "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/rule-set-geosite/geosite-ru-available-only-inside.srs",
			Required: true,
		},
	}
	ruURLs := []string{ruParts[0].URL, ruParts[1].URL, ruParts[2].URL, ruParts[3].URL}

	// R3: Proxy Antizapret points to real antizapret.srs (separated from Re:filter!).
	antiZapretParts := []RuleSetSourcePart{
		{
			Tag:      "antizapret.srs",
			URL:      "https://github.com/savely-krasovsky/antizapret-sing-box/releases/latest/download/antizapret.srs",
			Required: true,
		},
	}
	antiZapretURLs := []string{antiZapretParts[0].URL}

	// R3: Proxy Refilter points to real Re:filter binary .srs domains + IP ranges.
	refilterParts := []RuleSetSourcePart{
		{
			Tag:      "ruleset-domain-refilter_domains.srs",
			URL:      "https://github.com/1andrevich/Re-filter-lists/releases/latest/download/ruleset-domain-refilter_domains.srs",
			Mirrors:  []string{"https://raw.githubusercontent.com/1andrevich/Re-filter-lists/main/domains_all.lst"},
			Required: true,
		},
		{
			Tag:      "ruleset-ip-refilter_ipsum.srs",
			URL:      "https://github.com/1andrevich/Re-filter-lists/releases/latest/download/ruleset-ip-refilter_ipsum.srs",
			Mirrors:  []string{"https://raw.githubusercontent.com/1andrevich/Re-filter-lists/main/ipsum.lst"},
			Required: true,
		},
	}
	refilterURLs := []string{refilterParts[0].URL, refilterParts[1].URL}

	ruBlockedParts := []RuleSetSourcePart{
		{
			Tag:      "geosite-ru-blocked",
			URL:      "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/rule-set-geosite/geosite-ru-blocked.srs",
			Required: true,
		},
		{
			Tag:      "geoip-ru-blocked",
			URL:      "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/rule-set-geoip/geoip-ru-blocked.srs",
			Required: true,
		},
	}
	ruBlockedURLs := []string{ruBlockedParts[0].URL, ruBlockedParts[1].URL}

	iranParts := []RuleSetSourcePart{
		{
			Tag: "geoip-ir",
			URL: "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geoip-ir.srs",
			Mirrors: []string{
				"https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/ir.srs",
				"https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-ir.srs",
			},
			Required: true,
		},
		{
			// SagerNet/MetaCubeX no longer publish geosite-ir; current source per Throne srslist.
			Tag:      "geosite-ir",
			URL:      "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geosite-ir.srs",
			Required: true,
		},
	}
	iranURLs := []string{iranParts[0].URL, iranParts[1].URL}

	chinaParts := []RuleSetSourcePart{
		{
			Tag:      "geoip-cn",
			URL:      "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/cn.srs",
			Mirrors:  []string{"https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs"},
			Required: true,
		},
		{
			Tag:      "geosite-cn",
			URL:      "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs",
			Mirrors:  []string{"https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs"},
			Required: true,
		},
	}
	chinaURLs := []string{chinaParts[0].URL, chinaParts[1].URL}

	chinaBlockedParts := []RuleSetSourcePart{
		{
			Tag:      "geosite-geolocation-!cn",
			URL:      "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/geolocation-!cn.srs",
			Mirrors:  []string{"https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-geolocation-!cn.srs"},
			Required: true,
		},
	}
	chinaBlockedURLs := []string{chinaBlockedParts[0].URL}

	adsParts := []RuleSetSourcePart{
		{
			Tag:      "geosite-category-ads-all",
			URL:      "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ads-all.srs",
			Mirrors:  []string{"https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ads-all.srs"},
			Required: true,
		},
	}
	adsURLs := []string{adsParts[0].URL}

	return []RuleSet{
		{
			ID:            BuiltinRuleSetBypassLANID,
			Name:          "Bypass LAN / Private",
			Description:   "RFC1918, RFC6598 CGNAT, loopback, link-local, IPv6 ULA, and local LAN domains",
			CoverageNote:  "Private/local IPv4 & IPv6 CIDRs + local hostnames",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "bypass_lan",
			BuiltIn:       true,
			Enabled:       true,
			DefaultAction: RouteActionDirect,
			Country:       "global",
			Tags:          []string{"lan", "private", "local", "rfc1918"},
			SourceVersion: "rfc1918-rfc6598-2026.12",
			SourceLicense: "CC0-1.0 (IANA reserved private ranges)",
			Domains:       []string{"localhost"},
			Suffixes:      []string{"local", "lan", "home.arpa", "internal"},
			CIDRs: []string{
				"10.0.0.0/8",
				"172.16.0.0/12",
				"192.168.0.0/16",
				"100.64.0.0/10",
				"127.0.0.0/8",
				"169.254.0.0/16",
				"::1/128",
				"fc00::/7",
				"fe80::/10",
			},
			UpdatedAt: epoch,
		},
		{
			ID:            BuiltinRuleSetBypassRUID,
			Name:          "Bypass Russia (GeoSite + GeoIP RU)",
			Description:   "Offline starter .ru/.рф zones and key Russian services; 1-click HTTPS/mirror update fetches all 4 Throne RU dependencies (geoip-ru, geosite-ru, geosite-category-ru, geosite-ru-available-only-inside).",
			CoverageNote:  "Starter domain suffixes (.ru, .рф + domestic services, 0 GeoIP CIDRs offline)",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "bypass_ru",
			BuiltIn:       true,
			Enabled:       false,
			DefaultAction: RouteActionDirect,
			RemoteURL:     ruURLs[0],
			RemoteURLs:    ruURLs,
			SourceParts:   ruParts,
			Country:       "RU",
			Tags:          []string{"russia", "ru", ".ru", ".рф", "xn--p1ai", "geoip-ru", "geosite-ru", "geosite-category-ru", "geosite-ru-available-only-inside"},
			SourceVersion: "starter-suffixes-2026.12",
			SourceLicense: "CC0-1.0 starter / GPL-3.0-only MetaCubeX, SagerNet, hiddify-geo & RunetFreedom upstream",
			Suffixes: []string{
				"ru",
				"xn--p1ai", // .рф
				"su",
				"moscow",
				"tatar",
				"xn--80adxhks", // .москва
				"xn--p1acf",    // .рус
				"gosuslugi.ru",
				"sberbank.ru",
				"tinkoff.ru",
				"tbank.ru",
				"vtb.ru",
				"alfabank.ru",
				"yandex.ru",
				"ya.ru",
				"yandex.net",
				"yastatic.net",
				"vk.com",
				"vk.ru",
				"userapi.com",
				"ok.ru",
				"mail.ru",
				"ozon.ru",
				"wildberries.ru",
				"avito.ru",
				"rzd.ru",
				"mos.ru",
				"nalog.gov.ru",
				"kp.ru",
				"kinopoisk.ru",
				"rutube.ru",
				"dzen.ru",
				"2gis.ru",
				"hh.ru",
				"mts.ru",
				"megafon.ru",
				"beeline.ru",
				"tele2.ru",
			},
			UpdatedAt: epoch,
		},
		{
			ID:            BuiltinRuleSetProxyAntiZapretID,
			Name:          "Proxy Antizapret",
			Description:   "Route Antizapret blocked domains & IP ranges via VPN (antizapret.srs).",
			CoverageNote:  "Starter blocked domains offline (0 GeoIP CIDRs until updated via HTTPS)",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "proxy_antizapret",
			BuiltIn:       true,
			Enabled:       false,
			DefaultAction: RouteActionProxy,
			RemoteURL:     antiZapretURLs[0],
			RemoteURLs:    antiZapretURLs,
			SourceParts:   antiZapretParts,
			Country:       "RU",
			Tags:          []string{"russia", "ru", "antizapret", "blocked", "srs"},
			SourceVersion: "starter-suffixes-2026.12",
			SourceLicense: "CC0-1.0 starter / MIT savely-krasovsky/antizapret-sing-box upstream",
			Suffixes: []string{
				"youtube.com",
				"googlevideo.com",
				"ytimg.com",
				"youtu.be",
				"ggpht.com",
				"discord.com",
				"discordapp.com",
				"discord.gg",
				"discord.media",
				"instagram.com",
				"cdninstagram.com",
				"facebook.com",
				"fbcdn.net",
				"twitter.com",
				"x.com",
				"twimg.com",
				"t.co",
				"rutracker.org",
				"nnmclub.to",
				"rutor.info",
				"flibusta.is",
				"meduza.io",
				"bbc.com",
				"dw.com",
				"medium.com",
				"patreon.com",
				"proton.me",
				"protonmail.com",
				"signal.org",
				"chatgpt.com",
				"openai.com",
			},
			UpdatedAt: epoch,
		},
		{
			ID:            BuiltinRuleSetProxyRefilterID,
			Name:          "Proxy Refilter (Re:filter)",
			Description:   "Route Re:filter blocked domains & IP ranges via VPN (ruleset-domain-refilter_domains.srs + ruleset-ip-refilter_ipsum.srs).",
			CoverageNote:  "Starter blocked domains offline (0 GeoIP CIDRs until updated via HTTPS)",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "proxy_refilter",
			BuiltIn:       true,
			Enabled:       false,
			DefaultAction: RouteActionProxy,
			RemoteURL:     refilterURLs[0],
			RemoteURLs:    refilterURLs,
			SourceParts:   refilterParts,
			Country:       "RU",
			Tags:          []string{"russia", "ru", "refilter", "re:filter", "blocked", "srs"},
			SourceVersion: "starter-suffixes-2026.12",
			SourceLicense: "CC0-1.0 starter / MIT 1andrevich/Re-filter-lists upstream",
			Suffixes: []string{
				"youtube.com",
				"googlevideo.com",
				"ytimg.com",
				"youtu.be",
				"discord.com",
				"discordapp.com",
				"discord.gg",
				"instagram.com",
				"cdninstagram.com",
				"facebook.com",
				"fbcdn.net",
				"twitter.com",
				"x.com",
				"twimg.com",
				"rutracker.org",
				"meduza.io",
				"proton.me",
				"signal.org",
				"chatgpt.com",
				"openai.com",
			},
			UpdatedAt: epoch,
		},
		{
			ID:            BuiltinRuleSetProxyRUBlockedID,
			Name:          "Proxy Russia Blocked (RunetFreedom)",
			Description:   "Route blocked domains & IPs in Russia via VPN (RunetFreedom binary .srs GeoSite + GeoIP lists).",
			CoverageNote:  "Starter blocked domains offline (0 GeoIP CIDRs until updated via HTTPS/mirror)",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "proxy_ru_blocked",
			BuiltIn:       true,
			Enabled:       false,
			DefaultAction: RouteActionProxy,
			RemoteURL:     ruBlockedURLs[0],
			RemoteURLs:    ruBlockedURLs,
			SourceParts:   ruBlockedParts,
			Country:       "RU",
			Tags:          []string{"russia", "ru", "blocked", "runetfreedom", "geosite-ru-blocked", "geoip-ru-blocked"},
			SourceVersion: "starter-suffixes-2026.12",
			SourceLicense: "CC0-1.0 starter / GPL-3.0-only RunetFreedom upstream",
			Suffixes: []string{
				"youtube.com",
				"googlevideo.com",
				"ytimg.com",
				"youtu.be",
				"discord.com",
				"discordapp.com",
				"discord.gg",
				"instagram.com",
				"cdninstagram.com",
				"facebook.com",
				"fbcdn.net",
				"twitter.com",
				"x.com",
				"twimg.com",
				"rutracker.org",
				"nnmclub.to",
				"meduza.io",
				"proton.me",
				"signal.org",
				"linkedin.com",
			},
			UpdatedAt: epoch,
		},
		{
			ID:            BuiltinRuleSetBypassIranID,
			Name:          "Bypass Iran (GeoSite + GeoIP IR)",
			Description:   "Starter .ir and domestic domain suffixes offline. Update in 1 click via HTTPS/mirror for full GeoSite + GeoIP IR coverage.",
			CoverageNote:  "Domain suffixes only (.ir + domestic services, 0 GeoIP CIDRs)",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "bypass_iran",
			BuiltIn:       true,
			Enabled:       false,
			DefaultAction: RouteActionDirect,
			RemoteURL:     iranURLs[0],
			RemoteURLs:    iranURLs,
			SourceParts:   iranParts,
			Country:       "IR",
			Tags:          []string{"iran", "ir", ".ir", "bypass", "geosite-ir", "geoip-ir"},
			SourceVersion: "starter-suffixes-2026.12",
			SourceLicense: "CC0-1.0 starter / GPL-3.0-only Chocolate4U, MetaCubeX & SagerNet upstream",
			Suffixes: []string{
				"ir",
				"gov.ir",
				"ac.ir",
				"co.ir",
				"org.ir",
				"net.ir",
				"id.ir",
				"sch.ir",
				"shaparak.ir",
				"digikala.com",
				"aparat.com",
				"snapp.ir",
				"divar.ir",
				"torob.com",
				"cafebazaar.ir",
				"telewebion.com",
				"filimo.com",
				"namava.ir",
			},
			UpdatedAt: epoch,
		},
		{
			ID:            BuiltinRuleSetBypassChinaID,
			Name:          "Bypass China (GeoSite + GeoIP CN)",
			Description:   "Offline starter .cn/.中国 zones and major domestic services; 1-click HTTPS/mirror update fetches full GeoSite + GeoIP CN.",
			CoverageNote:  "Starter domain suffixes (.cn + domestic services, 0 GeoIP CIDRs offline)",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "bypass_china",
			BuiltIn:       true,
			Enabled:       false,
			DefaultAction: RouteActionDirect,
			RemoteURL:     chinaURLs[0],
			RemoteURLs:    chinaURLs,
			SourceParts:   chinaParts,
			Country:       "CN",
			Tags:          []string{"china", "cn", ".cn", "bypass", "geosite-cn", "geoip-cn"},
			SourceVersion: "starter-suffixes-2026.12",
			SourceLicense: "CC0-1.0 starter / GPL-3.0-only MetaCubeX & SagerNet upstream",
			Suffixes: []string{
				"cn",
				"gov.cn",
				"edu.cn",
				"com.cn",
				"org.cn",
				"net.cn",
				"xn--fiqs8s", // .中国
				"baidu.com",
				"qq.com",
				"weixin.qq.com",
				"wechat.com",
				"taobao.com",
				"tmall.com",
				"jd.com",
				"alipay.com",
				"163.com",
				"126.com",
				"bilibili.com",
				"hdslb.com",
				"zhihu.com",
				"weibo.com",
				"douyin.com",
				"bytedance.com",
				"xiaomi.com",
				"huawei.com",
			},
			UpdatedAt: epoch,
		},
		{
			ID:            BuiltinRuleSetProxyChinaBlockedID,
			Name:          "Proxy China Blocked (geolocation-!cn)",
			Description:   "Route blocked/international services outside China (geosite-geolocation-!cn) via VPN.",
			CoverageNote:  "Starter blocked domains offline (update via HTTPS for full geosite-geolocation-!cn)",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "proxy_china_blocked",
			BuiltIn:       true,
			Enabled:       false,
			DefaultAction: RouteActionProxy,
			RemoteURL:     chinaBlockedURLs[0],
			RemoteURLs:    chinaBlockedURLs,
			SourceParts:   chinaBlockedParts,
			Country:       "CN",
			Tags:          []string{"china", "cn", "blocked", "gfw", "geosite-geolocation-!cn"},
			SourceVersion: "starter-suffixes-2026.12",
			SourceLicense: "CC0-1.0 starter / GPL-3.0-only MetaCubeX & SagerNet upstream",
			Suffixes: []string{
				"google.com",
				"youtube.com",
				"googlevideo.com",
				"github.com",
				"wikipedia.org",
				"twitter.com",
				"x.com",
				"telegram.org",
				"t.me",
				"openai.com",
				"chatgpt.com",
				"instagram.com",
				"facebook.com",
			},
			UpdatedAt: epoch,
		},
		{
			ID:            BuiltinRuleSetBlockAdsID,
			Name:          "Block Ads (Category Ads)",
			Description:   "Blocks common ad/tracking domains; 1-click HTTPS/mirror update fetches full category-ads-all.",
			CoverageNote:  "Starter ad/tracker domain suffixes offline",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "block_ads",
			BuiltIn:       true,
			Enabled:       false,
			DefaultAction: RouteActionBlock,
			RemoteURL:     adsURLs[0],
			RemoteURLs:    adsURLs,
			SourceParts:   adsParts,
			Country:       "global",
			Tags:          []string{"ads", "adblock", "trackers", "geosite-category-ads-all"},
			SourceVersion: "starter-suffixes-2026.12",
			SourceLicense: "CC0-1.0 starter / GPL-3.0-only MetaCubeX & SagerNet upstream",
			Suffixes: []string{
				"doubleclick.net",
				"googlesyndication.com",
				"googleadservices.com",
				"adservice.google.com",
				"adnxs.com",
				"criteo.com",
				"taboola.com",
				"outbrain.com",
				"rubiconproject.com",
				"pubmatic.com",
				"openx.net",
				"adsrvr.org",
				"moatads.com",
				"scorecardresearch.com",
				"an.yandex.ru",
				"ads.vk.com",
			},
			UpdatedAt: epoch,
		},
	}
}
