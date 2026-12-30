# Релизы клиентов protoM

Автоматическая публикация выполняется workflow
`.github/workflows/release.yml` в `dracula-q/protoM-client` (ветка `main`).

## Версии: почему они разные

- Начиная с запуска GitHub Actions №16, клиентский тег имеет вид
  `v1.1.<run_number − 16>`. Предыдущая ветка версий закончилась на
  №15: `v1.0.15` (Android-код 16). №16 выпускает `v1.1.0` (код 17),
  №17 — `v1.1.1` (код 18). Android получает имя версии без префикса `v`;
  код по-прежнему равен `run_number + 1`, поэтому обновление не требует
  удаления установленного релиза.
- SDK `github.com/dracula-q/protoM` версионируется отдельно в своём репозитории.
  Ранее его workflow выпускал `v0.1.<patch>` (`v0.1.0`…`v0.1.5`; на GitHub также
  остались ранние не-semver теги `v1.0`/`v1.2`). Выпущен семантический тег
  `v1.0.0` (далее `v1.0.<patch>`) без изменения wire/SDK API.
  В `clients/go.mod` и `clients/go.sum` закреплён `v1.0.0`.
- Старый клиентский тег `v1.0.2` не конфликтует с `v1.0.4`: оба — корректный
  semver, `versionCode`/`run_number` монотонны. Существующие теги на другом
  коммите никогда не переставляются.

## Триггер, версии и Android

- Workflow запускается на `push` в `main` и через `workflow_dispatch`; job
  дополнительно требуют `refs/heads/main`, поэтому запуск с другой ветки или
  тега ничего не публикует.
- Проверить версию без сборки и публикации: `bash scripts/ci-release.sh version 16`.
  Команда выводит имя, Android-код и тег; сборочный job отдаёт вычисленный
  тег в publish, который дополнительно сверяет его с номером запуска.
- Gradle читает `PROTOM_VERSION_CODE` и `PROTOM_VERSION_NAME` из окружения
  (`clients/android/app/build.gradle.kts`); без переменных сохраняются
  значения по умолчанию `1`/`1.0.0`. Подпись в Gradle не настраивается.
- Повторная **попытка того же запуска** сохраняет номер, тег и код. Новый
  ручной запуск даже для того же SHA получает новый номер. Существующий тег
  на другом коммите не переставляется, старые релизы и теги не удаляются.
- Маскот относится только к Desktop. Сборка Android не зависит от маскота:
  `scripts/build-mascot-atlas.py` пишет только Desktop-ассеты, а
  `build-clients.sh` и `ci-android.sh` проверяют, что APK не содержит
  `assets/mascot/`.

## Сборка, подпись и состав релиза

Job `build` (`contents: read`) выполняет:

1. Go 1.27.5, `GOWORK=off`, `go vet ./...` и `go test ./...`.
2. `bash scripts/build.sh <version> <out>` — 5 CLI-архивов (Linux/Windows/
   Android).
3. `bash scripts/build-clients.sh <out>` — desktop Linux архив, desktop Windows
   zip, самостоятельный `protom-gui.exe` (Windows amd64 GUI) и
   `protom-android-arm64.aar` (с иконками/ресурсами из скрипта); маскот в
   Android не участвует.
4. `bash scripts/ci-android.sh build-unsigned <out>` — Gradle
   `:app:assembleRelease` без ключей и без keystore-переменных; берётся только
   `app-release-unsigned.apk` для `arm64-v8a`.
5. `bash scripts/ci-release.sh collect` — собирает релизные архивы, включая
   `protom-gui.exe`, и unsigned APK в artifact; debug APK и промежуточные файлы
   исключаются.

Job `publish` (`contents: write`) скачивает artifact, затем отдельным шагом
`bash scripts/ci-android.sh sign` выравнивает APK (`zipalign -P 16 4`) и
подписывает `apksigner` из Android build-tools (`PKCS12`, alias `protom`,
keypass = storepass), проверяет подпись, 16 KB alignment, наличие
`lib/arm64-v8a/libgojni.so` и отсутствие `assets/mascot/`. Затем
`bash scripts/ci-release.sh stage` кладёт в релиз CLI-архивы, desktop-архивы,
`protom-gui.exe`, AAR и `protom-android-arm64-release.apk` и формирует единый
`SHA256SUMS` на все релизные файлы. Публикация идёт через черновик: поиск
релиза по точному тегу в `gh api --paginate repos/.../releases` (черновик не
возвращается `GET /releases/tags/<tag>`), чтение по `id`, загрузка, сверка
удалённых имён/размеров/дайджестов, повторная проверка `main == GITHUB_SHA`,
затем `gh release edit --draft=false --latest`. Так частичный набор файлов не
становится публичным. `SHA256SUMS` проверяется командой
`sha256sum -c SHA256SUMS`; debug/unsigned/keystore в релиз не попадают.

### Назначение файлов релиза

