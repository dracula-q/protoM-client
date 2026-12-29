package gui

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
	config "github.com/dracula-q/protoM/apis/profile"
)

// Compile-time checks that LiveBackend implements DesktopBackendExt, RoutingBackendExt, and RoutingV2BackendExt.
var (
	_ DesktopBackendExt   = (*LiveBackend)(nil)
	_ RoutingBackendExt   = (*LiveBackend)(nil)
	_ RoutingV2BackendExt = (*LiveBackend)(nil)
)

func (b *LiveBackend) Connections() []core.ConnectionRecord {
	return b.engine.Connections()
}

func (b *LiveBackend) ListServers() []profiles.ServerMeta {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return nil
	}
	_ = st.EnsureLibrary()
	return st.ListServers()
}

func (b *LiveBackend) UpdateServerName(id, newName string) error {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.ErrServerNotFound
	}
	_, err := st.UpdateServer(id, "", newName, nil)
	if err == nil {
		b.mu.Lock()
		b.warmProfileCacheLocked()
		b.mu.Unlock()
	}
	return err
}

func (b *LiveBackend) DuplicateServer(id, newName string) error {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.ErrServerNotFound
	}
	_, err := st.DuplicateServer(id, newName)
	return err
}

func (b *LiveBackend) DeleteServer(id string, opts profiles.DeleteServerOptions) error {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.ErrServerNotFound
	}
	err := st.DeleteServer(id, opts)
	if err == nil {
		b.mu.Lock()
		b.warmProfileCacheLocked()
		b.mu.Unlock()
	}
	return err
}

func (b *LiveBackend) InspectServerImpact(id string) profiles.ServerImpact {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.ServerImpact{ServerID: id}
	}
	return st.InspectServerImpact(id)
}

func (b *LiveBackend) ProbeServerByID(ctx context.Context, serverID string) error {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.ErrServerNotFound
	}
	loaded, err := st.LoadServer(serverID)
	if err != nil {
		return err
	}
	cfg := &config.Client{
		SOCKS5: profiles.DefaultSOCKS5Listen,
		Links:  []string{loaded.RawLink},
	}
	res, err := b.engine.Probe(ctx, cfg, 0, core.SocketHooks{})
	now := time.Now().UTC()
	if err != nil {
		_, _ = st.RecordServerProbe(serverID, false, 0, now)
		return err
	}
	_, _ = st.RecordServerProbe(serverID, res.Reachable, res.LatencyMs, now)
	b.notifyAsyncUpdate()
	return nil
}

func (b *LiveBackend) CreateProfile(spec profiles.ProfileSpec) (ProfileSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.ErrProfileNotFound
	}
	meta, err := b.store.CreateProfile(spec)
	if err != nil {
		return ProfileSummary{}, err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return b.toSummaryLocked(meta), nil
}

func (b *LiveBackend) SaveProfile(id string, spec profiles.ProfileSpec) error {
	return b.SaveProfileVersioned(id, 0, spec)
}

// SaveProfileVersioned validates and saves a profile edit losslessly (F02),
// preserving untouched transport/routing/proxy/subscription fields and checking
// expectedVer under the exclusive store lock to prevent clobbering concurrent edits.
func (b *LiveBackend) SaveProfileVersioned(id string, expectedVer uint64, spec profiles.ProfileSpec) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return profiles.ErrProfileNotFound
	}
	if expectedVer != 0 && spec.ExpectedRevision == 0 {
		spec.ExpectedRevision = expectedVer
	}
	if spec.SOCKS5Auth == nil && !spec.ClearSOCKS5Auth {
		spec.KeepExistingAuth = true
	}
	meta, err := b.store.SaveProfile(id, spec)
	if err != nil {
		return err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return nil
}

func (b *LiveBackend) DuplicateProfile(id string) (ProfileSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.ErrProfileNotFound
	}
	meta, err := b.store.DuplicateProfile(id, "")
	if err != nil {
		return ProfileSummary{}, err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return b.toSummaryLocked(meta), nil
}

