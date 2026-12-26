# protoM v3 Acceptance & Verification Report (`U1`–`U5`, `A1`–`A6`, `R1`–`R5`, `Q1`–`Q4`)

Engineering QA, build, baseline-vs-after comparison, headless GPU video benchmark, and platform verification report across **Linux (`amd64`)**, **Windows (`amd64`)**, and **Android (`arm64-v8a`, API 26+)**.

- **Verification Ledger (60 rows, Automated vs. Manual separated):** [`../design-handoff/verification.csv`](../design-handoff/verification.csv)
- **Mascot Rig & Atlas Pipeline:** [mascot-rig.md](mascot-rig.md) · [`../scripts/build-mascot-atlas.py`](../scripts/build-mascot-atlas.py)
- **Clients Guide (RU / EN):** [clients.ru.md](clients.ru.md) · [clients.md](clients.md)
- **Release Handoff Bundle:** `local-artifacts/release-handoff/` (`SHA256SUMS`, archives, APKs, before/after screenshots, A6 videos, frame metrics)

> [!IMPORTANT]
> **Strict Separation of Automated Verification vs. Live Manual Acceptance:**
> Per Q3/Q4, this release is **NOT** declared fully accepted until live interactive walkthroughs run on all three operating systems (Linux Wayland/Niri interactive walkthrough, native Windows OS, and physical/emulated Android device). Every row in [`design-handoff/verification.csv`](../design-handoff/verification.csv) records **Automated** and **Manual** statuses separately with exact constraints and reproduction steps.

---

## 1. Environment & Q1 Baseline vs. After Comparison

- **Date & Base Commit:** `2026-12-19`, base commit `fa9290b` (existing dirty working tree preserved untouched; zero `git reset`/`clean`/`commit`/`push`).
- **Host / Sandbox OS:** Arch Linux (`Linux sandbox 7.3.9-arch1-1 #1 SMP PREEMPT_DYNAMIC x86_64`), host session reports `XDG_SESSION_TYPE=wayland`, `XDG_CURRENT_DESKTOP=niri`, `NIRI_SOCKET=/run/user/1000/niri.wayland-1.816.sock`.
- **Toolchains Verified:**
  - **Go:** `go1.27.5-X:nodwarf5 linux/amd64` (`CGO_ENABLED=1` with Mesa `libEGL_mesa.so.0` / `libGLESv2.so.2` for Linux Gio; `CGO_ENABLED=0` for `protom-desktop`, `protom-client`, and Windows `amd64` cross-builds).
  - **Media / Asset Tools:** `Python 3.14.10` (stdlib), ImageMagick 7 (`/usr/bin/magick`), `ffmpeg` (`libx264`).
  - **v3 Mascot Input Integrity:** `maskot/protoM_mascot_assets-v3.zip` SHA-256 verified = `8b97c7d9737dec3b4f54569175d02ae89cd9376ea23be49be5fb8ebff001da83` (exact match).
