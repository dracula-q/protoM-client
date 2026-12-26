# Иконки protoM

Единый визуальный мастер — `brand/protom-signal.svg` (утверждённый знак M2: цельная наклонная M, графитовый фон, янтарно-кремовый знак). Файл хранится в репозитории без изменений; Linux-пакет кладёт его SVG-копией, а Windows- и Android-иконки детерминированно строятся из него. Маскот, внутренняя графика, уведомления и существующие иллюстрации не затрагиваются.

Идентификатор приложения и launcher-файла — `dev.protom.client`:
- Gio `app.ID` (Wayland `app_id`, X11 `WM_CLASS`) — `dev.protom.client`; задаётся в `cmd/protom-gui/identity.go` и дополнительно через `-X gioui.org/app.ID=dev.protom.client` в `scripts/build-clients.sh`.
- `.desktop`: `brand/dev.protom.client.desktop`, `Icon=dev.protom.client`, `StartupWMClass=dev.protom.client`, запуск только `protom-gui`.

## Linux

`scripts/build-clients.sh` собирает `protom-desktop-linux-amd64.tar.gz`, внутри:
- `protom-gui`, `protom-desktop`, лицензии, пример конфигурации;
- `share/applications/dev.protom.client.desktop`;
- `share/icons/hicolor/scalable/apps/dev.protom.client.svg` — побайтовая копия мастера;
- `install.sh` (`scripts/install-linux.sh`).

Установка без root, для текущего пользователя:
```sh
./install.sh
```
Скрипт раскладывает файлы в `${XDG_BIN_HOME:-$HOME/.local/bin}` и `${XDG_DATA_HOME:-$HOME/.local/share}`, копируя (без симлинков) бинарники, SVG и `.desktop` с абсолютным путём к установленному `protom-gui` в `Exec`/`TryExec`. Обновление идемпотентно и атомарно: временный файл создаётся в целевом каталоге и заменяется через `rename`, поэтому работающий процесс и прежние данные не страдают. Запуск из Noctalia и других лаунчеров идёт по `.desktop` и hicolor SVG. При необходимости обновляется только кэш hicolor.

Удаление:
```sh
./install.sh --uninstall
```
Удаляются только установленные `protom-gui`, `protom-desktop`, `.desktop` и SVG. Профили, настройки, состояние, автостарт и прочие данные пользователя в `$XDG_CONFIG_HOME/protom`, `$XDG_DATA_HOME/protom` и т.п. не трогаются.

## Windows

Генератор `scripts/generate-icons.py` использует только стандартную библиотеку Python 3, `rsvg-convert` и ImageMagick (`magick` или `convert`); mingw/Windows SDK не нужны:
```sh
python3 scripts/generate-icons.py windows \
  --syso cmd/protom-gui/rsrc_windows_amd64.syso \
  --syso cmd/protom-desktop/rsrc_windows_amd64.syso \
  --ico protom.ico
python3 scripts/generate-icons.py verify-ico protom.ico
python3 scripts/generate-icons.py verify-pe protom-gui.exe protom-desktop.exe
```
Генерируется multi-size ICO: 16, 20, 24, 32, 40, 48, 64, 128 (32-бит DIB + AND-маска) и 256 (PNG). `.syso` — детерминированный AMD64 COFF-объект с секцией `.rsrc`: `RT_GROUP_ICON` id=1 и `RT_ICON` id=1..9, нулевые временные штампы, фиксированный порядок, ADDR32NB-релокации для RVA. Отслеживаемые `cmd/protom-gui/rsrc_windows_amd64.syso` и `cmd/protom-desktop/rsrc_windows_amd64.syso` обеспечивают иконки и при обычном `go build`; `scripts/build-clients.sh` заново генерирует `.syso`/`protom.ico` во временный каталог и подключает их через Go `-overlay`, не меняя рабочее дерево. `protom.ico` также кладётся в Windows-архив.

## Android

Адаптивные слои — векторные XML, сгенерированные из мастера:
```sh
python3 scripts/generate-icons.py android --write
python3 scripts/generate-icons.py android --check
```
- `drawable/ic_launcher_background.xml` — полноразмерный фон 108×108dp с линейным градиентом мастера `#302d2d → #100f12` (x2=0.28, y2=1); скруглённая рамка мастера не нужна, форму задаёт маска лаунчера.
- `drawable/ic_launcher_foreground.xml` — три исходных контура M с исходными линейными градиентами (`#ffe394/#ffab49/#ff5024`, `#ff9848/#c03116`, `#fffcf4/#ffeaca/#ffba73`), равномерно масштабированные на 0.53 и отцентрированные в viewport 108×108 (центр знака 54;54). Контур занимает 53×34.45dp (x 27.5…80.5, y 36.775…71.225), максимальный радиус от центра ≈31.61dp, что укладывается в безопасный круг 66dp (радиус 33dp) с запасом ≈1.39dp для круглых, squircle, скруглённо-квадратных и teardrop-масок.
- `drawable/ic_launcher_monochrome.xml` — белый силуэт M для themed icons Android 13+.
- `mipmap-anydpi-v26/ic_launcher.xml` и `ic_launcher_round.xml` ссылаются на background/foreground/monochrome. `minSdk=26`, поэтому legacy PNG-фолбэк не требуется; `applicationId` остаётся `dev.protom.client`.

`build-clients.sh` перед сборкой проверяет `android --check`; готовые XML отслеживаются в Git, поэтому Gradle-сборка не требует генерации на лету. На Ubuntu 24.04 (GitHub Actions) доступны python3, rsvg-convert и ImageMagick; для Android-проверки достаточно `aapt2`/Gradle.

## Превью и проверка

`python3 scripts/generate-icons.py preview --out-dir <каталог>` создаёт растры мастера, контактный лист размеров Windows, ICO и превью Android-слоёв и масок (круг, скруглённый квадрат, squircle, teardrop). Генератор, `.syso` и Android XML не содержат личных путей и временных файлов; проверки PE-ресурсов и ICO встроены в `generate-icons.py`.