func (b *LiveBackend) SaveProfileRoutes(id string, rules []profiles.RouteRule) error {
	return b.SaveProfileRoutesVersioned(id, 0, rules)
}

// SaveProfileRoutesVersioned updates only the profile's RoutingRules losslessly
// (including clearing the last rule when len(rules) == 0) with optimistic
// revision checking under the exclusive store lock (F02).
func (b *LiveBackend) SaveProfileRoutesVersioned(id string, expectedVer uint64, rules []profiles.RouteRule) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return profiles.ErrProfileNotFound
	}
	cleanRules := make([]profiles.RouteRule, len(rules))
	copy(cleanRules, rules)
	patch := profiles.ProfilePatch{
		ExpectedRevision: expectedVer,
		RoutingRules:     &cleanRules,
	}
	meta, err := b.store.PatchProfile(id, patch)
	if err != nil {
		return err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return nil
}

func (b *LiveBackend) ListRuleSets() []profiles.RuleSet {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.BuiltinRuleSetTemplates()
	}
	return st.ListRuleSets()
}

func (b *LiveBackend) UpsertRuleSet(rs profiles.RuleSet) (profiles.RuleSet, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return rs, profiles.ErrRuleSetNotFound
	}
	return st.UpsertRuleSet(rs)
}

func (b *LiveBackend) InspectRuleSetImpact(id string) profiles.RuleSetImpact {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.RuleSetImpact{RuleSetID: id}
	}
	return st.InspectRuleSetImpact(id)
}

func (b *LiveBackend) PreviewImport(raw []byte, allowExternal bool) profiles.ImportPreview {
	prev, err := b.PreviewImportContext(context.Background(), raw, allowExternal)
	if err != nil {
		return profiles.PreviewImportSyntax(raw, profiles.BundleImportOptions{AllowExternalListen: allowExternal})
	}
	return prev
}

// PreviewImportContext performs duplicate-aware import preview against the store
// using cached non-secret fingerprints without holding b.mu across disk/secret I/O (U2).
func (b *LiveBackend) PreviewImportContext(ctx context.Context, raw []byte, allowExternal bool) (profiles.ImportPreview, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	opts := profiles.BundleImportOptions{AllowExternalListen: allowExternal}
	if st != nil {
		return st.PreviewImportContext(ctx, raw, opts)
	}
	if ctx != nil && ctx.Err() != nil {
		return profiles.ImportPreview{}, ctx.Err()
	}
	return profiles.PreviewImportSyntax(raw, opts), nil
}

func (b *LiveBackend) ImportBundle(raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error) {
	return b.ImportBundleContext(context.Background(), raw, opts, forceMemory)
}

// ImportBundleContext persists an imported server/profile bundle without holding
// b.mu across slow secret-store/disk writes and only warms cache entries for
// newly created profiles instead of decrypting the entire library (U2).
func (b *LiveBackend) ImportBundleContext(ctx context.Context, raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return profiles.BundleImportResult{}, err
	}

	b.mu.Lock()
	st := b.store
	if st == nil {
		if b.secureUnavailable && !forceMemory {
			b.mu.Unlock()
			return profiles.BundleImportResult{}, ErrStorageUnavailablePrompt
		}
		memStore, err := profiles.OpenStore(profiles.StoreOptions{
			Dir:               "",
			Backend:           profiles.NewMemorySecretBackend(),
			MemoryOnly:        true,
			AllowInMemoryOnly: true,
		})
		if err != nil {
			b.mu.Unlock()
			return profiles.BundleImportResult{}, err
		}
		b.store = memStore
		b.ensureSchedulerLocked()
		st = memStore
	}
	b.mu.Unlock()

	res, err := st.ImportBundleContext(ctx, raw, opts)
	if err != nil {
		if errors.Is(err, profiles.ErrSecretStoreUnavailable) && !st.InMemoryOnly() {
			b.mu.Lock()
			b.secureUnavailable = true
			if !forceMemory {
				b.mu.Unlock()
				return profiles.BundleImportResult{}, ErrStorageUnavailablePrompt
			}
			b.mu.Unlock()

			memStore, merr := profiles.OpenStore(profiles.StoreOptions{
				Dir:               "",
				Backend:           profiles.NewMemorySecretBackend(),
				MemoryOnly:        true,
				AllowInMemoryOnly: true,
			})
			if merr != nil {
				return profiles.BundleImportResult{}, merr
			}
			res, err = memStore.ImportBundleContext(ctx, raw, opts)
			if err != nil {
				return profiles.BundleImportResult{}, err
			}
			b.mu.Lock()
			b.replaceProfileStoreLocked(memStore)
			st = memStore
			b.mu.Unlock()
		} else {
			return profiles.BundleImportResult{}, err
		}
	}

	// Warm config cache ONLY for newly created/modified profiles (outside b.mu during Load).
	for _, created := range res.CreatedProfiles {
		if ctx.Err() != nil {
			break
		}
		if loaded, lerr := st.Load(created.ID); lerr == nil {
			b.mu.Lock()
			b.cacheConfigLocked(created.ID, loaded.Config)
			b.mu.Unlock()
		}
	}
	return res, nil
}

