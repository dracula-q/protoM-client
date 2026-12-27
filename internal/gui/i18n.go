package gui

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/platform"
)

// Lang is a resolved UI language. The persisted setting may also be "auto",
// which is resolved against the OS locale via ResolveLanguage.
type Lang string

const (
	LangEN Lang = "en"
	LangRU Lang = "ru"
)

// Persisted language setting values (aligned with internal/settings).
const (
	LangSettingAuto = "auto"
	LangSettingEN   = "en"
	LangSettingRU   = "ru"
)

// ResolveLanguage maps a persisted language setting ("auto", "en", "ru", or
// anything else) to a concrete UI language. Unknown values and "auto" use the
// OS locale and fall back cleanly to English.
func ResolveLanguage(setting string) Lang {
	switch strings.ToLower(strings.TrimSpace(setting)) {
	case LangSettingEN:
		return LangEN
	case LangSettingRU:
		return LangRU
	default:
		return DetectSystemLanguage()
	}
}

// DetectSystemLanguage inspects the POSIX locale environment (LANGUAGE,
// LC_ALL, LC_MESSAGES, LANG) and then the platform UI language (Windows user
// preferred UI languages). Only Russian and English are supported; every
// other locale resolves to English.
func DetectSystemLanguage() Lang {
	return detectLanguage(os.Getenv, platformUILanguages)
}

func detectLanguage(getenv func(string) string, platformLangs func() []string) Lang {
	// Effective POSIX message locale: LC_ALL > LC_MESSAGES > LANG.
	effective := ""
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			effective = v
			break
		}
	}
	isCLocale := effective == "" || effective == "C" || effective == "POSIX" ||
		strings.HasPrefix(effective, "C.") || strings.HasPrefix(effective, "POSIX.")
	if !isCLocale {
		// GNU gettext: LANGUAGE (priority list) wins when the locale is not C.
		if list := strings.TrimSpace(getenv("LANGUAGE")); list != "" {
			for _, part := range strings.Split(list, ":") {
				if l, ok := langFromTag(part); ok {
					return l
				}
			}
		}
		if l, ok := langFromTag(effective); ok {
			return l
		}
		return LangEN
	}
	if platformLangs != nil {
		for _, tag := range platformLangs() {
			if l, ok := langFromTag(tag); ok {
				return l
			}
		}
	}
	return LangEN
}

// langFromTag recognizes "ru", "ru_RU.UTF-8", "ru-RU", "en_US", "en-GB" etc.
func langFromTag(tag string) (Lang, bool) {
	t := strings.ToLower(strings.TrimSpace(tag))
	if t == "" || t == "c" || t == "posix" {
		return "", false
	}
	if i := strings.IndexAny(t, "_-.@"); i >= 0 {
		t = t[:i]
	}
	switch t {
	case "ru":
		return LangRU, true
	case "en":
		return LangEN, true
	case "":
		return "", false
	default:
		// A real, non-supported language: resolve to English deterministically.
		return LangEN, true
	}
}

// Localizer renders translated UI strings for one language.
type Localizer struct {
	Lang Lang
}

// NewLocalizer returns a Localizer for lang (unknown values become English).
func NewLocalizer(lang Lang) Localizer {
	if lang != LangRU {
		lang = LangEN
	}
	return Localizer{Lang: lang}
}

func (l Localizer) catalog() map[string]string {
	if l.Lang == LangRU {
		return catalogRU
	}
	return catalogEN
}

// T returns the translated string for key, falling back to English and then
// to the key itself.
func (l Localizer) T(key string) string {
	if s, ok := l.catalog()[key]; ok {
		return s
	}
	if s, ok := catalogEN[key]; ok {
		return s
	}
	return key
}

// F formats the translated template for key with args.
func (l Localizer) F(key string, args ...any) string {
	return fmt.Sprintf(l.T(key), args...)
}

// N returns the correctly pluralized template for key formatted with n
// (Russian uses one/few/many forms).
func (l Localizer) N(key string, n int) string {
	if l.Lang == LangRU {
		if forms, ok := pluralsRU[key]; ok {
			return fmt.Sprintf(forms[russianPluralIndex(n)], n)
		}
	}
	if forms, ok := pluralsEN[key]; ok {
		if n == 1 {
			return fmt.Sprintf(forms[0], n)
		}
		return fmt.Sprintf(forms[1], n)
	}
	return fmt.Sprintf("%d %s", n, key)
}

func russianPluralIndex(n int) int {
	if n < 0 {
		n = -n
	}
	n10, n100 := n%10, n%100
	switch {
	case n10 == 1 && n100 != 11:
		return 0
	case n10 >= 2 && n10 <= 4 && (n100 < 12 || n100 > 14):
		return 1
	default:
		return 2
	}
}

// Quote wraps a user-visible name in language-appropriate quotes.
func (l Localizer) Quote(s string) string {
	if l.Lang == LangRU {
		return "«" + s + "»"
	}
	return "\u201C" + s + "\u201D"
}