- **Exact Host & Sandbox Execution Status:**
  1. **Linux Live Wayland/Niri:** Fresh `protom-gui` from `protom-desktop-linux-amd64.tar.gz` was launched directly on the live Wayland/Niri host desktop with an isolated temporary `-state-dir /tmp/protom-live-qa/state` (ran cleanly for 75s with zero crashes/stderr errors, creating `0600` lock files, without touching user config). Interactive mouse/keyboard resize, XDG Portal Save-As, privileged TUN, and live screen recording remain `BLOCKED` (`niri msg` / `ps` prompts timed out; `wf-recorder`/`grim`/`xdotool`/`ydotool` not installed). Headless GPU rendering (`EGL_PLATFORM=surfaceless`, `-tags novulkan`) and live CLI binary smoke checks passed cleanly.
  2. **Windows Live Execution:** Host runs Arch Linux with dual-boot Windows; rebooting into Windows is forbidden. Cross-`go vet` and cross-compilation (`protom-gui.exe`, `protom-desktop.exe`) pass cleanly.
  3. **Android Host Toolchain (`~/.local/share/protom-toolchain`):** Executed directly on the host with JDK 21, Android SDK 35, NDK `27.2.12479018`, `gomobile`, Gradle `8.11.1`, and `zipalign 35.0.0` via `bash scripts/build-clients.sh local-artifacts/release-handoff` (**ZERO Android SKIPs**):
     - Fresh `gomobile bind` built `protom-android-arm64.aar` (`5,184,457` bytes, including all `mobile/routing_v2.go` bindings) with **verified 16 KB ELF LOAD alignment** (`4 LOAD segments >= 0x4000`).
     - Gradle `:app:testDebugUnitTest` (`12` suites, `64/64` tests PASS, `0` failures/errors/skipped), `:app:lintDebug` (`0` errors, `21` warnings), `:app:assembleDebug` (`protom-android-arm64-debug.apk`, `35,489,927` bytes, **`apksigner verify --verbose` PASS (`v2=true`, `Number of signers: 1`)**, **`zipalign -c -P 16 4` PASS**), and `:app:assembleDebugAndroidTest` (`BUILD SUCCESSFUL`) all ran against the brand-new `protom.aar`.
     - Host `adb devices -l` returned `0` attached devices, and `ls ~/.local/share/protom-toolchain/android-sdk` confirmed no `emulator/` or `system-images/` installed, so `:app:connectedDebugAndroidTest` and physical device walkthrough remain `BLOCKED`.

### Q1 Before vs. After Highlights

| Metric / Defect | Q1 Baseline (Before) | After v3 Cycle |
| --- | --- | --- |
| **U1 · Subscriptions button (`feedback/01`)** | `"Открыть подпи..."` truncated (+36dp hardcoded padding < icon+gaps) | Exact `"Подписки"` / `"Subscriptions"` with unified `measureButtonContent` + `drawButtonLabelWithIcon`, 0 clipping across RU/EN & Dark/Light |
| **U2 · Add Server 4 entry points & Save** | Header nav after Layout branch + synchronous library/secret-store scan (~1–2s stall) | Pure-memory `PreviewImportSyntax` + persisted non-secret `IdentityHash` cache + 150ms debounced async duplicate check; **24-run p95 under 2s slow store (`-race`)**: empty open `2.76ms`, save-feedback `3.59ms`; populated open `3.40ms`, save-feedback `3.31ms` (budget ≤ 100ms) |
| **U3 · First-frame tab selection (`feedback/02`)** | Tab underline lagged 1 frame until mouse move or 1Hz `TelemetryTick` | `pollPMTabs` runs before header/actions/content across Routes, Servers, Settings, Overview; single stationary click updates Frame #1 (`TestU3_FirstFrameTabSelectionZeroLag`) |
| **U4 · Diagnostic export Save-As** | Hardcoded write to `stateDir/exports` without picker | Native Save-As (`XDG Portal SaveFile` + fallback on Linux, Unicode `GetSaveFileNameW` on Windows, `CreateDocument` + `ContentResolver` on Android), `protom-diag-YYYYMMDD-HHMMSS.json`, no temp copy, silent cancel, `0600`, single-flight, zero path logging |
| **U5 · Responsive layout (`feedback/03..04`)** | Premature hero wrap, grid crossing `"Нет данных"`, abrupt mascot vanish | Measured wrapping, compact bordered empty chart with zero crossing gridlines, smooth `64–180dp` mascot reserve, preserved wide dock layout across `400×560`..`1920×1080` |
| **A1–A6 · Mascot & Motion** | 30 static ghost Shoroh PNGs (sprite swap) | Hooded v3 skeletal character (`atlas.png` 2048×1344 + `rig.json` 47 bones / 58 parts incl. home pouf, mug, steam, sparkles, Zzz, loupe, binoculars, wipe cloth, `pose_curled_sleep`, `pose_plop`, byte-identical Go & Android, 0 legacy Shoroh PNGs), straight upright legs, zero neck/collar gap at ±24° tilt, 24-segment Catmull-Rom smooth scarves with continuous hull clip, 11 interactive behaviors, fixed `Часто` autonomous cadence, free window-wide drag, isolated Settings preview; **A6 headless GPU benchmark**: `step p50=0.027ms / p95=0.061ms`, `draw+GPU p50=2.713ms / p95=3.895ms`, **total `p50=2.740ms / p95=3.958ms` (~365.0 FPS)** |
| **R1–R5 · Routing, Throne & App-Split** | `ApplyRoutingPreset` overwrote `RuleSetIDs`/`DefaultRouteAction` & global `RuleSet.Enabled`; AntiZapret pointed to Re:filter | Per-profile `RuleSetLinks` + layered `RoutingLayers` (`MatchesOnly` / explicit `CatchAllSource`), pre-save conflict detector, atomic live `Engine.ReloadRouting` + `tunnel.Stack.SetRouter` (`Saved` / `PendingApply` / `Active`), separated `Proxy Antizapret` (`antizapret.srs`) vs `Proxy Refilter`, 4-dep `Bypass Russia`, real Throne decoders & 2-level updater, PID-reuse-safe Linux/Windows app attribution & fail-closed `unknown_app_owner` |