func (b *LiveBackend) OpenProfileFile(ctx context.Context, title string) ([]byte, string, error) {
	return platform.OpenProfileFileDialog(ctx, platform.FileDialogOptions{
		Title: title,
		Filters: []platform.FileFilter{
			{Name: "protoM Profiles", Patterns: []string{"*.json", "*.txt", "*.conf"}},
		},
	})
}

// SaveProfileRoutingConfig atomically updates RoutingRules and DefaultRouteAction
// with optimistic revision checking under the exclusive store lock.
func (b *LiveBackend) SaveProfileRoutingConfig(id string, expectedVer uint64, rules []profiles.RouteRule, defaultAction string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return profiles.ErrProfileNotFound
	}
	cleanRules := make([]profiles.RouteRule, len(rules))
	copy(cleanRules, rules)
	defAct := defaultAction
	patch := profiles.ProfilePatch{
		ExpectedRevision:   expectedVer,
		RoutingRules:       &cleanRules,
		DefaultRouteAction: &defAct,
	}
	meta, err := b.store.PatchProfile(id, patch)
	if err != nil {
		return err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return nil
}

// SaveProfileAppSplit atomically updates only the profile's per-app split config
// with optimistic revision checking under the exclusive store lock.
func (b *LiveBackend) SaveProfileAppSplit(id string, expectedVer uint64, appSplit profiles.AppSplitConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return profiles.ErrProfileNotFound
	}
	cp := appSplit.Clone()
	patch := profiles.ProfilePatch{
		ExpectedRevision: expectedVer,
		AppSplit:         &cp,
	}
	meta, err := b.store.PatchProfile(id, patch)
	if err != nil {
		return err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return nil
}

// ApplyRoutingPreset applies a built-in Throne-style routing preset to profileID,
// updating DefaultRouteAction and RuleSetIDs while preserving personal rules.
func (b *LiveBackend) ApplyRoutingPreset(profileID, presetID string) (ProfileSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.ErrProfileNotFound
	}
	meta, err := b.store.ApplyRoutingPreset(profileID, presetID)
	if err != nil {
		return ProfileSummary{}, err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return b.toSummaryLocked(meta), nil
}

// AttachRuleSetToProfile attaches (and enables) or detaches ruleSetID on profileID.
func (b *LiveBackend) AttachRuleSetToProfile(profileID, ruleSetID string, attach bool) (ProfileSummary, profiles.RuleSet, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.RuleSet{}, profiles.ErrProfileNotFound
	}
	meta, rs, err := b.store.AttachRuleSetToProfile(profileID, ruleSetID, attach)
	if err != nil {
		return ProfileSummary{}, profiles.RuleSet{}, err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return b.toSummaryLocked(meta), rs, nil
}

