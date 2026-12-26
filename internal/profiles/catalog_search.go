package profiles

import (
	"slices"
	"strings"
	"time"
)

// CatalogDependency describes one downloadable dependency of a catalog entry (R2/R3).
type CatalogDependency struct {
	Tag        string `json:"tag"`
	Kind       string `json:"kind"` // "geosite", "geoip", or "direct_url"
	URL        string `json:"url,omitempty"`
	Required   bool   `json:"required"`
	Downloaded bool   `json:"downloaded"`
}

// CatalogEntry represents one searchable item in the unified routing catalog:
// a routing preset, an installed/built-in RuleSet, or a GeoSite/GeoIP service group (R2).
type CatalogEntry struct {
	ID                 string              `json:"id"`
	Kind               string              `json:"kind"` // "preset", "ruleset", "geosite", or "geoip"
	NameEN             string              `json:"name_en"`
	NameRU             string              `json:"name_ru"`
	DescriptionEN      string              `json:"description_en,omitempty"`
	DescriptionRU      string              `json:"description_ru,omitempty"`
	Country            string              `json:"country,omitempty"`
	Zone               string              `json:"zone,omitempty"`
	Service            string              `json:"service,omitempty"`
	Tags               []string            `json:"tags,omitempty"`
	Source             string              `json:"source,omitempty"`
	DefaultAction      string              `json:"default_action,omitempty"`
	CatchAllAction     string              `json:"catch_all_action,omitempty"`
	Dependencies       []CatalogDependency `json:"dependencies,omitempty"`
	DomainCount        int                 `json:"domain_count"`
	CIDRCount          int                 `json:"cidr_count"`
	EntryCount         int                 `json:"entry_count"`
	Installed          bool                `json:"installed"`
	InstalledRuleSetID string              `json:"installed_rule_set_id,omitempty"`
	UpdatedAt          time.Time           `json:"updated_at,omitempty"`
	LastFetchedAt      time.Time           `json:"last_fetched_at,omitempty"`
	SourceVersion      string              `json:"source_version,omitempty"`
	LastError          string              `json:"last_error,omitempty"`
	MigrationHint      string              `json:"migration_hint,omitempty"`
}