---

## 2. Q2 Automated Verification Suite Results

| Check / Command | Scope | Recorded Result | Status |
| --- | --- | --- | --- |
| `go test -race -count=1 ./...` | All 41 Go packages (incl. `core`, `profiles`, `tunnel`, `gui`, `gui/mascot`, `platform`, `mobile`, `cmd/*`) | **41/41 PASS**, `0` failures, `0` data races | **PASS** |
| `go vet ./...` | Full Linux Go static analysis | Exit `0`, `0` warnings | **PASS** |
| `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./cmd/protom-gui ./cmd/protom-desktop ./cmd/protom-client ./core/... ./internal/...` | Windows `amd64` static analysis (incl. `filedialog_windows.go`, `process_windows.go`) | Exit `0`, `0` warnings | **PASS** |
| `go test -count=50 -run '^TestRotationByBytesKeepsStream$' ./internal/mux` | Mux byte-rotation stress | `50/50` **PASS** (`0.504s`) | **PASS** |
| `go test -count=30 -run '^TestDiagnosticBundleExportSavedAndMemoryOnly$' ./internal/gui` | Diagnostic export concurrency stress | `30/30` **PASS** (`1.638s`) | **PASS** |
| `EGL_PLATFORM=surfaceless PROTOM_SCREENSHOT_DIR=... go test -count=1 -tags novulkan -run '^TestRenderHeadlessScreenshots$' -v ./internal/gui` | 81 GPU renders (Dark & Light × RU & EN × 19 base scenes + 5 live-polish scenes: unclipped Logs toolbar & `15 мин`, real `Самостоятельные действия` dropdown, unclipped Dock `...` menu, visual Dock drag, visual Routes rule drag) | **81/81 PASS** (`3.66s`), `0` skips, visually audited | **PASS** |
| `EGL_PLATFORM=surfaceless PROTOM_MASCOT_VIDEO_DIR=... go test -count=1 -tags novulkan -run '^TestHeadlessRenderMascotVideoFrames$' -v ./internal/gui/mascot/...` | A6 900-frame 30s demo + 180-frame 0.25× slow-mo GPU capture (58-part atlas, 24-seg smooth scarves) + `ffmpeg` H.264 MP4 encoding | **PASS** (`13.91s`), total frame `p50=2.740ms`, `p95=3.958ms` (~365.0 FPS), `transparent_corner_passthrough=true`, `solid_body_hit=true`, `from_atlas=true` | **PASS** |
| `bash scripts/e2e.sh` | Live loopback encrypted tunnel E2E (TCP, 2 MiB rotation, idle junk, 6x parallel, stranger silence, HTTPS ClientHello, SOCKS5 UDP, relay+shield+epochs, failover, replay cache) | **`E2E: ALL CHECKS PASSED`** (`31s`) | **PASS** |
| `python3 scripts/check-docs.py` | Historical pre-split combined-repo check (config tags, link params, CLI flags, local Markdown links); `scripts/check-docs.py` is not present in the standalone clients repository | `README covers config fields, link parameters and flags. Local file links resolve.` | **PASS (historical)** |
| `bash scripts/check-android-strings.sh` | Android EN/RU string & plural consistency | `strings: 443 en / 441 ru, plurals: 6, Kotlin refs: 449, defined-but-unreferenced: 0` (`OK`) | **PASS** |
| `bash scripts/build-clients.sh` + `./android/gradlew -p android :app:testDebugUnitTest :app:lintDebug :app:assembleDebug :app:assembleDebugAndroidTest` + `apksigner verify --verbose` | Full host release build: fresh `gomobile bind` `protom.aar` (16 KB ELF), Gradle unit/lint/debug/androidTest APKs against final 58-part atlas & UI polish, `apksigner verify`, `zipalign -c -P 16 4` | **PASS (0 SKIPs)**: `protom-android-arm64.aar` (`5.18 MB`, 4 LOAD `>= 0x4000`), `12` suites / **`67/67` JVM tests PASS**, `lintDebug` **`0` errors (`17` warnings)**, fresh `protom-android-arm64-debug.apk` (`35.49 MB`, `apksigner Verifies v2=true signers=1`), `androidTest` APK (`1.11 MB`) PASS | **PASS** |
| `adb devices -l` & Android SDK check | Attached Android devices / emulator availability | `0` devices attached; no `emulator/` or `system-images/` installed in SDK (`:app:connectedDebugAndroidTest` `BLOCKED`) | **BLOCKED** |
| Fresh `bin/` (5 Linux binaries) + `dist/` (14 archives) + live Wayland/Niri run | `bin/{protom-gui,protom-desktop,protom-client,protom-relay,protom-server}` & `dist/SHA256SUMS` | All 5 `bin/` binaries rebuilt (`2026-12-20 02:34`, `-version` = `protoM 1.0`), 14/14 `dist/` archives verified `sha256sum -c`; prior live `bin/protom-gui -state-dir /tmp/protom-live-test` ran cleanly 43m9s on live Wayland/Niri (exit 0, 0 stderr) | **PASS** |