// SetRuleSetEnabled atomically toggles Enabled on ruleSetID.
func (b *LiveBackend) SetRuleSetEnabled(ruleSetID string, enabled bool) (profiles.RuleSet, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.RuleSet{}, profiles.ErrRuleSetNotFound
	}
	return st.SetRuleSetEnabled(ruleSetID, enabled)
}

func (b *LiveBackend) OpenRuleSetFile(ctx context.Context, title string) ([]byte, string, error) {
	return platform.OpenProfileFileDialog(ctx, platform.FileDialogOptions{
		Title: title,
		Filters: []platform.FileFilter{
			{Name: "Rule Sets (.txt, .lst, .json, .srs)", Patterns: []string{"*.txt", "*.lst", "*.json", "*.srs"}},
		},
	})
}

func (b *LiveBackend) ListInstalledDesktopApps() []platform.DesktopAppInfo {
	return platform.ListInstalledDesktopApps()
}

func (b *LiveBackend) PerAppSupport() platform.PerAppSplitCapability {
	return platform.PerAppSplitSupport()
}

func resolveDesktopSocketProcess(network string, src, dst netip.AddrPort) (string, bool) {
	info, ok := platform.ResolveSocketProcess(network, src, dst)
	if !ok {
		return "", false
	}
	if info.Path != "" {
		return info.Path, true
	}
	if info.Name != "" {
		return info.Name, true
	}
	return "", false
}

func routerNeedsDirectBypass(r *core.Router) bool {
	if r == nil || !r.Active() {
		return false
	}
	cfg := r.Config()
	if cfg.DefaultAction.Normalized() == core.RouteActionDirect {
		return true
	}
	for _, rule := range cfg.Rules {
		if rule.IsEnabled() && rule.Action.Normalized() == core.RouteActionDirect {
			return true
		}
	}
	return false
}

// buildCoreRoutingConfig translates profile-scoped DefaultRouteAction, RoutingRules,
// attached RuleSetIDs (honoring Enabled), AppSplit, and global Bypass VPN
// SplitTunnelConfig into core.RoutingConfig via the single canonical compiler.
func (b *LiveBackend) buildCoreRoutingConfig(meta profiles.ProfileMeta, splitCfg core.SplitTunnelConfig) *core.RoutingConfig {
	if !routingcompile.ShouldUseCoreRouter(meta, splitCfg) {
		return nil
	}
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	storeSets := profiles.BuiltinRuleSetTemplates()
	if st != nil {
		storeSets = st.ListRuleSets()
	}
	compiled := routingcompile.BuildDesktopCoreRoutingConfig(meta, splitCfg, storeSets)
	return &compiled
}

func cloneProfileRuleSetLinksGUI(in []profiles.ProfileRuleSetLink) []profiles.ProfileRuleSetLink {
	if len(in) == 0 {
		return nil
	}
	out := make([]profiles.ProfileRuleSetLink, len(in))
	for i, l := range in {
		out[i] = l.Clone()
	}
	return out
}

func cloneRoutingLayersGUI(in []profiles.RoutingLayer) []profiles.RoutingLayer {
	if len(in) == 0 {
		return nil
	}
	out := make([]profiles.RoutingLayer, len(in))
	for i, l := range in {
		out[i] = l.Clone()
	}
	return out
}

// ApplyRoutingLayer attaches or activates a routing preset as a decoupled per-profile
// layer without mutating global RuleSet.Enabled or any other profile (R1).
func (b *LiveBackend) ApplyRoutingLayer(profileID, presetID string, opts profiles.ApplyPresetOptions) (ProfileSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.ErrProfileNotFound
	}
	meta, err := b.store.ApplyRoutingLayer(profileID, presetID, opts)
	if err != nil {
		return ProfileSummary{}, err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return b.toSummaryLocked(meta), nil
}

func (b *LiveBackend) SetRoutingLayerEnabled(profileID, layerID string, enabled bool) (ProfileSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.ErrProfileNotFound
	}
	meta, err := b.store.SetRoutingLayerEnabled(profileID, layerID, enabled)
	if err != nil {
		return ProfileSummary{}, err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return b.toSummaryLocked(meta), nil
}

