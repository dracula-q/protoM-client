package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/appversion"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
	"github.com/dracula-q/protoM-client/internal/updater"
)

func (r *appRunner) effectiveVersion() string {
	if s := strings.TrimSpace(r.currentVersion); s != "" {
		return s
	}
	return appversion.Current()
}

func (r *appRunner) effectiveExecutablePath() (string, error) {
	if s := strings.TrimSpace(r.executablePath); s != "" {
		return s, nil
	}
	return os.Executable()
}

func (r *appRunner) openSettingsStore(stateDirFlag string, memoryOnly bool) (*settings.Store, string, error) {
	if memoryOnly {
		st, err := settings.Open("", true)
		return st, "", err
	}
	dir, err := resolveStateDir(stateDirFlag)
	if err != nil {
		return nil, "", err
	}
	st, err := settings.Open(dir, false)
	return st, dir, err
}

func redactSubscriptionMeta(m settings.SubscriptionMeta) settings.SubscriptionMeta {
	if strings.TrimSpace(m.URL) != "" {
		m.URL = subscriptions.RedactURL(m.URL)
	}
	return m
}

func redactSettingsForOutput(s settings.Settings) settings.Settings {
	cp := s.Clone()
	for i := range cp.Subscriptions {
		cp.Subscriptions[i] = redactSubscriptionMeta(cp.Subscriptions[i])
	}
	return cp
}

func resolveAutostartTarget(exePath string) (string, []string) {
	exe := strings.TrimSpace(exePath)
	if exe != "" {
		dir := filepath.Dir(exe)
		guiName := "protom-gui"
		if runtime.GOOS == "windows" || strings.HasSuffix(strings.ToLower(exe), ".exe") {
			guiName = "protom-gui.exe"
		}
		candidate := filepath.Join(dir, guiName)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, []string{"-minimized"}
		}
	}
	return exe, []string{"start"}
}

func newCLISubscriptionID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("sub-%d", time.Now().UTC().UnixNano())
	}
	return "sub-" + hex.EncodeToString(raw[:])
}

func parseSubcommandArgs(cmdName string, fs *flag.FlagSet, args []string, defaultAction string) (string, error) {
	action := defaultAction
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		if err := fs.Parse(args[1:]); err != nil {
			return "", err
		}
	} else {
		if err := fs.Parse(args); err != nil {
			return "", err
		}
		if fs.NArg() > 0 {
			action = fs.Arg(0)
			if err := fs.Parse(fs.Args()[1:]); err != nil {
				return "", err
			}
		}
	}
	if fs.NArg() > 0 {
		return "", fmt.Errorf("unexpected positional arguments for %s", cmdName)
	}
	return strings.ToLower(strings.TrimSpace(action)), nil
}