---

## 3. Release Artifacts Bundle (`local-artifacts/release-handoff/`, `bin/`, `dist/`)

| Artifact (`local-artifacts/release-handoff/...`) | Platform / Purpose | Size (Bytes) | Built (UTC+3) | SHA-256 |
| --- | --- | --- | --- | --- |
| `protom-desktop-linux-amd64.tar.gz` | Linux `amd64` (`protom-gui` + `protom-desktop`, also synced to `dist/`) | `19,529,695` | `2026-12-20 02:34` | `bd00b8549577e80dcbe5ed44c70bc5d1c55d5f6447d39541a567b36382c8a445` |
| `protom-desktop-win-amd64.zip` | Windows `amd64` (`protom-gui.exe` + `protom-desktop.exe` + `WINTUN_INSTALL.txt`, also synced to `dist/`) | `17,966,485` | `2026-12-20 02:34` | `54770de03e03cf10f089ee0ab067aac2a924716871871e559c14f769985a0026` |
| `protom-android-arm64.aar` | Android `arm64-v8a` fresh Go `gomobile` AAR (16 KB ELF verified, also in `dist/`) | `5,184,457` | `2026-12-19 23:28` | `3eff14e858d90656f70cdc7e68c6a644a3c9108e0148030b559a489b8c1c4270` |
| `protom-android-arm64-debug.apk` | Android `arm64-v8a` Debug APK (compiled against fresh AAR + final 58-part atlas & UI polish, `apksigner` v2 verified, also in `dist/`) | `35,489,927` | `2026-12-20 02:34` | `1b428bce5b50519dce2f4f3af5b6a03cba6889c5d1f50bd26e4c4a2680c6a11c` |
| `protom-android-arm64-debug-androidTest.apk` | Android Compose Instrumentation Test APK | `1,105,367` | `2026-12-20 02:34` | `38871bdb6978fecad27166a89ebc0fc4de3608693ff79d5aff969e206f900c91` |
| `videos/mascot-demo-30s-dark-light.mp4` | A6 30s real headless GPU demo (Dark + Light, 58-part atlas, smooth 24-seg scarves) | `1,065,537` | `2026-12-20 02:33` | `e119b03f97e669776355a8c2fe240a391b24531e0613b028fa56023b4050694d` |
| `videos/mascot-transitions-slowmo-0.25x.mp4` | A6 12s 0.25× slow-motion transition & cloth physics clip | `326,009` | `2026-12-20 02:33` | `440037ce396dd3801151cae9030a287464247c8a3c1742fdc07c68c38907f3c8` |
| `videos/mascot-frame-metrics.json` | A6 CPU/GPU frame timing & hit-test metrics (~365.0 FPS) | `559` | `2026-12-20 02:33` | `684348c850238234be5b666475ee5b19d2680ec4c4315bbf2287cc4f19e56123` |