func (b *LiveBackend) RemoveRoutingLayer(profileID, layerID string) (ProfileSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.ErrProfileNotFound
	}
	meta, err := b.store.RemoveRoutingLayer(profileID, layerID)
	if err != nil {
		return ProfileSummary{}, err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return b.toSummaryLocked(meta), nil
}

func (b *LiveBackend) SetProfileRuleSetLink(profileID string, link profiles.ProfileRuleSetLink) (ProfileSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.store == nil {
		return ProfileSummary{}, profiles.ErrProfileNotFound
	}
	meta, err := b.store.SetProfileRuleSetLink(profileID, link)
	if err != nil {
		return ProfileSummary{}, err
	}
	if loaded, lerr := b.store.Load(meta.ID); lerr == nil {
		b.cacheConfigLocked(meta.ID, loaded.Config)
	}
	return b.toSummaryLocked(meta), nil
}

func (b *LiveBackend) SetRuleSetGloballyDisabled(ruleSetID string, disabled bool) (profiles.RuleSet, profiles.RuleSetImpact, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.RuleSet{}, profiles.RuleSetImpact{}, profiles.ErrRuleSetNotFound
	}
	return st.SetRuleSetGloballyDisabled(ruleSetID, disabled)
}

func (b *LiveBackend) DuplicateRuleSetForEdit(ruleSetID, newName string) (profiles.RuleSet, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.RuleSet{}, profiles.ErrRuleSetNotFound
	}
	return st.DuplicateRuleSetForEdit(ruleSetID, newName)
}

// ReloadActiveRouting attempts an atomic live policy swap in core.Engine when
// profileID matches the currently running session. Returns core-confirmed
// RoutingApplyStatus (Active, PendingApply, or Saved) — never guessing (R1).
func (b *LiveBackend) ReloadActiveRouting(profileID string) (core.RoutingReloadResult, error) {
	snap := b.engine.Snapshot()
	if snap.State != core.StateRunning || snap.ProfileID != profileID {
		return core.RoutingReloadResult{Status: core.RoutingStatusSaved, PolicyRevision: snap.PolicyRevision}, nil
	}
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return core.RoutingReloadResult{Status: core.RoutingStatusSaved}, profiles.ErrProfileNotFound
	}
	meta, err := st.GetMeta(profileID)
	if err != nil {
		return core.RoutingReloadResult{Status: core.RoutingStatusSaved}, err
	}
	curSettings := b.settingsStore.Get()
	splitCfg := settingsToCoreSplitTunnel(curSettings.SplitTunnel)
	routingCfg := b.buildCoreRoutingConfig(meta, splitCfg)
	// The desktop TUN session wrapper does not implement SetRouter: OS
	// route/direct-egress configuration was chosen at connect time, so the
	// engine reports NeedsReconnect instead of changing it live.
	return b.engine.ReloadRoutingForSession(snap.SessionID, routingCfg, splitCfg)
}

func (b *LiveBackend) EvaluateActiveRoute(target core.RouteTarget) (core.RouteDecision, bool) {
	return b.engine.EvaluateActiveRoute(target)
}

func (b *LiveBackend) SyncThroneProfileIndex(ctx context.Context, country string, opts profiles.ThroneIndexSyncOptions) (profiles.ThroneIndexSyncResult, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.ThroneIndexSyncResult{}, profiles.ErrRuleSetNotFound
	}
	if opts.Mirror == "" {
		opts.Mirror = b.settingsStore.Get().RuleSetMirror
	}
	return st.SyncThroneProfileIndex(ctx, country, opts)
}

func (b *LiveBackend) MigrateLegacyAntiZapretSource(target string) (profiles.RuleSet, error) {
	b.mu.Lock()
	st := b.store
	b.mu.Unlock()
	if st == nil {
		return profiles.RuleSet{}, profiles.ErrRuleSetNotFound
	}
	return st.MigrateLegacyAntiZapretSource(target)
}
