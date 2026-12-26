package profiles

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
)

func TestEnsureLibraryLosslessMigrationAndDeduplication(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	amsterdam := sampleLink("Amsterdam", "198.51.100.10:443", 0x11)
	warsaw := sampleLink("Warsaw", "198.51.100.20:443", 0x22)
	helsinki := sampleLink("Helsinki", "198.51.100.30:443", 0x33)

	// Legacy profile 1: JSON with auth, pins, rotation, custom balance.
	homeJSON := `{
		"socks5": "127.0.0.1:1085",
		"http": "127.0.0.1:8085",
		"socks5_auth": {"username": "bob", "password": "legacy-secret-password"},
		"links": ["` + warsaw.String() + `", "` + amsterdam.String() + `"],
		"balance": {"mode": "single", "active": 1, "failover": false, "pin": {"twitch.tv": "Amsterdam"}},
		"block_quic": false,
		"disable_udp": true,
		"idle_reap_sec": 45,
		"idle_junk_sec": 15,
		"rotation": {"bytes": 2097152, "sec": 300, "streams": 16, "hold_ms": 10, "grace_sec": 5}
	}`
	mHome, err := store.ImportAndSave([]byte(homeJSON), ImportOptions{Name: "Home"}, ModeDefaults{DefaultMode: "tun"})
	if err != nil {
		t.Fatalf("ImportAndSave Home: %v", err)
	}

	// Legacy profile 2: shares identical Amsterdam server + Helsinki.
	streamsMulti := amsterdam.String() + "\n" + helsinki.String()
	mStreams, err := store.ImportAndSave([]byte(streamsMulti), ImportOptions{Name: "Streams"}, ModeDefaults{DefaultMode: "local"})
	if err != nil {
		t.Fatalf("ImportAndSave Streams: %v", err)
	}

	if err := store.EnsureLibrary(); err != nil {
		t.Fatalf("EnsureLibrary: %v", err)
	}
	// Idempotent second call.
	if err := store.EnsureLibrary(); err != nil {
		t.Fatalf("second EnsureLibrary: %v", err)
	}

	// Amsterdam appeared in both profiles with same SubscriptionID ("") -> stored ONCE (total 3 servers).
	servers := store.ListServers()
	if len(servers) != 3 {
		t.Fatalf("ListServers() len = %d, want 3 (deduplicated Amsterdam)", len(servers))
	}

	// Reopen store from disk and verify lossless Load() on both profiles.
	reopened, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}

	loadedHome, err := reopened.Load(mHome.ID)
	if err != nil {
		t.Fatalf("Load Home after migration: %v", err)
	}
	if loadedHome.Meta.ID != mHome.ID || loadedHome.Meta.Name != "Home" || !loadedHome.Meta.CreatedAt.Equal(mHome.CreatedAt) {
		t.Fatalf("Home metadata changed unexpectedly: %+v", loadedHome.Meta)
	}
	if len(loadedHome.Meta.ServerIDs) != 2 || loadedHome.Servers[0].Name != "Warsaw" || loadedHome.Servers[1].Name != "Amsterdam" {
		t.Fatalf("Home server order mismatch: %+v", loadedHome.Servers)
	}
	if loadedHome.Config.SOCKS5 != "127.0.0.1:1085" || loadedHome.Config.HTTP != "127.0.0.1:8085" {
		t.Fatalf("Home listeners mismatch: socks5=%q http=%q", loadedHome.Config.SOCKS5, loadedHome.Config.HTTP)
	}
	if loadedHome.Config.SOCKS5Auth == nil || loadedHome.Config.SOCKS5Auth.Username != "bob" || loadedHome.Config.SOCKS5Auth.Password != "legacy-secret-password" {
		t.Fatalf("Home auth lost: %+v", loadedHome.Config.SOCKS5Auth)
	}
	if loadedHome.Config.Balance.Mode != "single" || loadedHome.Config.Balance.FailoverOn() || loadedHome.Config.QUICBlocked() || !loadedHome.Config.DisableUDP {
		t.Fatalf("Home balance/flags lost: %+v", loadedHome.Config)
	}
	if loadedHome.Config.Rotation.Bytes != 2097152 || loadedHome.Config.IdleReapSec != 45 {
		t.Fatalf("Home rotation/idle lost: %+v", loadedHome.Config)
	}
	if len(loadedHome.Meta.RoutingRules) != 1 || loadedHome.Meta.RoutingRules[0].Value != "twitch.tv" ||
		loadedHome.Meta.RoutingRules[0].ServerName != "Amsterdam" || !loadedHome.Meta.RoutingRules[0].Strict ||
		loadedHome.Meta.RoutingRules[0].ServerID == "" {
		t.Fatalf("Home pin rule not migrated to strict RoutingRules with ServerID: %+v", loadedHome.Meta.RoutingRules)
	}
	if len(loadedHome.Config.Balance.Pin) != 0 {
		t.Fatalf("Home domain RoutingRules must not be synthesized into legacy Balance.Pin (F01): %+v", loadedHome.Config.Balance.Pin)
	}

	// Editing shared Amsterdam server updates BOTH Home and Streams automatically!
	var amsID string
	for _, srv := range reopened.ListServers() {
		if srv.Name == "Amsterdam" {
			amsID = srv.ID
			break
		}
	}
	if amsID == "" {
		t.Fatal("Amsterdam not found in library")
	}
	impact := reopened.InspectServerImpact(amsID)
	if len(impact.Profiles) != 2 {
		t.Fatalf("Amsterdam impact profiles = %d, want 2", len(impact.Profiles))
	}

	amsRotated := sampleLink("Netherlands NL1", "203.0.113.99:8443", 0x11)
	if _, err := reopened.UpdateServer(amsID, amsRotated.String(), "Netherlands NL1", []string{"eu", "streaming"}); err != nil {
		t.Fatalf("UpdateServer: %v", err)
	}

	homeAfter, err := reopened.Load(mHome.ID)
	if err != nil {
		t.Fatalf("Load Home after UpdateServer: %v", err)
	}
	if homeAfter.Servers[1].Name != "Netherlands NL1" || homeAfter.Servers[1].Server != "203.0.113.99:8443" {
		t.Fatalf("Home did not pick up shared server edit: %+v", homeAfter.Servers[1])
	}
	if homeAfter.Meta.RoutingRules[0].ServerName != "Netherlands NL1" || homeAfter.Meta.RoutingRules[0].ServerID != amsID || len(homeAfter.Config.Balance.Pin) != 0 {
		t.Fatalf("Home routing rule did not update server name cleanly: rules=%+v pin=%+v", homeAfter.Meta.RoutingRules, homeAfter.Config.Balance.Pin)
	}

	streamsAfter, err := reopened.Load(mStreams.ID)
	if err != nil {
		t.Fatalf("Load Streams after UpdateServer: %v", err)
	}
	if streamsAfter.Servers[0].Name != "Netherlands NL1" || streamsAfter.Servers[0].Server != "203.0.113.99:8443" {
		t.Fatalf("Streams did not pick up shared server edit: %+v", streamsAfter.Servers[0])
	}
}