func (r *appRunner) cmdSub(ctx context.Context, args []string) int {
	fs := newFlagSet("sub")
	rawURL := fs.String("url", "", "subscription HTTPS/HTTP URL (for add)")
	name := fs.String("name", "", "optional subscription display name (for add)")
	autoUpdate := fs.Bool("auto-update", false, "enable periodic background updates (for add)")
	interval := fs.Int("interval", subscriptions.DefaultIntervalHours, "auto-update interval in hours (for add)")
	id := fs.String("id", "", "subscription ID (for update or remove)")
	deleteProfiles := fs.Bool("delete-profiles", false, "also delete profiles imported from this subscription (for remove)")
	stateDir := fs.String("state-dir", "", "state directory")
	memoryOnly := fs.Bool("memory-only", false, "use volatile in-memory store")

	action, err := parseSubcommandArgs("sub", fs, args, "list")
	if err != nil {
		r.logf("error: sub flags: %s", profiles.RedactError(err))
		return 2
	}

	subSetFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		subSetFlags[f.Name] = true
	})

	settingsStore, _, err := r.openSettingsStore(*stateDir, *memoryOnly)
	if err != nil {
		r.logf("error: open settings: %s", profiles.RedactError(err))
		return 1
	}

	switch action {
	case "list":
		rawSubs := settingsStore.Get().Subscriptions
		subs := make([]settings.SubscriptionMeta, len(rawSubs))
		for i, sub := range rawSubs {
			subs[i] = redactSubscriptionMeta(sub)
		}
		if err := r.writeJSON(subs); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		return 0

	case "add":
		u := strings.TrimSpace(*rawURL)
		if u == "" {
			r.logf("error: sub add requires --url URL")
			return 2
		}
		if _, err := subscriptions.ValidateURL(u); err != nil {
			r.logf("error: invalid subscription URL %s: %s", subscriptions.RedactURL(u), profiles.RedactError(err))
			return 2
		}
		store, _, err := r.openStore(*stateDir, *memoryOnly)
		if err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		intHours := 0
		if subSetFlags["interval"] {
			intHours = *interval
			if intHours <= 0 {
				intHours = subscriptions.DefaultIntervalHours
			}
		}
		meta := settings.SubscriptionMeta{
			ID:            newCLISubscriptionID(),
			Name:          strings.TrimSpace(*name),
			URL:           u,
			AutoUpdate:    *autoUpdate,
			IntervalHours: intHours,
		}
		res, updated, err := subscriptions.SyncSubscription(ctx, store, meta, r.subFetcher)
		if err != nil {
			r.logf("error: sync subscription %s: %s", subscriptions.RedactURL(u), profiles.RedactError(err))
			return 1
		}
		if updated.IntervalHours <= 0 {
			updated.IntervalHours = subscriptions.DefaultIntervalHours
		}
		if updated.LastUpdated.IsZero() {
			updated.LastUpdated = time.Now().UTC()
		}
		if _, err := settingsStore.Update(func(s *settings.Settings) error {
			s.Subscriptions = append(s.Subscriptions, updated)
			return nil
		}); err != nil {
			for _, pid := range res.ProfileIDs {
				_ = store.Delete(pid)
			}
			r.logf("error: save subscription metadata: %s", profiles.RedactError(err))
			return 1
		}
		if err := r.writeJSON(map[string]any{
			"subscription": redactSubscriptionMeta(updated),
			"sync":         res,
		}); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		return 0

	case "update":
		store, _, err := r.openStore(*stateDir, *memoryOnly)
		if err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		targetID := strings.TrimSpace(*id)
		subs := settingsStore.Get().Subscriptions
		syncAndMergeSub := func(sub settings.SubscriptionMeta) (subscriptions.SyncResult, settings.SubscriptionMeta, error) {
			parsed, fetchErr := subscriptions.FetchAndParseSubscription(ctx, sub, r.subFetcher)
			var (
				res     subscriptions.SyncResult
				updated = sub
				syncErr = fetchErr
			)
			if fetchErr != nil {
				updated.LastError = profiles.RedactError(fetchErr)
			} else {
				res, updated, syncErr = subscriptions.ApplyParsedSubscription(store, sub, parsed)
			}
			_, _ = settingsStore.Update(func(s *settings.Settings) error {
				for i := range s.Subscriptions {
					if s.Subscriptions[i].ID == sub.ID {
						cur := &s.Subscriptions[i]
						subscriptions.MergeSyncMeta(cur, updated, parsed, syncErr)
						updated = *cur
						break
					}
				}
				return nil
			})
			return res, updated, syncErr
		}
		if targetID != "" {
			var found *settings.SubscriptionMeta
			for i := range subs {
				if subs[i].ID == targetID {
					cp := subs[i]
					found = &cp
					break
				}
			}
			if found == nil {
				r.logf("error: subscription %q not found", profiles.SanitizeText(targetID))
				return 1
			}
			res, updated, syncErr := syncAndMergeSub(*found)
			if syncErr != nil {
				r.logf("error: update subscription %q: %s", profiles.SanitizeText(targetID), profiles.RedactError(syncErr))
				return 1
			}
			_ = r.writeJSON(map[string]any{
				"subscription": redactSubscriptionMeta(updated),
				"sync":         res,
			})
			return 0
		}

		type subUpdateEntry struct {
			Subscription settings.SubscriptionMeta `json:"subscription"`
			Sync         subscriptions.SyncResult  `json:"sync"`
			Error        string                    `json:"error,omitempty"`
		}
		results := make([]subUpdateEntry, 0, len(subs))
		hadErr := false
		for _, sub := range subs {
			res, updated, syncErr := syncAndMergeSub(sub)
			entry := subUpdateEntry{
				Subscription: redactSubscriptionMeta(updated),
				Sync:         res,
			}
			if syncErr != nil {
				hadErr = true
				entry.Error = profiles.RedactError(syncErr)
			}
			results = append(results, entry)
		}
		_ = r.writeJSON(results)
		if hadErr {
			return 1
		}
		return 0

	case "remove":
		targetID := strings.TrimSpace(*id)
		if targetID == "" {
			r.logf("error: sub remove requires --id ID")
			return 2
		}
		found := false
		if _, err := settingsStore.Update(func(s *settings.Settings) error {
			next := make([]settings.SubscriptionMeta, 0, len(s.Subscriptions))
			for _, sub := range s.Subscriptions {
				if sub.ID == targetID {
					found = true
					continue
				}
				next = append(next, sub)
			}
			if !found {
				return fmt.Errorf("%w: %q", subscriptions.ErrSubscriptionNotFound, targetID)
			}
			s.Subscriptions = next
			return nil
		}); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}

		deletedProfiles := 0
		deleteErrors := 0
		if *deleteProfiles {
			store, _, serr := r.openStore(*stateDir, *memoryOnly)
			if serr != nil {
				r.logf("error: open profile store to delete subscription profiles: %s", profiles.RedactError(serr))
				return 1
			}
			for _, m := range store.List() {
				if m.SubscriptionID == targetID {
					if derr := store.Delete(m.ID); derr == nil {
						deletedProfiles++
					} else if !errors.Is(derr, profiles.ErrProfileNotFound) {
						deleteErrors++
						r.logf("error: delete subscription profile %q: %s", profiles.SanitizeText(m.ID), profiles.RedactError(derr))
					}
				}
			}
		}
		out := map[string]any{
			"removed":          targetID,
			"deleted_profiles": deletedProfiles,
		}
		if deleteErrors > 0 {
			out["delete_errors"] = deleteErrors
		}
		_ = r.writeJSON(out)
		if deleteErrors > 0 {
			return 1
		}
		return 0

	default:
		r.logf("error: unknown sub action %q (expected add, list, update, or remove)", action)
		return 2
	}
}

