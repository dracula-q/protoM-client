package platform

import "strings"

// PerAppSplitCapability reports honest OS-level support and technical feasibility
// for per-application VPN split tunneling on the current platform (F05).
//
// UI layers MUST consult PerAppSplitSupport() before showing per-app split-tunneling
// tabs or toggles so desktop users are never shown dead/fake controls when the
// underlying Layer-3 TUN data plane cannot enforce race-free per-process routing.
type PerAppSplitCapability struct {
	Supported           bool   `json:"supported"`
	Platform            string `json:"platform"`
	Mechanism           string `json:"mechanism"`
	CgroupV2            bool   `json:"cgroup_v2,omitempty"`
	BPFFS               bool   `json:"bpffs,omitempty"`
	RequiredComponentEN string `json:"required_component_en,omitempty"`
	RequiredComponentRU string `json:"required_component_ru,omitempty"`
	AlternativesEN      string `json:"alternatives_en,omitempty"`
	AlternativesRU      string `json:"alternatives_ru,omitempty"`
	SummaryEN           string `json:"summary_en"`
	SummaryRU           string `json:"summary_ru"`
	Detail              string `json:"detail"`
	DetailRU            string `json:"detail_ru,omitempty"`
}

// SummaryForLang returns the localized summary string ("ru" vs default English).
func (c PerAppSplitCapability) SummaryForLang(lang string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "ru") && c.SummaryRU != "" {
		return c.SummaryRU
	}
	return c.SummaryEN
}

// DetailForLang returns the localized technical explanation ("ru" vs default English).
func (c PerAppSplitCapability) DetailForLang(lang string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "ru") && c.DetailRU != "" {
		return c.DetailRU
	}
	return c.Detail
}

// PerAppSplitSupport probes and returns the current platform's honest per-app
// split-tunneling capability.
func PerAppSplitSupport() PerAppSplitCapability {
	return probePerAppSplitSupport()
}
