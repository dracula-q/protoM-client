//go:build novulkan || headless_gpu

package gui

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func near(px color.RGBA, c color.NRGBA, tol int) bool {
	d := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return d(px.R, c.R) <= tol && d(px.G, c.G) <= tol && d(px.B, c.B) <= tol
}

func countColor(img *image.RGBA, r image.Rectangle, c color.NRGBA) int {
	b := r.Intersect(img.Bounds())
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if near(img.RGBAAt(x, y), c, 14) {
				n++
			}
		}
	}
	return n
}

// TestRenderHeadlessScreenshots renders full-window GPU screenshots of the
// protoM desktop client across BOTH Dark and Light ("Лён") themes, resolutions
// 1440x900, 1024x720, and 440x680, in both RU and EN, with deterministic fixed
// clock and Shoroh pose, verifying exact theme pixel invariants and ZERO skips.
func TestRenderHeadlessScreenshots(t *testing.T) {
	outDir := os.Getenv("PROTOM_SCREENSHOT_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}

	type shotSpec struct {
		file    string
		desc    string
		themeID string
		w, h    int
		build   func() (*UI, error)
		check   func(*image.RGBA, theme.Palette) error
	}

	var specs []shotSpec
	for _, th := range []string{theme.ThemeDark, theme.ThemeLight} {
		themeID := th
		for _, lang := range []string{LangSettingRU, LangSettingEN} {
			l := lang
			specs = append(specs,
				shotSpec{
					file:    fmt.Sprintf("desktop_overview_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Overview with Shoroh and 4 panels (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						return buildRedesignDemoUIWithTheme(l, themeID, true)
					},
					check: func(img *image.RGBA, pal theme.Palette) error {
						topStrip := image.Rect(0, 0, 1440, 38)
						if countColor(img, topStrip, pal.Bg) < 40_000 {
							return fmt.Errorf("top 38px chrome does not match theme Bg %#v", pal.Bg)
						}
						chartsRect := image.Rect(264, 234, 1004, 560)
						if countColor(img, chartsRect, pal.Rx) < 30 {
							return fmt.Errorf("charts missing RX series pixels %#v", pal.Rx)
						}
						if countColor(img, chartsRect, pal.Tx) < 30 {
							return fmt.Errorf("charts missing TX series pixels %#v", pal.Tx)
						}
						logsRect := image.Rect(830, 560, 1420, 880)
						if countColor(img, logsRect, pal.Info) < 10 ||
							countColor(img, logsRect, pal.Debug) < 10 ||
							countColor(img, logsRect, pal.Warn) < 10 ||
							countColor(img, logsRect, pal.Error) < 10 {
							return fmt.Errorf("logs missing INFO/DEBUG/WARN/ERROR colored labels")
						}
						// Verify v3 rigged mascot is clearly visible in header overlay
						// (cream cloak + terracotta scarf trim + dark face mask + light-theme warm outline).
						mascotRect := image.Rect(1020, 38, 1435, 240)
						terracottaPx, creamPx, darkMaskPx := 0, 0, 0
						mb := mascotRect.Intersect(img.Bounds())
						for y := mb.Min.Y; y < mb.Max.Y; y++ {
							for x := mb.Min.X; x < mb.Max.X; x++ {
								px := img.RGBAAt(x, y)
								if int(px.R) >= 150 && int(px.R)-int(px.B) >= 45 && int(px.R)-int(px.G) >= 20 {
									terracottaPx++
								}
								if px.R >= 210 && px.G >= 195 && px.B >= 175 {
									creamPx++
								}
								if px.R <= 70 && px.G <= 60 && px.B <= 60 {
									darkMaskPx++
								}
							}
						}
						if terracottaPx < 40 || creamPx < 200 || darkMaskPx < 40 {
							return fmt.Errorf("v3 mascot missing or incomplete in overview overlay (terracotta=%d cream=%d mask=%d)", terracottaPx, creamPx, darkMaskPx)
						}
						if pal.IsLight {
							if countColor(img, mascotRect, pal.SpriteOutline) < 20 {
								return fmt.Errorf("light theme mascot warm outline #856B52 missing")
							}
						}
						return nil
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_servers_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Servers library (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageServers)
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_import_errors_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Import with validation errors (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.OpenImportPage()
							bad := "protom://invalid-link-line\nnot-a-link"
							ui.serversPage.importEd.SetText(bad)
							ui.serversPage.importLastText = bad
							ui.evaluateImportEditorText([]byte(bad), false)
						}
						return ui, err
					},
					check: func(img *image.RGBA, pal theme.Palette) error {
						if countColor(img, image.Rect(240, 140, 1420, 860), pal.Error) < 20 {
							return fmt.Errorf("import errors view missing error highlight color %#v", pal.Error)
						}
						return nil
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_profiles_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Profiles split editor (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageProfiles)
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_routes_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Routes editor with dropdowns (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageRoutes)
							ui.routesPage.tab = routesTabRules
							ui.routesPage.testEd.SetText("www.twitch.tv")
							ui.runRouteDryRunTest(ui.backend.Snapshot(), "single")
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_routes_sets_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s combined Domains & sets page with ready-set lists (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageRoutes)
							ui.routesPage.tab = routesTabLists
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_routes_apps_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Desktop Per-App Split Tunneling (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageRoutes)
							ui.routesPage.tab = routesTabApps
							ui.routesPage.appsCatalog = ui.backendListInstalledDesktopApps()
							ui.routesPage.appsCatalogLoaded = true
							ui.routesPage.appsMode = profiles.AppSplitExclude
							ui.routesPage.appsSelected = []string{"firefox", "qbittorrent"}
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_routes_sets_%s_440x680_%s.png", themeID, l),
					desc:    fmt.Sprintf("440x680 %s Compact Domains & sets (%s)", themeID, l),
					themeID: themeID,
					w:       440, h: 680,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageRoutes)
							ui.routesPage.tab = routesTabLists
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_routes_apps_%s_440x680_%s.png", themeID, l),
					desc:    fmt.Sprintf("440x680 %s Compact Per-App Split (%s)", themeID, l),
					themeID: themeID,
					w:       440, h: 680,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageRoutes)
							ui.routesPage.tab = routesTabApps
							ui.routesPage.appsCatalog = ui.backendListInstalledDesktopApps()
							ui.routesPage.appsCatalogLoaded = true
							ui.routesPage.appsMode = profiles.AppSplitExclude
							ui.routesPage.appsSelected = []string{"firefox"}
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_subscriptions_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Subscriptions (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageSubscriptions)
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_diagnostics_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Diagnostics (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageDiagnostics)
							ui.diagPage.lastProbeKnown = true
							ui.diagPage.lastProbeSrv = "nl-ams-1"
							ui.diagPage.lastProbeOK = true
							ui.diagPage.lastProbeMs = 24
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_settings_general_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Settings General with Theme control (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageSettings)
							ui.dset.tab = dSetGeneral
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_settings_shoroh_%s_1440x900_%s.png", themeID, l),
					desc:    fmt.Sprintf("1440x900 %s Settings Shoroh controls (%s)", themeID, l),
					themeID: themeID,
					w:       1440, h: 900,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageSettings)
							ui.dset.tab = dSetShoroh
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_overview_%s_1024x720_%s.png", themeID, l),
					desc:    fmt.Sprintf("1024x720 %s Medium Overview (%s)", themeID, l),
					themeID: themeID,
					w:       1024, h: 720,
					build: func() (*UI, error) {
						return buildRedesignDemoUIWithTheme(l, themeID, true)
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_overview_%s_440x680_%s.png", themeID, l),
					desc:    fmt.Sprintf("440x680 %s Compact Overview (%s)", themeID, l),
					themeID: themeID,
					w:       440, h: 680,
					build: func() (*UI, error) {
						return buildRedesignDemoUIWithTheme(l, themeID, true)
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_servers_sources_%s_1280x800_%s.png", themeID, l),
					desc:    fmt.Sprintf("1280x800 %s Servers Library with Subscriptions shortcut button (%s)", themeID, l),
					themeID: themeID,
					w:       1280, h: 800,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageServers)
							ui.serversPage.tab = serversTabLibrary
						}
						return ui, err
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_overview_idle_%s_800x600_%s.png", themeID, l),
					desc:    fmt.Sprintf("800x600 %s Idle Overview with empty chart & responsive wrap (%s)", themeID, l),
					themeID: themeID,
					w:       800, h: 600,
					build: func() (*UI, error) {
						return buildRedesignDemoUIWithTheme(l, themeID, false)
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_overview_idle_%s_960x720_%s.png", themeID, l),
					desc:    fmt.Sprintf("960x720 %s Idle Overview responsive hero & smooth mascot reserve (%s)", themeID, l),
					themeID: themeID,
					w:       960, h: 720,
					build: func() (*UI, error) {
						return buildRedesignDemoUIWithTheme(l, themeID, false)
					},
				},
				shotSpec{
					file:    fmt.Sprintf("desktop_routes_100_%s_440x680_%s.png", themeID, l),
					desc:    fmt.Sprintf("440x680 %s Routes with 100 rules (%s)", themeID, l),
					themeID: themeID,
					w:       440, h: 680,
					build: func() (*UI, error) {
						ui, err := buildRedesignDemoUIWithTheme(l, themeID, true)
						if err == nil {
							ui.Navigate(PageRoutes)
							ui.routesPage.tab = routesTabRules
							ui.routesPage.rules = nil
							for idx := 0; idx < 100; idx++ {
								row := &routeRowDraft{
									id:         fmt.Sprintf("r-%03d", idx+1),
									enabled:    true,
									matchType:  profiles.RouteMatchDomain,
									action:     profiles.RouteActionServer,
									serverName: "nl-ams-1",
								}
								row.valueEd.SingleLine = true
								row.valueEd.SetText(fmt.Sprintf("site-%03d.example.org", idx+1))
								ui.routesPage.rules = append(ui.routesPage.rules, row)
							}
						}
						return ui, err
					},
				},
			)
		}
	}

	// Additional targeted visual-audit scenes for user live-testing polish (#41).
	specs = append(specs,
		shotSpec{
			file:    "desktop_logs_toolbar_dark_1280x800_ru.png",
			desc:    "1280x800 dark Overview with Logs toolbar unclipped & 15 мин chart period (ru)",
			themeID: theme.ThemeDark,
			w:       1280, h: 800,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.overview.logsToolbarOpen = true
					ui.overview.chartPeriodSec = 900
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_settings_mascot_dropdown_dark_1440x900_ru.png",
			desc:    "1440x900 dark Settings Mascot with real Autonomous Actions dropdown open & clean preview (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageSettings)
					ui.dset.tab = dSetShoroh
					ui.toggleDropdown("mascot-freq", time.Time{})
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_dock_menu_dark_1440x900_ru.png",
			desc:    "1440x900 dark Overview with unclipped Dock panel ... menu open (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.dock.menuOpen = PanelCharts
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_dock_drag_dark_1440x900_ru.png",
			desc:    "1440x900 dark Overview dragging Logs panel with lifted card & drop-zone preview (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.dock.Dragging = true
					ui.dock.DragPanel = PanelLogs
					ui.dock.DragPos = f32.Pt(560, 360)
					ui.dock.HoverTarget = PanelCharts
					ui.dock.HoverZone = DropRight
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_drag_dark_1440x900_ru.png",
			desc:    "1440x900 dark Routes dragging rule #1 with lifted card & soft drop slot (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabRules
					_ = layoutFrame(ui, 1440, 900, 1.0)
					if len(ui.routesPage.rules) > 0 {
						ui.routesPage.dragRowID = ui.routesPage.rules[0].id
						ui.routesPage.dragCardY = 308
					}
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_profiles_rulesets_drag_dark_1440x900_ru.png",
			desc:    "1440x900 dark Profiles with unclipped Proxy Antizapret checkboxes & clean 6-dot server rows (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageProfiles)
					_ = layoutFrame(ui, 1440, 900, 1.0)
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_catchall_server_dark_1440x900_ru.png",
			desc:    "1440x900 dark Routes with Application match rule & Remaining catch-all server dropdown open (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabRules
					_ = layoutFrame(ui, 1440, 900, 1.0)
					appRow := &routeRowDraft{
						id:         "demo-app-ff",
						enabled:    true,
						matchType:  profiles.RouteMatchApp,
						action:     profiles.RouteActionServer,
						serverID:   "srv-ams",
						serverName: "nl-ams-1",
					}
					appRow.valueEd.SingleLine = true
					appRow.valueEd.SetText("firefox")
					ui.routesPage.rules = append([]*routeRowDraft{appRow}, ui.routesPage.rules...)
					ui.routesPage.defaultRouteAction = profiles.RouteActionServer
					ui.routesPage.defaultRouteServerID = "srv-fra"
					ui.routesPage.defaultRouteServerName = "de-fra-2"
					ui.routesPage.openCatchAllMenu = true
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_apps_pin_dark_1440x900_ru.png",
			desc:    "1440x900 dark Routes Apps tab with per-app server pinning & dropdown open (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabApps
					ui.routesPage.appsCatalog = ui.backendListInstalledDesktopApps()
					ui.routesPage.appsCatalogLoaded = true
					_ = layoutFrame(ui, 1440, 900, 1.0)
					appRow := &routeRowDraft{
						id:         "demo-app-pin",
						enabled:    true,
						matchType:  profiles.RouteMatchApp,
						action:     profiles.RouteActionServer,
						serverID:   "srv-ams",
						serverName: "nl-ams-1",
					}
					appRow.valueEd.SingleLine = true
					appRow.valueEd.SetText("firefox")
					ui.routesPage.rules = append([]*routeRowDraft{appRow}, ui.routesPage.rules...)
					if len(ui.routesPage.appsCatalog) > 1 {
						k := ui.routesPage.appsCatalog[1].ID
						if k == "" {
							k = appSelectionKey(ui.routesPage.appsCatalog[1])
						}
						ui.toggleDropdown("apps-pin-"+k, time.Time{})
					}
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_empty_guide_dark_1440x900_ru.png",
			desc:    "1440x900 dark Routes with empty Personal Rules guide, Bypass VPN zones & clean catch-all bar (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabRules
					_ = layoutFrame(ui, 1440, 900, 1.0)
					ui.routesPage.rules = nil
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_overview_tun_ready_dark_1440x900_ru.png",
			desc:    "1440x900 dark Idle Overview with TUN selected & Connect button enabled for one-click elevation (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, false)
				if err == nil {
					ui.SelectMode(core.ModeTUN)
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_bypass_dark_1440x900_ru.png",
			desc:    "1440x900 dark Routes combined Domains & sets page with mode pills & lists (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabLists
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_servers_unreachable_dark_1280x800_ru.png",
			desc:    "1280x800 dark Servers library with unreachable server cleanly spaced from Streams count (ru)",
			themeID: theme.ThemeDark,
			w:       1280, h: 800,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					if mb, ok := ui.backend.(*mockBackend); ok {
						mb.mockUnreachable = true
					}
					ui.Navigate(PageServers)
					ui.serversPage.tab = serversTabLibrary
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_diagnostics_journal_dark_1440x900_ru.png",
			desc:    "1440x900 dark Diagnostics with full stage journal success (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageDiagnostics)
					ui.SeedDiagnoseReport(4, 4, "complete", core.DiagnoseResult{
						ServerIndex: 0, ServerName: "nl-ams-1", Connected: true, HandshakeMs: 84,
						Throughput: 8.96, UDPAnswered: 4, UDPSent: 4, UDPRTT: 18 * time.Millisecond,
					})
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_diagnostics_journal_dark_1440x900_en.png",
			desc:    "1440x900 dark Diagnostics with full stage journal failure (en)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingEN, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageDiagnostics)
					ui.SeedDiagnoseReport(1, 4, "connect", core.DiagnoseResult{
						ServerIndex: 0, ServerName: "nl-ams-1", Connected: false,
						Error: "dial tcp 203.0.113.9:443: connection refused",
					})
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_single_server_dark_1440x900_ru.png",
			desc:    "1440x900 dark Routes for a single-server profile without meaningless server choices (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.profileID = "p-work"
					ui.routesPage.tab = routesTabRules
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_sets_offline_440x680_ru.png",
			desc:    "440x680 dark combined Domains & sets with fully wrapped offline-starter hint (ru)",
			themeID: theme.ThemeDark,
			w:       440, h: 680,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabLists
					for _, rs := range ui.backendListRuleSets() {
						if rs.ID == profiles.BuiltinRuleSetBypassRUID {
							ui.loadRuleSetIntoEditor(rs)
							break
						}
					}
					_ = layoutFrame(ui, 440, 680, 1.0)
					ui.routesPage.listsList.Position.First = 0
					ui.routesPage.listsList.Position.Offset = 120
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_lists_editor_dark_1440x900_ru.png",
			desc:    "1440x900 dark combined Domains & sets with on-demand set editor expanded (ru)",
			themeID: theme.ThemeDark,
			w:       1440, h: 900,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabLists
					for _, rs := range ui.backendListRuleSets() {
						if rs.ID == profiles.BuiltinRuleSetBypassRUID {
							ui.loadRuleSetIntoEditor(rs)
							break
						}
					}
					_ = layoutFrame(ui, 1440, 900, 1.0)
					ui.routesPage.listsList.Position.First = 0
					ui.routesPage.listsList.Position.Offset = 170
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_lists_editor_dark_440x680_ru.png",
			desc:    "440x680 dark combined Domains & sets with on-demand set editor expanded (ru)",
			themeID: theme.ThemeDark,
			w:       440, h: 680,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabLists
					for _, rs := range ui.backendListRuleSets() {
						if rs.ID == profiles.BuiltinRuleSetBypassRUID {
							ui.loadRuleSetIntoEditor(rs)
							break
						}
					}
					_ = layoutFrame(ui, 440, 680, 1.0)
					ui.routesPage.listsList.Position.First = 0
					ui.routesPage.listsList.Position.Offset = 260
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_routes_lists_domains_dark_440x680_ru.png",
			desc:    "440x680 dark combined Domains & sets with domains expanded and persisted entries (ru)",
			themeID: theme.ThemeDark,
			w:       440, h: 680,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					if mb, ok := ui.backend.(*mockBackend); ok {
						mb.prefs.SplitTunnel.Mode = "exclude"
						mb.prefs.SplitTunnel.Domains = []string{"example.com", ".ru"}
						mb.prefs.SplitTunnel.CIDRs = []string{"10.0.0.0/8"}
					}
					ui.reloadPrefs()
					ui.Navigate(PageRoutes)
					ui.routesPage.tab = routesTabLists
					ui.routesPage.domainsOpen = true
				}
				return ui, err
			},
		},
		shotSpec{
			file:    "desktop_profiles_dark_440x680_ru.png",
			desc:    "440x680 dark Profiles with single rules transition and no duplicated routing editor (ru)",
			themeID: theme.ThemeDark,
			w:       440, h: 680,
			build: func() (*UI, error) {
				ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
				if err == nil {
					ui.Navigate(PageProfiles)
				}
				return ui, err
			},
		},
	)

	windows := make(map[image.Point]*headless.Window)
	defer func() {
		for _, hw := range windows {
			hw.Release()
		}
	}()

	for _, sc := range specs {
		sz := image.Pt(sc.w, sc.h)
		hw, ok := windows[sz]
		if !ok {
			var err error
			hw, err = headless.NewWindow(sc.w, sc.h)
			if err != nil {
				t.Fatalf("headless EGL/GPU context unavailable (ZERO skips allowed): %v", err)
			}
			windows[sz] = hw
		}

		ui, err := sc.build()
		if err != nil {
			t.Fatalf("build scene %s: %v", sc.file, err)
		}
		pal := theme.PaletteFor(sc.themeID)
		_ = layoutFrame(ui, sc.w, sc.h, 1.0)
		ops := layoutFrame(ui, sc.w, sc.h, 1.0)

		if err := hw.Frame(ops); err != nil {
			t.Fatalf("headless.Frame(%s): %v", sc.file, err)
		}
		img := image.NewRGBA(image.Rectangle{Max: sz})
		if err := hw.Screenshot(img); err != nil {
			t.Fatalf("headless.Screenshot(%s): %v", sc.file, err)
		}

		// Verify rendered frame matches theme background & has readable foreground pixels.
		bgCount := countColor(img, img.Bounds(), pal.Bg)
		panelCount := countColor(img, img.Bounds(), pal.Panel)
		if bgCount < 1000 && panelCount < 1000 {
			t.Fatalf("rendered %s does not match %s theme surface (bg=%d panel=%d)", sc.file, sc.themeID, bgCount, panelCount)
		}
		if sc.check != nil {
			if err := sc.check(img, pal); err != nil {
				t.Errorf("%s: %v", sc.file, err)
			}
		}

		fullPath := filepath.Join(outDir, sc.file)
		f, err := os.Create(fullPath)
		if err != nil {
			t.Fatalf("create %s: %v", fullPath, err)
		}
		err = png.Encode(f, img)
		_ = f.Close()
		if err != nil {
			t.Fatalf("encode %s: %v", fullPath, err)
		}
		t.Logf("Screenshot: %s | %s", fullPath, sc.desc)
	}
}