func (r *appRunner) cmdUpdate(ctx context.Context, args []string) int {
	fs := newFlagSet("update")
	repo := fs.String("repo", "", "GitHub owner/repo for release checks")
	endpoint := fs.String("endpoint", "", "optional custom release manifest URL")
	stateDir := fs.String("state-dir", "", "state directory")
	memoryOnly := fs.Bool("memory-only", false, "do not persist LastUpdateCheck to disk")

	action, err := parseSubcommandArgs("update", fs, args, "check")
	if err != nil {
		r.logf("error: update flags: %s", profiles.RedactError(err))
		return 2
	}

	settingsStore, resolvedDir, err := r.openSettingsStore(*stateDir, *memoryOnly)
	if err != nil {
		r.logf("error: open settings: %s", profiles.RedactError(err))
		return 1
	}
	cfg := settingsStore.Get()

	effectiveRepo := strings.TrimSpace(*repo)
	if effectiveRepo == "" {
		effectiveRepo = cfg.UpdateRepo
	}
	effectiveEndpoint := strings.TrimSpace(*endpoint)
	if effectiveEndpoint == "" {
		effectiveEndpoint = cfg.UpdateEndpoint
	}

	checker := r.updateChecker
	if checker == nil {
		checker = updater.NewChecker(effectiveRepo, effectiveEndpoint, nil)
		checker.AssetKind = "desktop"
	}

	switch action {
	case "check":
		info, err := checker.Check(ctx, r.effectiveVersion())
		if err != nil {
			r.logf("error: update check failed: %s", profiles.RedactError(err))
			return 1
		}
		if !*memoryOnly {
			_, _ = settingsStore.Update(func(s *settings.Settings) error {
				s.LastUpdateCheck = time.Now().UTC()
				return nil
			})
		}
		if err := r.writeJSON(info); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		return 0

	case "apply":
		info, err := checker.Check(ctx, r.effectiveVersion())
		if err != nil {
			r.logf("error: update check failed: %s", profiles.RedactError(err))
			return 1
		}
		if !info.UpdateAvailable {
			_ = r.writeJSON(map[string]any{
				"applied":         false,
				"current_version": info.CurrentVersion,
				"latest_version":  info.Version,
			})
			return 0
		}

		var destDir string
		if *memoryOnly || resolvedDir == "" {
			tmpDir, err := os.MkdirTemp("", "protom-upd-*")
			if err != nil {
				r.logf("error: create update staging dir: %s", profiles.RedactError(err))
				return 1
			}
			defer os.RemoveAll(tmpDir)
			destDir = tmpDir
		} else {
			destDir = filepath.Join(resolvedDir, "updates")
		}

		stagedPath, err := checker.DownloadAndVerify(ctx, info, destDir, nil)
		if err != nil {
			r.logf("error: download/verify update: %s", profiles.RedactError(err))
			return 1
		}
		exePath, err := r.effectiveExecutablePath()
		if err != nil {
			r.logf("error: resolve executable path: %s", profiles.RedactError(err))
			return 1
		}
		if err := updater.ApplyDesktopBinary(stagedPath, exePath); err != nil {
			r.logf("error: apply update: %s", profiles.RedactError(err))
			return 1
		}
		_ = r.writeJSON(map[string]any{
			"applied":    true,
			"version":    info.Version,
			"executable": exePath,
		})
		return 0

	default:
		r.logf("error: unknown update action %q (expected check or apply)", action)
		return 2
	}
}