// Unit localizes an SI byte unit returned by theme.FormatBytes.
func (l Localizer) Unit(u string) string {
	if l.Lang != LangRU {
		return u
	}
	switch u {
	case "B":
		return "Б"
	case "KB":
		return "КБ"
	case "MB":
		return "МБ"
	case "GB":
		return "ГБ"
	case "TB":
		return "ТБ"
	}
	return u
}

// Bytes formats a byte count with a localized unit ("12.4 MB" / "12.4 МБ").
func (l Localizer) Bytes(b int64) string {
	v, u := theme.FormatBytes(b)
	return v + " " + l.Unit(u)
}

// Rate formats a throughput in bytes/second with a localized unit
// ("1.2 MB/s" / "1.2 МБ/с"). Negative and NaN rates render as zero.
func (l Localizer) Rate(bps float64) string {
	if !(bps > 0) {
		bps = 0
	}
	return l.F("unit.perSec", l.Bytes(int64(bps+0.5)))
}

// Latency formats probe latency per §2.3 with localized units.
func (l Localizer) Latency(ms int64, known, timedOut bool) string {
	if timedOut {
		return l.T("lat.timeout")
	}
	if !known || ms < 0 {
		return "—"
	}
	if ms < 1000 {
		return fmt.Sprintf("%d %s", ms, l.T("unit.ms"))
	}
	return fmt.Sprintf("%.2f %s", float64(ms)/1000.0, l.T("unit.s"))
}

// KBHeld renders the write-only import buffer size summary.
func (l Localizer) KBHeld(n int) string {
	kb := float64(n) / 1000.0
	if n > 0 && kb < 0.1 {
		kb = 0.1
	}
	if n <= 0 {
		kb = 0
	}
	return l.F("import.held", fmt.Sprintf("%.1f", kb), l.Unit("KB"))
}

// Ago renders a compact relative time ("5 min ago") or an ISO date when old.
func (l Localizer) Ago(now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return l.T("time.justNow")
	case d < time.Hour:
		return l.F("time.minAgo", int(d/time.Minute))
	case d < 24*time.Hour:
		return l.F("time.hourAgo", int(d/time.Hour))
	case d < 30*24*time.Hour:
		return l.F("time.dayAgo", int(d/(24*time.Hour)))
	default:
		return t.Local().Format("2006-01-02")
	}
}

// ModeReason translates a ModeAvailability.Reason produced by the backend.
// Unknown reasons are passed through (they are already sanitized).
func (l Localizer) ModeReason(reason string) string {
	key := "reason." + strings.ToLower(strings.TrimSpace(reason))
	if _, ok := catalogEN[key]; ok {
		return l.T(key)
	}
	return reason
}

// StepLabel translates a diagnose step label reported by the backend.
func (l Localizer) StepLabel(label string) string {
	key := "step." + strings.ToLower(strings.TrimSpace(label))
	if _, ok := catalogEN[key]; ok {
		return l.T(key)
	}
	return label
}

// TrayLabels returns the localized system tray menu labels.
func (l Localizer) TrayLabels() platform.TrayLabels {
	return platform.TrayLabels{
		ShowHide:     l.T("tray.show"),
		Connect:      l.T("tray.connect"),
		Disconnect:   l.T("tray.disconnect"),
		ModeMenu:     l.T("tray.mode"),
		ModeLocal:    l.T("tray.modeLocal"),
		ModeSystem:   l.T("tray.modeSystem"),
		ModeTun:      l.T("tray.modeTun"),
		StatusPrefix: l.T("tray.status"),
		StatusOff:    l.T("tray.statusOff"),
		StatusWait:   l.T("tray.statusWait"),
		StatusOn:     l.T("tray.statusOn"),
		StatusKill:   l.T("tray.statusKill"),
		Quit:         l.T("tray.quit"),
	}
}

var pluralsEN = map[string][2]string{
	"servers":  {"%d server", "%d servers"},
	"links":    {"%d link", "%d links"},
	"profiles": {"%d profile", "%d profiles"},
	"entries":  {"%d entry", "%d entries"},
}

var pluralsRU = map[string][3]string{
	"servers":  {"%d сервер", "%d сервера", "%d серверов"},
	"links":    {"%d ссылка", "%d ссылки", "%d ссылок"},
	"profiles": {"%d профиль", "%d профиля", "%d профилей"},
	"entries":  {"%d запись", "%d записи", "%d записей"},
}

