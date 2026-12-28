package profiles

import (
	"slices"
	"testing"
)

func TestMaterializeLegacyRuleSetIDsPreservesExistingLinksAndOrder(t *testing.T) {
	store, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, rs := range []RuleSet{
		{ID: "link-first", Name: "Link First", Source: RuleSetSourceManual, Enabled: true},
		{ID: "legacy-second", Name: "Legacy Second", Source: RuleSetSourceManual, Enabled: true},
		{ID: "link-third", Name: "Link Third", Source: RuleSetSourceManual, Enabled: true},
	} {
		if _, err := store.UpsertRuleSet(rs); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := store.AddServerFromLink(sampleLink("Mixed", "198.51.100.30:443", 0x33).String(), "Mixed", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := store.CreateProfile(ProfileSpec{
		Name:      "Mixed Links Profile",
		ServerIDs: []string{srv.ID},
		// Mixed legacy store: links exist, but another legacy ID is only in RuleSetIDs.
		RuleSetLinks: []ProfileRuleSetLink{
			{RuleSetID: "link-first", Enabled: true, Action: RouteActionDirect},
			{RuleSetID: "link-third", Enabled: false, Action: RouteActionBlock},
		},
		RuleSetIDs: []string{"link-first", "legacy-second", "link-third"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Toggling one legacy-only set must materialize all legacy IDs without dropping
	// existing links, metadata, disabled state, or legacy set state.
	if _, _, err := store.AttachRuleSetToProfile(prof.ID, "legacy-second", true); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetMeta(prof.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, l := range got.RuleSetLinks {
		ids = append(ids, l.RuleSetID)
	}
	if !slices.Equal(ids, []string{"link-first", "link-third", "legacy-second"}) {
		t.Fatalf("materialized links order = %v", ids)
	}
	byID := map[string]ProfileRuleSetLink{}
	for _, l := range got.RuleSetLinks {
		byID[l.RuleSetID] = l
	}
	if !byID["link-first"].Enabled || byID["link-first"].Action != RouteActionDirect {
		t.Fatalf("existing link metadata lost: %+v", byID["link-first"])
	}
	if byID["link-third"].Enabled || byID["link-third"].Action != RouteActionBlock {
		t.Fatalf("disabled existing link changed: %+v", byID["link-third"])
	}
	if !byID["legacy-second"].Enabled {
		t.Fatalf("legacy-only set not materialized enabled: %+v", byID["legacy-second"])
	}
}

func TestMaterializeLegacyRuleSetIDsKeepsDisabledAndSkipsDeleted(t *testing.T) {
	prof := &ProfileMeta{
		RuleSetIDs: []string{"live", "off", "global-off", "deleted-set"},
		// Existing link metadata/disabled state must survive materialization.
		RuleSetLinks: []ProfileRuleSetLink{
			{RuleSetID: "existing-disabled", Enabled: false, Action: RouteActionBlock},
		},
	}
	allSets := []RuleSet{
		{ID: "live", Enabled: true},
		{ID: "off", Enabled: false},
		{ID: "global-off", Enabled: true, GloballyDisabled: true},
		{ID: "existing-disabled", Enabled: true},
	}
	materializeProfileRuleSetLinks(prof, allSets)

	byID := map[string]ProfileRuleSetLink{}
	for _, l := range prof.RuleSetLinks {
		byID[l.RuleSetID] = l
	}
	if _, ok := byID["deleted-set"]; ok {
		t.Fatalf("deleted RuleSet was restored from legacy IDs: %+v", prof.RuleSetLinks)
	}
	if l := byID["live"]; !l.Enabled {
		t.Fatalf("enabled live set not materialized enabled: %+v", l)
	}
	if l := byID["off"]; l.Enabled {
		t.Fatalf("disabled RuleSet was materialized enabled: %+v", l)
	}
	if l := byID["global-off"]; l.Enabled {
		t.Fatalf("globally disabled RuleSet was materialized enabled: %+v", l)
	}
	if l := byID["existing-disabled"]; l.Enabled || l.Action != RouteActionBlock {
		t.Fatalf("existing disabled link changed: %+v", l)
	}
}

func TestDeletedRuleSetNotRestoredByLaterLinkEdit(t *testing.T) {
	store, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, rs := range []RuleSet{
		{ID: "kept-set", Name: "Kept", Source: RuleSetSourceManual, Enabled: true},
		{ID: "removed-set", Name: "Removed", Source: RuleSetSourceManual, Enabled: true},
	} {
		if _, err := store.UpsertRuleSet(rs); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := store.AddServerFromLink(sampleLink("Del", "198.51.100.31:443", 0x34).String(), "Del", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := store.CreateProfile(ProfileSpec{
		Name:       "Delete Restore Profile",
		ServerIDs:  []string{srv.ID},
		RuleSetIDs: []string{"kept-set", "removed-set"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteRuleSet("removed-set", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetProfileRuleSetLink(prof.ID, ProfileRuleSetLink{RuleSetID: "kept-set", Enabled: true, Action: RouteActionDirect}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetMeta(prof.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range got.RuleSetLinks {
		if l.RuleSetID == "removed-set" {
			t.Fatalf("deleted RuleSet restored into links: %+v", got.RuleSetLinks)
		}
	}
	for _, id := range got.RuleSetIDs {
		if id == "removed-set" {
			t.Fatalf("deleted RuleSet restored into legacy IDs: %+v", got.RuleSetIDs)
		}
	}
	if len(got.RuleSetLinks) != 1 || got.RuleSetLinks[0].RuleSetID != "kept-set" || !got.RuleSetLinks[0].Enabled {
		t.Fatalf("unexpected links after edit: %+v", got.RuleSetLinks)
	}
}