func TestImportBundleModesPreviewDuplicatesAndLineErrors(t *testing.T) {
	store, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	canaryID := "feedfacecafebeef"
	canaryPSK := "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff"
	canarySec := "ffeeddccbbaa00998877665544332211ffeeddccbbaa00998877665544332211"
	uid, _ := hex.DecodeString(canaryID)
	psk, _ := hex.DecodeString(canaryPSK)
	sec, _ := hex.DecodeString(canarySec)

	l1 := config.Link{
		Name:          "Alpha",
		Server:        "198.51.100.1:443",
		Epoch:         "2026-12",
		UserID:        [8]byte(uid),
		PSK:           [32]byte(psk),
		DialectSecret: [32]byte(sec),
	}
	l2 := sampleLink("Beta", "198.51.100.2:443", 0x42)
	l3 := sampleLink("Gamma", "198.51.100.3:443", 0x43)

	// 1. Single link: default creates 1 server + 1 "single" profile.
	res1, err := store.ImportBundle([]byte(l1.String()), BundleImportOptions{})
	if err != nil {
		t.Fatalf("single-link default import: %v", err)
	}
	if len(res1.AddedServers) != 1 || len(res1.CreatedProfiles) != 1 || res1.PrimaryProfileID == "" {
		t.Fatalf("unexpected single-link result: %+v", res1)
	}
	if res1.CreatedProfiles[0].EffectiveBalanceMode() != "single" {
		t.Fatalf("single-link balance = %q, want single", res1.CreatedProfiles[0].EffectiveBalanceMode())
	}

	// 2. Single link with library_only: adds server to library without creating a profile.
	resLib, err := store.ImportBundle([]byte(l2.String()), BundleImportOptions{Mode: ImportModeLibraryOnly})
	if err != nil {
		t.Fatalf("library-only import: %v", err)
	}
	if len(resLib.AddedServers) != 1 || len(resLib.CreatedProfiles) != 0 || len(store.List()) != 1 {
		t.Fatalf("library-only created unexpected profile: %+v", resLib)
	}

	// 3. Preview multi-line input containing duplicate l1, invalid line 4 with canary secrets, and new l3 on line 5.
	badCanaryLine := strings.Replace(l1.String(), "epoch=2026-12", "epoch=", 1)
	multiWithErr := strings.Join([]string{
		"# comment on line 1",
		l1.String(),
		"",
		badCanaryLine,
		l3.String(),
	}, "\n")

	prev := store.PreviewImport([]byte(multiWithErr), BundleImportOptions{})
	if prev.Valid || !prev.PartialValid {
		t.Fatalf("expected Valid=false PartialValid=true, got %+v", prev)
	}
	if len(prev.Errors) != 1 || prev.Errors[0].Line != 4 {
		t.Fatalf("expected error on line 4, got %+v", prev.Errors)
	}
	for _, secret := range []string{canaryID, canaryPSK, canarySec, badCanaryLine} {
		if strings.Contains(prev.Errors[0].Message, secret) {
			t.Fatalf("SECRET LEAK in preview error: %q in %q", secret, prev.Errors[0].Message)
		}
	}
	if prev.DuplicateCount != 1 || prev.Servers[0].DuplicateOfServerID != res1.AddedServers[0].ID {
		t.Fatalf("expected l1 detected as library duplicate: %+v", prev.Servers)
	}

	// Partial import without explicit AllowPartial must be rejected!
	if _, err := store.ImportBundle([]byte(multiWithErr), BundleImportOptions{Mode: ImportModeCombinedProfile}); !errors.Is(err, ErrPartialImportNeedsAck) {
		t.Fatalf("expected ErrPartialImportNeedsAck, got %v", err)
	}

	// Explicit AllowPartial succeeds, reusing l1 without duplicating it in library and adding l3.
	resPartial, err := store.ImportBundle([]byte(multiWithErr), BundleImportOptions{
		ProfileName:  "Combined Partial",
		Mode:         ImportModeCombinedProfile,
		AllowPartial: true,
	})
	if err != nil {
		t.Fatalf("ImportBundle AllowPartial: %v", err)
	}
	if len(resPartial.AddedServers) != 1 || len(resPartial.ReusedServers) != 1 || len(store.ListServers()) != 3 {
		t.Fatalf("expected 3 total library servers (no duplicate), got servers=%d res=%+v", len(store.ListServers()), resPartial)
	}

	// 4. Multi-link per-server mode creates 1 profile per server.
	l4 := sampleLink("Delta", "198.51.100.4:443", 0x44)
	l5 := sampleLink("Epsilon", "198.51.100.5:443", 0x45)
	resPerSrv, err := store.ImportBundle([]byte(l4.String()+"\n"+l5.String()), BundleImportOptions{
		Mode: ImportModeProfilePerServer,
	})
	if err != nil {
		t.Fatalf("ImportModeProfilePerServer: %v", err)
	}
	if len(resPerSrv.CreatedProfiles) != 2 || resPerSrv.CreatedProfiles[0].Name != "Delta" || resPerSrv.CreatedProfiles[1].Name != "Epsilon" {
		t.Fatalf("per-server profiles mismatch: %+v", resPerSrv.CreatedProfiles)
	}
}