var catalogEN = map[string]string{
	// Top bar & navigation
	"nav.profiles":         "Profiles",
	"nav.diagnostics":      "Diagnostics",
	"nav.diagnosticsShort": "Diag",
	"nav.settings":         "Settings",
	"common.close":         "Close",
	"common.cancel":        "Cancel",
	"common.delete":        "Delete",
	"common.save":          "Save",
	"common.add":           "Add",
	"common.retry":         "Retry",
	"common.copy":          "Copy",
	"common.on":            "On",
	"common.off":           "Off",

	// Health dot tooltips
	"health.restore":  "Previous network settings not fully restored",
	"health.kill":     "Kill Switch active: traffic is blocked",
	"health.failed":   "Last session attempt failed",
	"health.memory":   "Memory-only storage: profiles are lost on exit",
	"health.noSecure": "Secure OS storage unavailable",
	"health.secure":   "Secure storage active",

	// Banners
	"banner.restore":       "Previous network settings not fully restored.",
	"banner.restoreAction": "Retry restore",
	"banner.storage":       "Secure storage unavailable · profiles are kept in memory and lost on exit.",
	"banner.exposed":       "Proxy reachable from your network without auth.",
	"banner.details":       "Details",
	"banner.kill":          "Kill Switch active · traffic is blocked until the tunnel is restored.",
	"banner.disengage":     "Disengage",

	// Toasts
	"toast.restoreFailed":   "Restore retry failed",
	"toast.restored":        "Network settings restored",
	"toast.storageStill":    "Secure storage still unavailable",
	"toast.storageActive":   "Secure storage active",
	"toast.alreadyStarting": "Already starting",
	"toast.deleteFailed":    "Delete failed",
	"toast.deleted":         "Deleted %s",
	"toast.renameFailed":    "Rename failed",
	"toast.renamed":         "Profile renamed",
	"toast.imported":        "Imported %s",
	"toast.importedClip":    "Imported %s · clipboard cleared",
	"toast.reportCopied":    "Report copied",
	"toast.killOff":         "Kill Switch disengaged",
	"toast.killOffFailed":   "Could not disengage Kill Switch",
	"toast.settingsFailed":  "Could not save settings",
	"toast.autostartFailed": "Could not change autostart",
	"toast.splitFailed":     "Could not save split tunneling",
	"toast.subAdded":        "Subscription added · %s",
	"toast.subAddFailed":    "Could not add subscription",
	"toast.subUpdated":      "Updated · %d added, %d changed, %d removed",
	"toast.subUpdateFailed": "Subscription update failed",
	"toast.subsUpdated":     "Subscriptions updated",
	"toast.subDeleted":      "Subscription deleted",
	"toast.subDeleteFailed": "Could not delete subscription",
	"toast.updateFailed":    "Update failed",
	"toast.updateInstalled": "Update installed · restarting",
	"toast.upToDate":        "protoM is up to date",
	"toast.checkFailed":     "Update check failed",

	// Hero
	"hero.profile":   "Profile",
	"hero.reconnect": "Reconnect to apply",
	"hero.noProfile": "No profile",
	"mode.local":     "Local",
	"mode.proxy":     "Proxy",
	"mode.tun":       "TUN",

	// Connect key
	"key.import":        "Import profile",
	"key.cancel":        "Cancel",
	"key.disconnect":    "Disconnect",
	"key.disconnecting": "Disconnecting…",
	"key.connect":       "Connect",

	// State line
	"state.idle":             "Idle",
	"state.connected":        "Connected",
	"state.connecting":       "Connecting…",
	"state.openingListeners": "opening listeners",
	"state.disconnecting":    "Disconnecting…",
	"state.failed":           "Failed · %s",
	"state.killActive":       "Blocked · Kill Switch",
	"state.killHint":         "traffic blocked",
	"state.proxyUnavailable": "Proxy unavailable",
	"state.tunUnavailable":   "TUN unavailable",
	"state.noProfile":        "no profile imported",
	"state.planLocal":        "Local · %s",
	"state.planProxy":        "Proxy · system settings",
	"state.planTun":          "TUN · %s",

	// Error reasons
	"err.portBusy":       "Port in use",
	"err.externalListen": "External listen unapproved",
	"err.domainPin":      "Domain pin unsupported in TUN",
	"err.tunPermission":  "Insufficient TUN privileges",
	"err.wintun":         "Wintun unavailable",
	"err.proxy":          "System proxy unavailable",
	"err.tunConflict":    "TUN interface conflict",
	"err.session":        "Session failed",

	// Mode availability reasons (backend strings, lowercased)
	"reason.system proxy unsupported here, use local": "system proxy unsupported here, use Local",
	"reason.unsupported mode":                         "unsupported mode",
	"reason./dev/net/tun missing":                     "/dev/net/tun missing",
	"reason.helper not installed":                     "helper not installed",
	"reason.tun unavailable on this host":             "TUN unavailable on this host",
	"reason.tun unsupported here":                     "TUN unsupported here",
	"reason.wintun not found":                         "Wintun not found",
	"reason.wintun validation failed":                 "Wintun validation failed",
	"reason.checking":                                 "checking…",

	// Counters & telemetry
	"cnt.tx":          "TX",
	"cnt.rx":          "RX",
	"cnt.wire":        "wire %s",
	"tel.socks5":      "SOCKS5",
	"tel.http":        "HTTP",
	"tel.systemProxy": "System proxy",
	"tel.tun":         "TUN",
	"tel.dns":         "DNS",
	"tel.server":      "Server",
	"tel.streams":     "Streams",
	"tel.off":         "off",
	"tel.exposed":     "exposed",
	"tel.auth":        "auth",
	"tel.noAuth":      "no auth",
	"tel.applied":     "applied",
	"tel.restoring":   "restoring",
	"tel.notApplied":  "not applied",
	"tel.dnsBlocked":  "via tunnel · IPv6 blocked",
	"tel.dnsTunnel":   "via tunnel · IPv6 tunnel",
	"tel.streamsVal":  "%d active · pool %d/%s",
	"tel.fail":        " · %d fail",
	"srv.ok":          "ok",
	"srv.cooling":     "cooling",
	"srv.failed":      "failed",
	"srv.unknown":     "unknown",
	"srv.none":        "none",
	"srv.multiOK":     "%d/%d ok",
	"footer.session":  "session %d",
	"footer.update":   "%s available",
	"lat.timeout":     "timeout",
	"unit.ms":         "ms",
	"unit.perSec":     "%s/s",
	"unit.s":          "s",
	"unit.h":          "h",
	"time.justNow":    "just now",
	"time.minAgo":     "%d min ago",
	"time.hourAgo":    "%d h ago",
	"time.dayAgo":     "%d d ago",

	// Profiles sheet
	"profiles.empty":              "No profiles yet",
	"profiles.deleteAsk":          "Delete %s?",
	"profiles.disconnectToDelete": "Disconnect to delete",
	"profiles.namePlaceholder":    "Profile name",
	"profiles.rename":             "Rename",
	"profiles.setActive":          "Set active",
	"profiles.subscription":       "subscription",
	"import.overline":             "Import",
	"import.load":                 "Load",
	"import.placeholder":          "Paste a protom:// link, several links (one per line), or client JSON",
	"import.pathPlaceholder":      "/path/to/profile.json",
	"import.clear":                "Clear",
	"import.allowExternal":        "Allow listening on %s (reachable from your network)",
	"import.noAuthWarn":           "No proxy auth: anyone on this network can use it.",
	"import.memPrompt":            "Secure storage unavailable. Keep profile in memory only (lost on exit)?",
	"import.keepMemory":           "Keep in memory only",
	"import.paste":                "Paste",
	"import.openFile":             "Open file…",
	"import.import":               "Import",
	"import.clientJSON":           "client JSON",
	"import.held":                 "%s %s held in memory",
	"import.valid":                "Valid · %s · %s · %s",
	"import.tunOnly":              "TUN only",
	"val.unknownField":            "Unknown field",
	"val.duplicateKey":            "Duplicate key",
	"val.invalidLink":             "Invalid link",
	"val.invalidJSON":             "Invalid JSON",
	"val.listenConflict":          "Listen port conflict",
	"val.invalidAuth":             "Invalid proxy auth",
	"val.invalidBalance":          "Invalid balance rule",
	"val.invalidRotation":         "Invalid rotation setting",
	"val.empty":                   "Empty input",
	"val.invalid":                 "Invalid configuration",
	"val.fileError":               "File could not be read",
	"val.importFailed":            "Import failed",

	// Diagnostics sheet
	"diag.servers":     "Servers",
	"diag.noProfile":   "Import a profile to probe servers.",
	"diag.full":        "Full diagnose",
	"diag.caption":     "Sends test data through the selected server. Takes up to 30 s.",
	"diag.run":         "Run diagnose",
	"diag.placeholder": "Press Run diagnose for an on-demand transfer report.",
	"diag.running":     "Running diagnostic sequence…",
	"diag.sanitized":   "No addresses, keys or links included.",
	"diag.probe":       "Probe",

	// Diagnostics tabs, log viewer and diagnostic bundle export
	"diag.tab.diag":      "Diagnostics",
	"diag.tab.logs":      "Logs",
	"diag.bundle":        "Diagnostic bundle",
	"diag.bundleCaption": "Report, session state and redacted logs in one file.",
	"log.all":            "All",
	"log.info":           "Info",
	"log.warn":           "Warn",
	"log.error":          "Error",
	"log.filter":         "Filter logs…",
	"log.empty":          "No log entries yet.",
	"log.noMatch":        "No entries match the filter.",
	"log.export":         "Export bundle",
	"log.exporting":      "Exporting…",
	"common.clear":       "Clear",
	"toast.logsCopied":   "Logs copied",
	"toast.logsCleared":  "Logs cleared",
	"toast.bundleSaved":  "Bundle saved · %s",
	"toast.bundleCopied": "Bundle copied to clipboard",
	"toast.bundleFailed": "Could not export bundle",
	"spark.a11y":         "Throughput, last 60 s: down %s, up %s",
	"step.handshake":     "handshake",
	"step.transfer":      "transfer",
	"step.udp":           "udp",
	"step.resolve":       "resolve",
	"step.tcp":           "tcp",
	"step.complete":      "complete",
	"step.done":          "done",
	"step.cancelled":     "cancelled",
	"rep.server":         "server",
	"rep.handshake":      "handshake",
	"rep.transfer":       "transfer",
	"rep.udp":            "udp",
	"rep.result":         "result",
	"rep.ok":             "ok",
	"rep.fail":           "fail",
	"rep.cut":            "cut detected",
	"rep.answered":       "%d/%d answered",
	"rep.pass":           "PASS",
	"rep.failed":         "FAIL",
	"rep.cancelled":      "CANCELLED",

	// Settings sheet
	"set.title":           "Settings",
	"set.tab.general":     "General",
	"set.tab.network":     "Network",
	"set.tab.subs":        "Subscriptions",
	"set.tab.updates":     "Updates",
	"set.language":        "Language",
	"set.lang.auto":       "Auto",
	"set.lang.autoHint":   "Auto follows the system language (now %s).",
	"set.startup":         "Startup",
	"set.autostart":       "Start at login",
	"set.autostartHint":   "Opens protoM when you sign in.",
	"set.autoconnect":     "Connect on launch",
	"set.autoconnectHint": "Uses the last profile and mode.",
	"set.window":          "Window",
	"set.tray":            "Minimize to tray on close",
	"set.trayHint":        "Closing the window keeps the connection running.",
	"set.trayMissing":     "No system tray found on this desktop.",
	"set.kill":            "Kill Switch",
	"set.killRow":         "Block traffic if the tunnel drops",
	"set.killHint":        "Applies to TUN mode on the next connect.",
	"set.killActive":      "Active · traffic is blocked",
	"set.split":           "Split tunneling",
	"set.split.off":       "Off",
	"set.split.exclude":   "Exclude",
	"set.split.include":   "Include",
	"set.split.offHint":   "All traffic uses the tunnel.",
	"set.split.exHint":    "Listed domains and networks go direct (without the tunnel).",
	"set.split.inHint":    "Only listed domains and networks use the tunnel.",
	"set.domains":         "Domains",
	"set.domainsEmpty":    "No domains",
	"set.domainPh":        "example.com",
	"set.cidrs":           "Networks (CIDR)",
	"set.cidrsEmpty":      "No networks",
	"set.cidrPh":          "10.0.0.0/8",
	"set.invalidDomain":   "Invalid domain",
	"set.invalidCIDR":     "Invalid CIDR or IP address",
	"set.duplicate":       "Already in the list",
	"set.applyNext":       "Changes apply on the next connect.",
	"set.addSub":          "Add subscription",
	"set.subURLPh":        "https://example.com/sub",
	"set.subNamePh":       "Name (optional)",
	"set.autoUpdate":      "Auto-update",
	"set.adding":          "Adding…",
	"set.subURLInvalid":   "Enter an http:// or https:// URL",
	"set.subs":            "Subscriptions",
	"set.updateAll":       "Update all",
	"set.subsEmpty":       "No subscriptions yet",
	"set.subUpdated":      "updated %s",
	"set.subNever":        "never updated",
	"set.subTraffic":      "TX %s · RX %s",
	"set.subOf":           "%s of %s",
	"set.subUnlimited":    "no limit",
	"set.subExpires":      "until %s",
	"set.subExpired":      "expired",
	"set.subError":        "Error · %s",
	"set.updateNow":       "Update now",
	"set.updating":        "Updating…",
	"set.subDeleteAsk":    "Delete %s and its profiles?",
	"set.version":         "Version",
	"set.currentVersion":  "Current version",
	"set.autoCheck":       "Check automatically",
	"set.autoCheckHint":   "Looks for new releases in the background.",
	"set.check":           "Check for updates",
	"set.checking":        "Checking…",
	"set.upToDate":        "Up to date",
	"set.checked":         "checked %s",
	"set.newRelease":      "New release",
	"set.published":       "published %s",
	"set.noNotes":         "No release notes.",
	"set.install":         "Install & restart",
	"set.downloading":     "Downloading…",
	"set.skip":            "Skip this version",
	"set.skipped":         "Skipped",

	// System tray
	"tray.show":       "Open protoM",
	"tray.connect":    "Connect",
	"tray.disconnect": "Disconnect",
	"tray.mode":       "Mode",
	"tray.modeLocal":  "Local proxy",
	"tray.modeSystem": "System proxy",
	"tray.modeTun":    "TUN (full VPN)",
	"tray.status":     "Status",
	"tray.statusOff":  "Disconnected",
	"tray.statusWait": "Connecting…",
	"tray.statusOn":   "Connected",
	"tray.statusKill": "Kill Switch active",
	"tray.quit":       "Quit",
}