| Файл | Платформа | Назначение |
|---|---|---|
| `protom-gui.exe` | Windows amd64 | Готовый самостоятельный GUI-клиент одним файлом. Локальный/системный прокси работают без доп. файлов и прав администратора; для TUN положите официальный `wintun.dll` рядом с exe (или укажите `-wintun-dll`). TUN-helper поднимается самим exe через UAC. |
| `protom-desktop-win-amd64.zip` | Windows amd64 | Полный комплект: `protom-gui.exe`, `protom-desktop.exe` (CLI/TUN helper), пример конфига, иконка, лицензия и памятка по Wintun. Его же использует автообновление. |
| `protom-desktop-linux-amd64.tar.gz` | Linux amd64 | GUI `protom-gui` + CLI `protom-desktop` + `install.sh` + `.desktop` + SVG-иконка. Установка без root: `./protom-desktop-linux-amd64/install.sh`. |
| `protom-android-arm64-release.apk` | Android arm64-v8a | Подписанный release APK (Android 8.0+). |
| `protom-client-linux-amd64.tar.gz`, `protom-client-linux-arm64.tar.gz` | Linux | Минимальный статический консольный `SOCKS5`/`HTTP`-клиент + пример конфига. |
| `protom-client-win-amd64.zip`, `protom-client-win-arm64.zip` | Windows | Тот же консольный клиент для Windows. |
| `protom-client-android-arm64.zip` | Android Termux | Консольный клиент для Termux. |
| `protom-android-arm64.aar` | Android | Go-мост для встраивания в сторонние Android-приложения. |
| `SHA256SUMS` | все | Единые контрольные суммы SHA-256 всех файлов релиза. |

Автообновление сохраняет выбор ассетов: Windows GUI/CLI обновляются из
`protom-desktop-win-amd64.zip` (внутри есть `protom-gui.exe`/`protom-desktop.exe`),
Linux — из `protom-desktop-linux-amd64.tar.gz`, Android — из
`protom-android-arm64-release.apk`. Имя самостоятельного `protom-gui.exe`
намеренно не содержит токенов `win`/`amd64`, поэтому updater его не выбирает
вместо zip; при этом запуск из standalone exe также обновляется корректно,
потому что цель извлечения из zip называется `protom-gui.exe`.

## Порядок и concurrency

Сборочный job отменяет устаревшие сборки (`cancel-in-progress: true`).
Публикующий job сериализован (`cancel-in-progress: false`), в начале проверяет
свежесть SHA относительно `main` (устаревший запуск не скачивает артефакт, не
подписывает и не публикует) и повторяет проверку перед финальной публикацией.

## Секреты

- `PROTOM_SDK_DEPLOY_KEY` — read-only SSH deploy key к `dracula-q/protoM`.
  Передаётся только в отдельный `actions/checkout` с
  `persist-credentials: false` по точному тегу из `go.mod` в скрытый каталог
  `.ci-sdk/protoM` вне пакетов `go test ./...`; в workflow заранее закреплён
  SSH-ключ `github.com` в `known_hosts`. Ключ не попадает в
  исходники, `.git/config`, artifact или кэши; локальная копия SDK используется
  Go через временный `GIT_CONFIG_GLOBAL` с `file://` `insteadOf`
  (`GOPRIVATE=github.com/dracula-q/protoM`, `go.sum` не отключается), затем
  временный git config удаляется. `scripts/ci-sdk.sh check` подтверждает, что
  `go list` и кэш модулей после `gomobile`/Gradle видят тот же модуль и хеш.
- `ANDROID_KEYSTORE_BASE64` (PKCS12) и `ANDROID_KEYSTORE_PASSWORD` доступны
  только шагу `sign` в job публикации; alias `protom`, keypass совпадает с
  storepass. Gradle эти переменные не получает (скрипт дополнительно
  отказывается запускаться при их наличии), временный keystore удаляется.
- `GITHUB_TOKEN` используется только в job `publish` (`GH_TOKEN` на шагах
  проверки свежести и публикации); в build job его нет.

## Обновления и разделение репозиториев

- Версия SDK меняется в `go.mod` и `go.sum`; workflow не хардкодит конкретный
  тег, а берёт точный тег из `go.mod` и проверяет хеши перед сборкой.
  `ci-sdk.sh version`/`verify` проверяют закреплённые тег и суммы.
- Версии Android/NDK/build-tools/Gradle/gomobile задаются в
  `scripts/versions.env`, Go — в workflow. Действия закреплены по SHA из
  закреплённого набора (комментарии `# vX.Y.Z`); обновляйте SHA и комментарий
  вместе.
- `dracula-q/protoM` публикует сервер/релиз SDK, `dracula-q/protoM-client` —
  клиентские сборки. Клиентский релиз не изменяет серверный репозиторий и
  использует только read-only доступ к SDK.
- Проверка обновлений в клиенте по умолчанию использует
  `dracula-q/protoM-client` через GitHub API (`/releases/latest`) без встроенного
  токена; пока репозиторий приватный, анонимный запрос ограничен (часто 404), а
  после открытия источникам служит публичный `dracula-q/protoM-client/releases/latest`.
  Пользовательские `update_repo` и `update_endpoint` сохраняются.
- Единый клиентский релизный номер `PROTOM_VERSION_NAME`
  прошивается в Desktop (`internal/appversion.Version` через ldflags) и Android
  (`BuildConfig.VERSION_NAME`); сравнение обновлений идёт с этим номером, а не с
  версией SDK. GUI и Android при запуске показывают немодальную верхнюю шторку
  обновления (slide+fade, автоскрытие ~8 с, один раз на версию за сеанс, установка
  только по нажатию после проверки `SHA256SUMS`); ручная проверка и CLI сохранены.