func TestDeleteServerActiveProfileGuardReplacementAndRuleSetLifecycle(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	s1, err := store.AddServerFromLink(sampleLink("Primary", "198.51.100.10:443", 0x01).String(), "Primary", "", []string{"main"})
	if err != nil {
		t.Fatalf("AddServer s1: %v", err)
	}
	s2, err := store.AddServerFromLink(sampleLink("Backup", "198.51.100.11:443", 0x02).String(), "Backup", "", nil)
	if err != nil {
		t.Fatalf("AddServer s2: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	probed, err := store.RecordServerProbe(s1.ID, true, 24, now)
	if err != nil || probed.LastLatencyMs != 24 || probed.LastProbeOK == nil || !*probed.LastProbeOK {
		t.Fatalf("RecordServerProbe mismatch: %+v err=%v", probed, err)
	}

	dupSrv, err := store.DuplicateServer(s1.ID, "Primary Clone")
	if err != nil || dupSrv.ID == s1.ID || dupSrv.Name != "Primary Clone" {
		t.Fatalf("DuplicateServer mismatch: %+v err=%v", dupSrv, err)
	}

	// Parse & create a custom RuleSet.
	entries, lineErrs := ParseRuleSetLines("twitch.tv\n# comment\n192.168.0.0/16\nexact:api.example.org\nkeyword:video\nbad//domain")
	if len(lineErrs) != 1 || lineErrs[0].Line != 6 {
		t.Fatalf("expected 1 error on line 6, got %+v", lineErrs)
	}
	if entries.EntryCount() != 4 {
		t.Fatalf("EntryCount = %d, want 4", entries.EntryCount())
	}

	customRS, err := store.UpsertRuleSet(RuleSet{
		Name:          "Streaming Set",
		Source:        RuleSetSourceManual,
		Enabled:       true,
		DefaultAction: RouteActionProxy,
		Domains:       entries.Domains,
		Suffixes:      entries.Suffixes,
		Keywords:      entries.Keywords,
		CIDRs:         entries.CIDRs,
	})
	if err != nil {
		t.Fatalf("UpsertRuleSet: %v", err)
	}
	roundTripEntries, rtErrs := ParseRuleSetLines(customRS.FormatLines())
	if len(rtErrs) != 0 || roundTripEntries.EntryCount() != 4 {
		t.Fatalf("FormatLines round-trip mismatch: entries=%+v errs=%+v", roundTripEntries, rtErrs)
	}

	// Create active single-server profile referencing s1 and customRS + built-in Bypass LAN.
	activeProf, err := store.CreateProfile(ProfileSpec{
		Name:        "Active Single",
		ServerIDs:   []string{s1.ID},
		BalanceMode: "single",
		RuleSetIDs:  []string{BuiltinRuleSetBypassLANID},
		RoutingRules: []RouteRule{
			{
				Enabled:   true,
				MatchType: RouteMatchRuleSet,
				Value:     customRS.ID,
				Action:    RouteActionServer,
				ServerID:  s1.ID,
				Strict:    true,
			},
			{
				Enabled:   true,
				MatchType: RouteMatchCIDR,
				Value:     "10.0.0.0/8",
				Action:    RouteActionDirect,
			},
		},
		AppSplit: AppSplitConfig{
			Mode: AppSplitExclude,
			Apps: []string{"org.example.browser"},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	// Guard 1: Deleting s1 without replacement/unlink returns ErrServerInUse.
	if err := store.DeleteServer(s1.ID, DeleteServerOptions{ActiveProfileID: activeProf.ID}); !errors.Is(err, ErrServerInUse) {
		t.Fatalf("expected ErrServerInUse, got %v", err)
	}
	// Guard 2: Deleting last server of active profile even with UnlinkFromProfiles=true returns ErrLastServerOfActiveProfile!
	if err := store.DeleteServer(s1.ID, DeleteServerOptions{
		ActiveProfileID:    activeProf.ID,
		UnlinkFromProfiles: true,
	}); !errors.Is(err, ErrLastServerOfActiveProfile) {
		t.Fatalf("expected ErrLastServerOfActiveProfile, got %v", err)
	}

	// Guard 3: Deleting s1 WITH ReplacementServerID=s2.ID succeeds and updates both ServerIDs and RoutingRules!
	if err := store.DeleteServer(s1.ID, DeleteServerOptions{
		ActiveProfileID:     activeProf.ID,
		ReplacementServerID: s2.ID,
	}); err != nil {
		t.Fatalf("DeleteServer with replacement failed: %v", err)
	}

	reloadedProf, err := store.GetMeta(activeProf.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if len(reloadedProf.ServerIDs) != 1 || reloadedProf.ServerIDs[0] != s2.ID {
		t.Fatalf("expected ServerIDs replaced with s2, got %+v", reloadedProf.ServerIDs)
	}
	if reloadedProf.RoutingRules[0].ServerID != s2.ID || reloadedProf.RoutingRules[0].ServerName != "Backup" {
		t.Fatalf("expected rule target replaced with Backup, got %+v", reloadedProf.RoutingRules[0])
	}

	// RuleSet impact & delete guard.
	rsImpact := store.InspectRuleSetImpact(customRS.ID)
	if len(rsImpact.Profiles) != 1 || rsImpact.Profiles[0].ProfileID != activeProf.ID {
		t.Fatalf("InspectRuleSetImpact mismatch: %+v", rsImpact)
	}
	if err := store.DeleteRuleSet(customRS.ID, false); !errors.Is(err, ErrRuleSetInUse) {
		t.Fatalf("expected ErrRuleSetInUse, got %v", err)
	}
	if err := store.DeleteRuleSet(customRS.ID, true); err != nil {
		t.Fatalf("DeleteRuleSet with unlink failed: %v", err)
	}
	afterRSDel, _ := store.GetMeta(activeProf.ID)
	if len(afterRSDel.RoutingRules) != 1 || afterRSDel.RoutingRules[0].MatchType != RouteMatchCIDR {
		t.Fatalf("expected rule_set rule unlinked cleanly, remaining: %+v", afterRSDel.RoutingRules)
	}

	// Verify no secrets leaked in profiles.json on disk.
	rawIndex, err := os.ReadFile(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatalf("read profiles.json: %v", err)
	}
	if bytes.Contains(rawIndex, []byte("protom://")) {
		t.Fatalf("protom:// leaked into profiles.json")
	}
}