var catalogRU = map[string]string{
	"nav.profiles":         "Профили",
	"nav.diagnostics":      "Диагностика",
	"nav.diagnosticsShort": "Диагн.",
	"nav.settings":         "Настройки",
	"common.close":         "Закрыть",
	"common.cancel":        "Отмена",
	"common.delete":        "Удалить",
	"common.save":          "Сохранить",
	"common.add":           "Добавить",
	"common.retry":         "Повторить",
	"common.copy":          "Копировать",
	"common.on":            "Вкл.",
	"common.off":           "Выкл.",

	"health.restore":  "Прежние сетевые настройки восстановлены не полностью",
	"health.kill":     "Kill Switch активен: трафик заблокирован",
	"health.failed":   "Последняя попытка подключения не удалась",
	"health.memory":   "Хранение только в памяти: профили пропадут при выходе",
	"health.noSecure": "Защищённое хранилище ОС недоступно",
	"health.secure":   "Защищённое хранилище активно",

	"banner.restore":       "Прежние сетевые настройки восстановлены не полностью.",
	"banner.restoreAction": "Восстановить",
	"banner.storage":       "Защищённое хранилище недоступно · профили хранятся в памяти и пропадут при выходе.",
	"banner.exposed":       "Прокси доступен из вашей сети без авторизации.",
	"banner.details":       "Подробнее",
	"banner.kill":          "Kill Switch активен · трафик заблокирован до восстановления туннеля.",
	"banner.disengage":     "Снять блокировку",

	"toast.restoreFailed":   "Не удалось восстановить настройки",
	"toast.restored":        "Сетевые настройки восстановлены",
	"toast.storageStill":    "Защищённое хранилище всё ещё недоступно",
	"toast.storageActive":   "Защищённое хранилище активно",
	"toast.alreadyStarting": "Подключение уже выполняется",
	"toast.deleteFailed":    "Не удалось удалить",
	"toast.deleted":         "Удалено: %s",
	"toast.renameFailed":    "Не удалось переименовать",
	"toast.renamed":         "Профиль переименован",
	"toast.imported":        "Импортировано: %s",
	"toast.importedClip":    "Импортировано: %s · буфер обмена очищен",
	"toast.reportCopied":    "Отчёт скопирован",
	"toast.killOff":         "Блокировка Kill Switch снята",
	"toast.killOffFailed":   "Не удалось снять блокировку Kill Switch",
	"toast.settingsFailed":  "Не удалось сохранить настройки",
	"toast.autostartFailed": "Не удалось изменить автозапуск",
	"toast.splitFailed":     "Не удалось сохранить раздельное туннелирование",
	"toast.subAdded":        "Подписка добавлена · %s",
	"toast.subAddFailed":    "Не удалось добавить подписку",
	"toast.subUpdated":      "Обновлено · добавлено %d, изменено %d, удалено %d",
	"toast.subUpdateFailed": "Не удалось обновить подписку",
	"toast.subsUpdated":     "Подписки обновлены",
	"toast.subDeleted":      "Подписка удалена",
	"toast.subDeleteFailed": "Не удалось удалить подписку",
	"toast.updateFailed":    "Не удалось установить обновление",
	"toast.updateInstalled": "Обновление установлено · перезапуск",
	"toast.upToDate":        "Установлена последняя версия protoM",
	"toast.checkFailed":     "Не удалось проверить обновления",

	"hero.profile":   "Профиль",
	"hero.reconnect": "Переподключитесь, чтобы применить",
	"hero.noProfile": "Нет профиля",
	"mode.local":     "Локально",
	"mode.proxy":     "Прокси",
	"mode.tun":       "TUN",

	"key.import":        "Импортировать профиль",
	"key.cancel":        "Отмена",
	"key.disconnect":    "Отключить",
	"key.disconnecting": "Отключение…",
	"key.connect":       "Подключить",

	"state.idle":             "Не подключено",
	"state.connected":        "Подключено",
	"state.connecting":       "Подключение…",
	"state.openingListeners": "открытие портов",
	"state.disconnecting":    "Отключение…",
	"state.failed":           "Ошибка · %s",
	"state.killActive":       "Блокировка · Kill Switch",
	"state.killHint":         "трафик заблокирован",
	"state.proxyUnavailable": "Прокси недоступен",
	"state.tunUnavailable":   "TUN недоступен",
	"state.noProfile":        "профиль не импортирован",
	"state.planLocal":        "Локально · %s",
	"state.planProxy":        "Прокси · системные настройки",
	"state.planTun":          "TUN · %s",

	"err.portBusy":       "Порт занят",
	"err.externalListen": "Внешний адрес не разрешён",
	"err.domainPin":      "Привязка к домену не работает в TUN",
	"err.tunPermission":  "Недостаточно прав для TUN",
	"err.wintun":         "Wintun недоступен",
	"err.proxy":          "Системный прокси недоступен",
	"err.tunConflict":    "Конфликт TUN-интерфейса",
	"err.session":        "Сбой сеанса",

	"reason.system proxy unsupported here, use local": "системный прокси здесь не поддерживается, выберите «Локально»",
	"reason.unsupported mode":                         "режим не поддерживается",
	"reason./dev/net/tun missing":                     "нет /dev/net/tun",
	"reason.helper not installed":                     "помощник не установлен",
	"reason.tun unavailable on this host":             "TUN недоступен на этом компьютере",
	"reason.tun unsupported here":                     "TUN здесь не поддерживается",
	"reason.wintun not found":                         "Wintun не найден",
	"reason.wintun validation failed":                 "Wintun не прошёл проверку",
	"reason.checking":                                 "проверка…",

	"cnt.tx":          "TX",
	"cnt.rx":          "RX",
	"cnt.wire":        "канал %s",
	"tel.socks5":      "SOCKS5",
	"tel.http":        "HTTP",
	"tel.systemProxy": "Системный прокси",
	"tel.tun":         "TUN",
	"tel.dns":         "DNS",
	"tel.server":      "Сервер",
	"tel.streams":     "Потоки",
	"tel.off":         "выкл.",
	"tel.exposed":     "открыт",
	"tel.auth":        "с паролем",
	"tel.noAuth":      "без пароля",
	"tel.applied":     "применён",
	"tel.restoring":   "восстановление",
	"tel.notApplied":  "не применён",
	"tel.dnsBlocked":  "через туннель · IPv6 заблокирован",
	"tel.dnsTunnel":   "через туннель · IPv6 в туннеле",
	"tel.streamsVal":  "%d активн. · пул %d/%s",
	"tel.fail":        " · сбоев %d",
	"srv.ok":          "в норме",
	"srv.cooling":     "пауза",
	"srv.failed":      "сбой",
	"srv.unknown":     "неизвестно",
	"srv.none":        "нет",
	"srv.multiOK":     "%d/%d в норме",
	"footer.session":  "сеанс %d",
	"footer.update":   "доступна %s",
	"lat.timeout":     "тайм-аут",
	"unit.ms":         "мс",
	"unit.perSec":     "%s/с",
	"unit.s":          "с",
	"unit.h":          "ч",
	"time.justNow":    "только что",
	"time.minAgo":     "%d мин назад",
	"time.hourAgo":    "%d ч назад",
	"time.dayAgo":     "%d дн. назад",

	"profiles.empty":              "Профилей пока нет",
	"profiles.deleteAsk":          "Удалить %s?",
	"profiles.disconnectToDelete": "Отключитесь, чтобы удалить",
	"profiles.namePlaceholder":    "Имя профиля",
	"profiles.rename":             "Переименовать",
	"profiles.setActive":          "Сделать активным",
	"profiles.subscription":       "подписка",
	"import.overline":             "Импорт",
	"import.load":                 "Загрузить",
	"import.placeholder":          "Вставьте ссылку protom://, несколько ссылок (по одной на строку) или JSON клиента",
	"import.pathPlaceholder":      "/путь/к/profile.json",
	"import.clear":                "Очистить",
	"import.allowExternal":        "Разрешить прослушивание на %s (доступно из вашей сети)",
	"import.noAuthWarn":           "Прокси без авторизации: им может пользоваться любой в этой сети.",
	"import.memPrompt":            "Защищённое хранилище недоступно. Хранить профиль только в памяти (пропадёт при выходе)?",
	"import.keepMemory":           "Только в памяти",
	"import.paste":                "Вставить",
	"import.openFile":             "Открыть файл…",
	"import.import":               "Импортировать",
	"import.clientJSON":           "JSON клиента",
	"import.held":                 "%s %s в памяти",
	"import.valid":                "Корректно · %s · %s · %s",
	"import.tunOnly":              "только TUN",
	"val.unknownField":            "Неизвестное поле",
	"val.duplicateKey":            "Повторяющийся ключ",
	"val.invalidLink":             "Неверная ссылка",
	"val.invalidJSON":             "Неверный JSON",
	"val.listenConflict":          "Конфликт портов",
	"val.invalidAuth":             "Неверная авторизация прокси",
	"val.invalidBalance":          "Неверное правило балансировки",
	"val.invalidRotation":         "Неверная настройка ротации",
	"val.empty":                   "Пустой ввод",
	"val.invalid":                 "Неверная конфигурация",
	"val.fileError":               "Не удалось прочитать файл",
	"val.importFailed":            "Ошибка импорта",

	"diag.servers":     "Серверы",
	"diag.noProfile":   "Импортируйте профиль, чтобы проверить серверы.",
	"diag.full":        "Полная диагностика",
	"diag.caption":     "Отправляет тестовые данные через выбранный сервер. Занимает до 30 с.",
	"diag.run":         "Запустить",
	"diag.placeholder": "Нажмите «Запустить», чтобы получить отчёт о передаче данных.",
	"diag.running":     "Выполняется диагностика…",
	"diag.sanitized":   "Без адресов, ключей и ссылок.",
	"diag.probe":       "Проверить",

	// Вкладки диагностики, журнал и экспорт диагностического бандла
	"diag.tab.diag":      "Диагностика",
	"diag.tab.logs":      "Журнал",
	"diag.bundle":        "Диагностический бандл",
	"diag.bundleCaption": "Отчёт, состояние сессии и журнал без секретов в одном файле.",
	"log.all":            "Все",
	"log.info":           "Инфо",
	"log.warn":           "Предупр.",
	"log.error":          "Ошибки",
	"log.filter":         "Фильтр журнала…",
	"log.empty":          "Журнал пока пуст.",
	"log.noMatch":        "Нет записей по фильтру.",
	"log.export":         "Экспорт бандла",
	"log.exporting":      "Экспорт…",
	"common.clear":       "Очистить",
	"toast.logsCopied":   "Журнал скопирован",
	"toast.logsCleared":  "Журнал очищен",
	"toast.bundleSaved":  "Бандл сохранён · %s",
	"toast.bundleCopied": "Бандл скопирован в буфер обмена",
	"toast.bundleFailed": "Не удалось экспортировать бандл",
	"spark.a11y":         "Скорость за 60 с: приём %s, отправка %s",
	"step.handshake":     "рукопожатие",
	"step.transfer":      "передача",
	"step.udp":           "udp",
	"step.resolve":       "DNS",
	"step.tcp":           "tcp",
	"step.complete":      "готово",
	"step.done":          "готово",
	"step.cancelled":     "отменено",
	"rep.server":         "сервер",
	"rep.handshake":      "рукопожатие",
	"rep.transfer":       "передача",
	"rep.udp":            "udp",
	"rep.result":         "итог",
	"rep.ok":             "ок",
	"rep.fail":           "сбой",
	"rep.cut":            "обрыв",
	"rep.answered":       "%d/%d ответов",
	"rep.pass":           "УСПЕХ",
	"rep.failed":         "СБОЙ",
	"rep.cancelled":      "ОТМЕНЕНО",

	"set.title":           "Настройки",
	"set.tab.general":     "Общие",
	"set.tab.network":     "Сеть",
	"set.tab.subs":        "Подписки",
	"set.tab.updates":     "Обновления",
	"set.language":        "Язык",
	"set.lang.auto":       "Авто",
	"set.lang.autoHint":   "«Авто» следует языку системы (сейчас %s).",
	"set.startup":         "Запуск",
	"set.autostart":       "Запускать при входе в систему",
	"set.autostartHint":   "protoM откроется после входа в систему.",
	"set.autoconnect":     "Подключаться при запуске",
	"set.autoconnectHint": "Используются последний профиль и режим.",
	"set.window":          "Окно",
	"set.tray":            "Сворачивать в трей при закрытии",
	"set.trayHint":        "Закрытие окна не разрывает подключение.",
	"set.trayMissing":     "Системный трей не найден.",
	"set.kill":            "Kill Switch",
	"set.killRow":         "Блокировать трафик при обрыве туннеля",
	"set.killHint":        "Работает в режиме TUN со следующего подключения.",
	"set.killActive":      "Активен · трафик заблокирован",
	"set.split":           "Раздельное туннелирование",
	"set.split.off":       "Выкл.",
	"set.split.exclude":   "Исключить",
	"set.split.include":   "Только список",
	"set.split.offHint":   "Весь трафик идёт через туннель.",
	"set.split.exHint":    "Указанные домены и сети идут напрямую, без туннеля.",
	"set.split.inHint":    "Через туннель идут только указанные домены и сети.",
	"set.domains":         "Домены",
	"set.domainsEmpty":    "Доменов нет",
	"set.domainPh":        "example.com",
	"set.cidrs":           "Сети (CIDR)",
	"set.cidrsEmpty":      "Сетей нет",
	"set.cidrPh":          "10.0.0.0/8",
	"set.invalidDomain":   "Неверный домен",
	"set.invalidCIDR":     "Неверный CIDR или IP-адрес",
	"set.duplicate":       "Уже в списке",
	"set.applyNext":       "Изменения вступят в силу при следующем подключении.",
	"set.addSub":          "Добавить подписку",
	"set.subURLPh":        "https://example.com/sub",
	"set.subNamePh":       "Название (необязательно)",
	"set.autoUpdate":      "Автообновление",
	"set.adding":          "Добавление…",
	"set.subURLInvalid":   "Введите адрес http:// или https://",
	"set.subs":            "Подписки",
	"set.updateAll":       "Обновить все",
	"set.subsEmpty":       "Подписок пока нет",
	"set.subUpdated":      "обновлено %s",
	"set.subNever":        "ещё не обновлялась",
	"set.subTraffic":      "TX %s · RX %s",
	"set.subOf":           "%s из %s",
	"set.subUnlimited":    "без лимита",
	"set.subExpires":      "до %s",
	"set.subExpired":      "истекла",
	"set.subError":        "Ошибка · %s",
	"set.updateNow":       "Обновить",
	"set.updating":        "Обновление…",
	"set.subDeleteAsk":    "Удалить %s вместе с профилями?",
	"set.version":         "Версия",
	"set.currentVersion":  "Текущая версия",
	"set.autoCheck":       "Проверять автоматически",
	"set.autoCheckHint":   "Ищет новые версии в фоновом режиме.",
	"set.check":           "Проверить обновления",
	"set.checking":        "Проверка…",
	"set.upToDate":        "Установлена последняя версия",
	"set.checked":         "проверено %s",
	"set.newRelease":      "Новая версия",
	"set.published":       "опубликована %s",
	"set.noNotes":         "Описание изменений отсутствует.",
	"set.install":         "Установить и перезапустить",
	"set.downloading":     "Загрузка…",
	"set.skip":            "Пропустить версию",
	"set.skipped":         "Пропущена",

	"tray.show":       "Открыть protoM",
	"tray.connect":    "Подключить",
	"tray.disconnect": "Отключить",
	"tray.mode":       "Режим",
	"tray.modeLocal":  "Локальный прокси",
	"tray.modeSystem": "Системный прокси",
	"tray.modeTun":    "TUN (весь трафик)",
	"tray.status":     "Статус",
	"tray.statusOff":  "Отключено",
	"tray.statusWait": "Подключение…",
	"tray.statusOn":   "Подключено",
	"tray.statusKill": "Kill Switch активен",
	"tray.quit":       "Выйти",
}