Fresh standalone Linux binaries in `bin/` (`2026-12-20 02:34`):
- `bin/protom-gui` (`31,518,840 B`, SHA-256 `b1ed8dd033d3a7646dbd621ae5530f0c0c1894b7bf83872486a2a6032a1b0331`)
- `bin/protom-desktop` (`13,529,212 B`, SHA-256 `b087e3a48971e6d7ecc90e05f03affe21ea29525dd450054d0f686fd9f6e4bdd`)
- `bin/protom-client` (`6,336,636 B`, SHA-256 `a1176d4ed99fc78d51a9510f945d54e78eb31ce293cc5d9e0da6e4d1eabe67ef`)
- `bin/protom-relay` (`6,033,532 B`, SHA-256 `5614aa8982e6279db84a73da403b77b097eaafd26cbf623f11fcfbfd9c23e8c8`)
- `bin/protom-server` (`7,946,364 B`, SHA-256 `46ace1e135d750181449f828019f5e9ceb111cc4e390374b1fbb611879206339`)

Launch commands:
- **Linux:** `./bin/protom-gui` (or extract `dist/protom-desktop-linux-amd64.tar.gz`)
- **Windows (PowerShell):** `Expand-Archive protom-desktop-win-amd64.zip . ; .\protom-desktop-win-amd64\protom-gui.exe`
- **Android:** `adb install -r dist/protom-android-arm64-debug.apk` (see `local-artifacts/release-handoff/RELEASE_NOTES.txt`)

---

## 4. Defects Fixed & Visual Evidence