func (r *appRunner) cmdSettings(args []string) int {
	fs := newFlagSet("settings")
	autostart := fs.Bool("autostart", false, "enable or disable autostart on login")
	autoConnect := fs.Bool("auto-connect", false, "enable or disable auto-connect on launch")
	minimizeToTray := fs.Bool("minimize-to-tray", false, "minimize desktop GUI to system tray on close")
	killSwitch := fs.Bool("kill-switch", false, "enable or disable OS Kill Switch")
	language := fs.String("language", "", "UI language: auto | en | ru")
	theme := fs.String("theme", "", "UI color theme: dark | light")
	mirror := fs.String("mirror", "", "remote rule-set mirror: direct | jsdelivr_fastly | jsdelivr_cf")
	selectedProfile := fs.String("selected-profile", "", "default selected profile ID")
	selectedMode := fs.String("selected-mode", "", "default session mode: local | system-proxy | tun")
	autoUpdateCheck := fs.Bool("auto-update-check", true, "enable or disable automatic update checks")
	updateRepo := fs.String("update-repo", "", "GitHub owner/repo for updates")
	updateEndpoint := fs.String("update-endpoint", "", "custom update manifest URL")
	splitMode := fs.String("split-mode", "", "split-tunnel mode: disabled | exclude | include")
	splitDomain := fs.String("split-domain", "", "comma-separated split-tunnel domains")
	splitCIDR := fs.String("split-cidr", "", "comma-separated split-tunnel CIDRs")
	stateDir := fs.String("state-dir", "", "state directory")
	memoryOnly := fs.Bool("memory-only", false, "use volatile in-memory settings store")

	action, err := parseSubcommandArgs("settings", fs, args, "show")
	if err != nil {
		r.logf("error: settings flags: %s", profiles.RedactError(err))
		return 2
	}

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	settingsStore, _, err := r.openSettingsStore(*stateDir, *memoryOnly)
	if err != nil {
		r.logf("error: open settings: %s", profiles.RedactError(err))
		return 1
	}

	switch action {
	case "show":
		if err := r.writeJSON(redactSettingsForOutput(settingsStore.Get())); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		return 0

	case "set":
		if *memoryOnly && setFlags["autostart"] && r.setAutostartFn == nil {
			r.logf("error: --autostart cannot be modified in --memory-only mode")
			return 2
		}
		var normTheme string
		if setFlags["theme"] {
			var terr error
			normTheme, terr = settings.ValidateTheme(*theme)
			if terr != nil {
				r.logf("error: update settings: %s", profiles.RedactError(terr))
				return 2
			}
		}
		var normMirror string
		if setFlags["mirror"] {
			var merr error
			normMirror, merr = settings.ValidateRuleSetMirror(*mirror)
			if merr != nil {
				r.logf("error: update settings: %s", profiles.RedactError(merr))
				return 2
			}
		}

		applyFlags := func(s *settings.Settings) {
			if setFlags["autostart"] {
				s.Autostart = *autostart
			}
			if setFlags["auto-connect"] {
				s.AutoConnect = *autoConnect
			}
			if setFlags["minimize-to-tray"] {
				s.MinimizeToTray = *minimizeToTray
			}
			if setFlags["kill-switch"] {
				s.KillSwitch = *killSwitch
			}
			if setFlags["language"] {
				s.Language = strings.TrimSpace(*language)
			}
			if setFlags["theme"] {
				s.Theme = normTheme
			}
			if setFlags["mirror"] {
				s.RuleSetMirror = normMirror
			}
			if setFlags["selected-profile"] {
				s.SelectedProfileID = strings.TrimSpace(*selectedProfile)
			}
			if setFlags["selected-mode"] {
				s.SelectedMode = strings.TrimSpace(*selectedMode)
			}
			if setFlags["auto-update-check"] {
				s.AutoUpdateCheck = *autoUpdateCheck
			}
			if setFlags["update-repo"] {
				s.UpdateRepo = strings.TrimSpace(*updateRepo)
			}
			if setFlags["update-endpoint"] {
				s.UpdateEndpoint = strings.TrimSpace(*updateEndpoint)
			}
			if setFlags["split-mode"] {
				s.SplitTunnel.Mode = strings.TrimSpace(*splitMode)
			}
			if setFlags["split-domain"] {
				s.SplitTunnel.Domains = parseCSVList(*splitDomain)
			}
			if setFlags["split-cidr"] {
				s.SplitTunnel.CIDRs = parseCSVList(*splitCIDR)
			}
		}

		// Validate ALL candidate settings before mutating OS autostart or disk state.
		prevSettings := settingsStore.Get()
		candidate := prevSettings.Clone()
		applyFlags(&candidate)
		if err := candidate.NormalizeAndValidate(); err != nil {
			r.logf("error: update settings: %s", profiles.RedactError(err))
			return 2
		}
		if setFlags["split-mode"] || setFlags["split-domain"] || setFlags["split-cidr"] {
			if err := core.ValidateSplitTunnel(settingsToCoreSplitTunnel(candidate.SplitTunnel)); err != nil {
				r.logf("error: invalid split-tunnel settings: %s", profiles.RedactError(err))
				return 2
			}
		}

		var (
			autostartOpts platform.AutostartOptions
			autostartFn   func(platform.AutostartOptions, bool) error
		)
		if setFlags["autostart"] {
			autostartFn = r.setAutostartFn
			if autostartFn == nil {
				autostartFn = platform.SetAutostart
			}
			exePath, _ := r.effectiveExecutablePath()
			targetPath, targetArgs := resolveAutostartTarget(exePath)
			autostartOpts = platform.AutostartOptions{
				AppID:    "protom",
				Name:     "protoM",
				ExecPath: targetPath,
				Args:     targetArgs,
				Comment:  "protoM VPN client",
			}
			if err := autostartFn(autostartOpts, *autostart); err != nil {
				r.logf("error: configure OS autostart: %s", profiles.RedactError(err))
				return 1
			}
		}

		updated, err := settingsStore.Update(func(s *settings.Settings) error {
			applyFlags(s)
			return nil
		})
		if err != nil {
			if setFlags["autostart"] && autostartFn != nil {
				_ = autostartFn(autostartOpts, prevSettings.Autostart)
			}
			r.logf("error: update settings: %s", profiles.RedactError(err))
			return 2
		}
		if err := r.writeJSON(redactSettingsForOutput(updated)); err != nil {
			r.logf("error: %s", profiles.RedactError(err))
			return 1
		}
		return 0

	default:
		r.logf("error: unknown settings action %q (expected show or set)", action)
		return 2
	}
}