// SearchRoutingCatalog searches presets, installed RuleSets, and declarative GeoSite/GeoIP
// service groups by name, country, domain zone (.ru, .рф, .ir, .cn), service, or tag (R2).
func SearchRoutingCatalog(query string, installed []RuleSet) []CatalogEntry {
	if len(installed) == 0 {
		installed = BuiltinRuleSetTemplates()
	}
	rsByID := make(map[string]RuleSet, len(installed))
	rsByTag := make(map[string]RuleSet, len(installed))
	for _, rs := range installed {
		rsByID[strings.ToLower(strings.TrimSpace(rs.ID))] = rs
		for _, t := range rs.Tags {
			rsByTag[strings.ToLower(strings.TrimSpace(t))] = rs
		}
		if rs.TemplateKey != "" {
			rsByTag[strings.ToLower(strings.TrimSpace(rs.TemplateKey))] = rs
		}
	}

	var all []CatalogEntry

	// 1. Curated Throne-style routing presets.
	for _, p := range RoutingPresetCatalog() {
		var doms, cidrs, total int
		var lastFetch, updated time.Time
		var lastErr, migHint string
		for _, sid := range p.RuleSetIDs {
			if strings.EqualFold(sid, BuiltinRuleSetBypassLANID) {
				continue
			}
			if rs, ok := rsByID[strings.ToLower(sid)]; ok {
				doms += len(rs.Domains) + len(rs.Suffixes) + len(rs.Keywords)
				cidrs += len(rs.CIDRs)
				total += rs.EntryCount()
				if rs.LastFetchedAt.After(lastFetch) {
					lastFetch = rs.LastFetchedAt
				}
				if rs.UpdatedAt.After(updated) {
					updated = rs.UpdatedAt
				}
				if lastErr == "" && rs.LastError != "" {
					lastErr = rs.LastError
				}
				if migHint == "" && rs.MigrationHint != "" {
					migHint = rs.MigrationHint
				}
			}
		}
		deps := make([]CatalogDependency, 0, len(p.Dependencies))
		for _, depTag := range p.Dependencies {
			dep := CatalogDependency{
				Tag:      depTag,
				Kind:     classifyDependencyKind(depTag),
				Required: true,
			}
			if srs, ok := LookupThroneSRSIndex(depTag); ok {
				dep.URL = RedactRuleSetURL(srs.URL)
			}
			if !lastFetch.IsZero() {
				dep.Downloaded = true
			}
			deps = append(deps, dep)
		}
		all = append(all, CatalogEntry{
			ID:             p.ID,
			Kind:           "preset",
			NameEN:         p.NameEN,
			NameRU:         p.NameRU,
			DescriptionEN:  p.DescriptionEN,
			DescriptionRU:  p.DescriptionRU,
			Country:        p.Country,
			Zone:           countryZoneHint(p.Country),
			Tags:           slices.Clone(p.Tags),
			Source:         "throne_preset",
			DefaultAction:  presetMatchAction(p),
			CatchAllAction: p.DefaultRouteAction,
			Dependencies:   deps,
			DomainCount:    doms,
			CIDRCount:      cidrs,
			EntryCount:     total,
			Installed:      true,
			UpdatedAt:      updated,
			LastFetchedAt:  lastFetch,
			SourceVersion:  p.SourceVersion,
			LastError:      lastErr,
			MigrationHint:  migHint,
		})
	}

	// 2. Installed library RuleSets (built-in + custom).
	for _, rs := range installed {
		deps := make([]CatalogDependency, 0, len(rs.SourceParts))
		for _, part := range rs.SourceParts {
			deps = append(deps, CatalogDependency{
				Tag:        part.Tag,
				Kind:       classifyDependencyKind(part.Tag),
				URL:        RedactRuleSetURL(part.URL),
				Required:   part.Required,
				Downloaded: !rs.LastFetchedAt.IsZero(),
			})
		}
		all = append(all, CatalogEntry{
			ID:                 rs.ID,
			Kind:               "ruleset",
			NameEN:             rs.Name,
			NameRU:             rs.Name,
			DescriptionEN:      rs.Description,
			DescriptionRU:      rs.CoverageSummary("ru"),
			Country:            rs.Country,
			Zone:               countryZoneHint(rs.Country),
			Tags:               slices.Clone(rs.Tags),
			Source:             rs.Source,
			DefaultAction:      rs.DefaultAction,
			Dependencies:       deps,
			DomainCount:        len(rs.Domains) + len(rs.Suffixes) + len(rs.Keywords),
			CIDRCount:          len(rs.CIDRs),
			EntryCount:         rs.EntryCount(),
			Installed:          true,
			InstalledRuleSetID: rs.ID,
			UpdatedAt:          rs.UpdatedAt,
			LastFetchedAt:      rs.LastFetchedAt,
			SourceVersion:      rs.SourceVersion,
			LastError:          rs.LastError,
			MigrationHint:      rs.MigrationHint,
		})
	}

	// 3. Declarative GeoSite / GeoIP service & regional groups (downloadable on demand).
	for _, srs := range throneSRSDeclarativeIndex {
		installedID := ""
		var doms, cidrs, total int
		var lastFetch time.Time
		if existing, ok := rsByID["srs-"+strings.ToLower(srs.Tag)]; ok {
			installedID = existing.ID
			doms = len(existing.Domains) + len(existing.Suffixes) + len(existing.Keywords)
			cidrs = len(existing.CIDRs)
			total = existing.EntryCount()
			lastFetch = existing.LastFetchedAt
		}
		all = append(all, CatalogEntry{
			ID:            srs.Tag,
			Kind:          srs.Kind,
			NameEN:        srs.NameEN,
			NameRU:        srs.NameRU,
			DescriptionEN: "Downloadable " + strings.ToUpper(srs.Kind) + " group (" + srs.Tag + ")",
			DescriptionRU: "Загружаемая группа " + strings.ToUpper(srs.Kind) + " (" + srs.Tag + ")",
			Country:       srs.Country,
			Zone:          countryZoneHint(srs.Country),
			Service:       srs.Service,
			Tags:          slices.Clone(srs.Tags),
			Source:        RuleSetSourceRemote,
			DefaultAction: RouteActionProxy,
			Dependencies: []CatalogDependency{{
				Tag:        srs.Tag,
				Kind:       srs.Kind,
				URL:        RedactRuleSetURL(srs.URL),
				Required:   true,
				Downloaded: !lastFetch.IsZero(),
			}},
			DomainCount:        doms,
			CIDRCount:          cidrs,
			EntryCount:         total,
			Installed:          installedID != "",
			InstalledRuleSetID: installedID,
			LastFetchedAt:      lastFetch,
		})
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return all
	}
	tokens := strings.Fields(q)
	var filtered []CatalogEntry
	for _, entry := range all {
		if catalogEntryMatchesTokens(entry, tokens) {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

func catalogEntryMatchesTokens(e CatalogEntry, tokens []string) bool {
	var hay strings.Builder
	write := func(s string) {
		if s != "" {
			hay.WriteString(strings.ToLower(s))
			hay.WriteByte(' ')
		}
	}
	write(e.ID)
	write(e.Kind)
	write(e.NameEN)
	write(e.NameRU)
	write(e.DescriptionEN)
	write(e.DescriptionRU)
	write(e.Country)
	write(countryAliases(e.Country))
	write(e.Zone)
	write(e.Service)
	for _, t := range e.Tags {
		write(t)
	}
	for _, d := range e.Dependencies {
		write(d.Tag)
	}
	corpus := hay.String()
	for _, tok := range tokens {
		if !strings.Contains(corpus, tok) {
			return false
		}
	}
	return true
}

func classifyDependencyKind(tag string) string {
	low := strings.ToLower(strings.TrimSpace(tag))
	switch {
	case strings.HasPrefix(low, "geoip-"):
		return "geoip"
	case strings.HasPrefix(low, "geosite-"):
		return "geosite"
	default:
		return "direct_url"
	}
}

func countryZoneHint(country string) string {
	switch strings.ToUpper(strings.TrimSpace(country)) {
	case "RU":
		return ".ru .рф xn--p1ai"
	case "IR":
		return ".ir"
	case "CN":
		return ".cn"
	default:
		return ""
	}
}

func countryAliases(country string) string {
	switch strings.ToUpper(strings.TrimSpace(country)) {
	case "RU":
		return "russia рф россия ru .ru .рф"
	case "IR":
		return "iran иран ir .ir"
	case "CN":
		return "china китай кнр cn .cn"
	default:
		return ""
	}
}

func presetMatchAction(p RoutingPreset) string {
	if p.DefaultRouteAction == RouteActionDirect {
		return RouteActionProxy
	}
	return RouteActionDirect
}

// InstallCatalogGeoGroup materializes a declarative GeoSite/GeoIP service group tag
// (e.g. "geosite-youtube", "geoip-telegram") into the Store as a reusable remote RuleSet
// (disabled by default until attached to a profile) so users can search and add service
// groups without knowing any URLs or internal IDs (R2).
func (s *Store) InstallCatalogGeoGroup(tag, defaultAction string) (RuleSet, error) {
	entry, ok := LookupThroneSRSIndex(tag)
	if !ok {
		return RuleSet{}, ErrRuleSetNotFound
	}
	id := "srs-" + strings.ToLower(entry.Tag)
	if existing, err := s.GetRuleSet(id); err == nil {
		return existing, nil
	}
	act := normalizeDefaultRouteActionStr(defaultAction)
	if act == "" {
		act = RouteActionProxy
	}
	return s.UpsertRuleSet(RuleSet{
		ID:            id,
		Name:          entry.NameEN,
		Description:   "Geo group " + entry.Tag + " (download via HTTPS update)",
		Source:        RuleSetSourceRemote,
		BuiltIn:       false,
		Enabled:       false,
		DefaultAction: act,
		RemoteURL:     entry.URL,
		RemoteURLs:    []string{entry.URL},
		SourceParts: []RuleSetSourcePart{{
			Tag:      entry.Tag,
			URL:      entry.URL,
			Mirrors:  slices.Clone(entry.Mirrors),
			Required: true,
		}},
		Country:       entry.Country,
		Tags:          slices.Clone(entry.Tags),
		SourceLicense: entry.SourceLicense,
	})
}