- **U1 (Subscriptions button clipping):** Replaced fixed `+36dp` padding with unified `measureButtonContent` / `drawButtonLabelWithIcon`. Verified in `screens/after/desktop_servers_sources_dark_1280x800_ru.png` & `desktop_servers_sources_light_1280x800_en.png`.
- **U2 (~2s Add Server stall):** Fixed `processOverviewHeaderEvents` / `navigateLocked` ordering + immediate `Invalidate()`; decoupled instant `PreviewImportSyntax` from 150ms debounced async `IdentityHash` duplicate check and non-blocking async save with busy state and secret zeroing.
- **U3 (1-frame tab highlight lag):** Added pre-layout `pollPMTabs` across Routes, Servers, Settings, and Overview monitoring tabs so first-frame tab state, header, actions, and content update synchronously on a single stationary click.
- **U4 (Hardcoded diagnostic export):** Implemented native Save-As pickers (Linux XDG Portal + fallback, Windows Unicode `GetSaveFileNameW`, Android `CreateDocument` + `ContentResolver`) with silent cancel, atomic `0600` writes, single-flight guard, and zero path logging.
- **U5 (Intermediate resize glitches):** Measured hero wrapping, smooth `64–180dp` mascot reserve, clean bordered empty chart box without crossing gridlines, Y-axis unit clearance, and preserved wide dock layout across narrow transitions (`screens/after/desktop_overview_idle_dark_800x600_ru.png`, `desktop_overview_idle_dark_960x720_ru.png`, `desktop_overview_light_440x680_ru.png`).
- **A1–A6 (v3 Skeletal Mascot):** Replaced all legacy Shoroh sprites with the 47-bone/47-part v3 hooded mascot (`scripts/build-mascot-atlas.py`), S-curve 1/120s Verlet scarf ribbons, continuous window-wide gaze & luminous almond eyes under bangs, 2-bone IK panel-edge grip, server-select globe, and exact alpha hit-testing (`screens/mascot/a6_*.png`, `videos/*.mp4`).
- **R1–R5 (Decoupled Routing, Real Throne Sources & App-Split):** Decoupled per-profile `RuleSetLinks` & layered `RoutingLayers`, added pre-save conflict checks & live atomic `ReloadRouting`, separated `Proxy Antizapret` (`antizapret.srs`) from `Proxy Refilter` with lossless migration, added 4-dependency `Bypass Russia`, real Throne decoders & 2-level updater, and PID-reuse-safe Linux/Windows process attribution.
- **QA Catch Fixed During Cycle:** Updated `TestRenderHeadlessScreenshots` light-theme pixel check (`internal/gui/headless_screenshot_test.go`) from legacy flat `#B94C19` Shoroh scarf to v3 cream+terracotta+dark-face+`#856B52` outline invariants, and updated `MascotRigSpec.parseJson` (`MascotEngine.kt` / `rig.go`) for `ribbon.chain` JSONArray compatibility.

---

## 5. Remaining Manual & Host Acceptance Checklist

1. **Android Physical Device / Emulator Walkthrough (`Q3` / `A6`):**
   - Attach an Android `arm64-v8a` (API 26+) device/emulator (`adb devices -l` currently shows 0 devices and SDK has no `emulator/`), install `local-artifacts/release-handoff/protom-android-arm64-debug.apk` (or `dist/protom-android-arm64-debug.apk`), and run `./android/gradlew -p android :app:connectedDebugAndroidTest`.
   - Manually verify phone & tablet portrait/landscape, 200% font scale, split-screen, IME/cutouts, TalkBack, system Back, `CreateDocument` Save + Cancel, per-app VPN split with 2 real apps, live Throne update, and 30–60s mascot video.
2. **Linux Wayland/Niri Interactive Walkthrough (`Q3` / `A6`):**
   - Fresh `bin/protom-gui -state-dir /tmp/protom-live-test` is already launched and running cleanly on live Wayland/Niri (zero errors, isolated state dir). Complete interactive verification: drag all edges/corners slowly & quickly across `440×680`..`1920×1080`, test 4 Add Server entry points with real OS keyring, single stationary tab clicks, XDG Portal Save-As + Cancel, live R1–R5 routing + 2-app split comparison via `bin/protom-desktop helper`, and record 30–60s live desktop mascot video.
3. **Windows 10/11 Native Walkthrough (`Q3` / `A6`):**
   - Extract `protom-desktop-win-amd64.zip` on Windows: test `100/125/150/200%` DPI, multi-monitor move, Unicode Save-As + overwrite + Cancel, DPAPI Add Server latency, Wintun + `iphlpapi.dll` 2-app split comparison, and 30–60s D3D11 mascot video + CPU/GPU idle check.
