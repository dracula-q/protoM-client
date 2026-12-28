# protoM clients

[Русский](README.md)

This public repository contains the Linux, Windows and Android apps for `dracula-q/protoM-client` (branch `main`, Go module `github.com/dracula-q/protoM-client`): the command-line client, the desktop GUI and helper, and the Android app and Go bridge. Protocol and server code live in `github.com/dracula-q/protoM`; the SDK version is pinned in `go.mod` and `go.sum` without `replace`.

The server, VPS installation and the fast update command for an installed server are described in the [protoM README](https://github.com/dracula-q/protoM/blob/main/README.en.md#fast-update-of-an-installed-server).

## Build

Use Go 1.27.4 or newer. Once the pinned SDK version is published, a clone of this repository and normal module access are enough to build the command-line client.

```sh
go build ./cmd/protom-client
bash scripts/build-cli.sh
```

Use `bash scripts/build-clients.sh` for desktop packages and Android. The Linux GUI needs CGO and system graphics libraries. Windows TUN uses Wintun; local and system proxies do not. Android requires JDK 21, the Android SDK/NDK and `gomobile`: the script builds `protom.aar` before the APK. See the [client guide](docs/clients.md), [toolchain versions](scripts/versions.env) and [design system](docs/design-system.md).

## Installing release builds

The `dracula-q/protoM-client` repository is public: releases and files can be downloaded without an account or token. The URL `/releases/latest/download/<file>` serves a file from the latest published release. For example, on Linux amd64:

```sh
curl -fsSL -o SHA256SUMS https://github.com/dracula-q/protoM-client/releases/latest/download/SHA256SUMS
curl -fsSL -o protom-desktop-linux-amd64.tar.gz https://github.com/dracula-q/protoM-client/releases/latest/download/protom-desktop-linux-amd64.tar.gz
grep -E '  protom-desktop-linux-amd64\.tar\.gz$' SHA256SUMS | sha256sum -c -
```

For another file, substitute its name in both `curl` commands and in `grep`; the release page lists all files. If GitHub CLI is already configured, you can use `gh release download --repo dracula-q/protoM-client --pattern '<release-file>'` instead of `curl`.

- **Linux amd64 (GUI and CLI):** unpack `protom-desktop-linux-amd64.tar.gz` and run `./protom-desktop-linux-amd64/install.sh` (no root). It installs `protom-gui`, `protom-desktop`, the `.desktop` entry and `dev.protom.client` SVG icon into per-user XDG directories; the launcher uses an absolute path to the installed GUI, so it appears in Noctalia and other launchers via `.desktop` without depending on PATH. Remove with `install.sh --uninstall`; profiles and settings are preserved. See [docs/icons.ru.md](docs/icons.ru.md). The GUI needs system EGL/GLES/Vulkan and X11/Wayland libraries at runtime.
- **Windows amd64:** download the ready standalone GUI `protom-gui.exe` (no mandatory sidecars; for TUN place the official amd64 `wintun.dll` next to the exe or pass its path via `-wintun-dll`; local and system proxy modes work without Wintun or administrator rights). For the full bundle with the `protom-desktop.exe` CLI, example config and Wintun notes, unpack `protom-desktop-win-amd64.zip` into a dedicated directory. Both support auto-update.
- **Android arm64:** install the signed `protom-android-arm64-release.apk` (Android 8.0+, arm64-v8a). Debug and unsigned APKs are development artifacts. `protom-android-arm64.aar` is included for embedding the bridge in other apps.
- **CLI:** `protom-client-linux-amd64.tar.gz`, `protom-client-linux-arm64.tar.gz`, `protom-client-win-amd64.zip`, `protom-client-win-arm64.zip` and `protom-client-android-arm64.zip` (Termux) contain the static binary and example config.
- **Checksums:** every release file is listed in `SHA256SUMS`; verify with `sha256sum -c SHA256SUMS`.

## Checks

Run the Go checks from the repository root:

```sh
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

Run the Android JVM unit tests after building `android/app/libs/protom.aar` (for example with `scripts/build-clients.sh` or `gomobile bind`) in a prepared copy with JDK 21 and the Android SDK:

```sh
cd android && ./gradlew :app:testDebugUnitTest
```

Full Android builds, release CLI/desktop builds, E2E and integration checks are performed separately.

## Develop both repositories locally

With sibling `protoM` and `protoM-client` clones, run `go work init ./protoM ./protoM-client` from their common parent (or `go work use ./protoM ./protoM-client` inside an existing workspace). This makes the app use your local SDK checkout. The `go.work` file stays outside both repositories. For the version pinned in `go.mod`, you can add an explicit workspace override: `go work edit -replace=github.com/dracula-q/protoM@v1.0.0=./protoM`.

An alternative without editing `go.mod` is a local Go file proxy built from the exact SDK tree (the version stays pinned in `go.mod` without `replace`):

```sh
GOPROXY="file:///path/to/sdkproxy,$(go env GOPROXY)" go build ./cmd/protom-client
```

The checksums in `go.sum` remain verified; disabling `GOSUMDB=off` is not needed. Other dependencies are fetched normally. When the local proxy serves an SDK version not yet available from the public Go proxy, set `GONOSUMDB=github.com/dracula-q/protoM`: `gomobile bind` creates a temporary module without the repository `go.sum` and otherwise asks the public checksum database. This exemption applies only to the SDK module; after the tag is published, normal module resolution works without it.

The build depends on the protocol SDK at compile time: Go fetches `github.com/dracula-q/protoM` at the release tag (or from a local workspace/proxy). At runtime the installed client connects to a running server over the network; no shared files are needed. `bash scripts/e2e.sh` builds the client here and the server and relay from the SDK module. An installed client needs an account link from a running server. Do not commit credentials or live client configurations.

## Updates, signing and releases

- Update checks default to public `dracula-q/protoM-client` releases via the GitHub API (`/releases/latest`) without an embedded token; no GitHub login or token is required. Users may configure their own `update_repo` or `update_endpoint` in settings; saved values are preserved. Manual downloads use direct `/releases/latest/download/<file>` URLs or `gh` (when GitHub CLI is configured).
- Non-modal update notice: on GUI or Android startup (when `auto_update_check` is on, the version is not skipped and a check finds an update) a compact curtain slides in at the top for ~8 seconds with a gentle slide/fade animation. It takes no focus, has no backdrop and does not block work; dismissing it is optional. On Desktop the main Overview screen keeps an in-flow “Update available · vX” banner with an explicit “Update to vX” action opening Settings → Updates after the curtain hides; it fits narrow windows, never covers charts, and is hidden for the session on dismiss. Startup checks run even with a recent `last_update_check` (<6h) because the in-memory cache is empty, then repeat every 6h; disabling auto-checks suppresses requests and the banner while manual checking in settings/CLI (`protom-desktop update check`/`apply`) remains available. Each version is announced once per session; RU/EN, theme, scale and reduced motion are respected. Network failures, HTTP errors and no-update results stay silent and never appear in the notice. The Install button triggers only the existing download with `SHA256SUMS` and trusted-URL verification on an explicit click: Android opens the system installer, Desktop applies the update and offers Restart only when clicked (an active VPN is not stopped automatically). The CLI does not draw the notice. The unified client release number `PROTOM_VERSION_NAME` is injected into Desktop and Android `BuildConfig.VERSION_NAME`; Desktop TUN MTU (`Settings → Network & protection`, default 1400, range 576–65535) applies on the next TUN connection and is passed through the Linux helper/Windows; see [docs/clients.md](docs/clients.md#updates-signing-and-releases).
- A push to `main` runs `.github/workflows/release.yml`: tag `v1.0.<github.run_number>`, Android `versionName=1.0.<run_number>` and `versionCode=1+<run_number>`, CLI/desktop/AAR, standalone `protom-gui.exe` and unsigned release APK builds. The publish job signs the APK with `ANDROID_KEYSTORE_BASE64`/`ANDROID_KEYSTORE_PASSWORD` secrets, creates a unified `SHA256SUMS`, and makes the draft public only after asset and `main` freshness checks. File purposes, version schemes and checks are described in [docs/releases.ru.md](docs/releases.ru.md).

[GPLv3](LICENSE) · [Third-party licenses](THIRD_PARTY_LICENSES.md)
