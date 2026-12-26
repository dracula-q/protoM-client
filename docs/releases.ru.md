# Релизы клиентов protoM

Автоматическая публикация выполняется workflow
`.github/workflows/release.yml` в `dracula-q/protoM-client` (ветка `main`).

## Триггер, версии и Android

- Workflow запускается на `push` в `main` и через `workflow_dispatch`; job
  дополнительно требуют `refs/heads/main`, поэтому запуск с другой ветки или
  тега ничего не публикует.
- Тег релиза: `v1.0.<github.run_number>`. Он же задаёт Android
  `versionName = 1.0.<run_number>` и `versionCode = 1 + <run_number>`: старый
  `versionCode=1` остаётся базовой точкой, значения монотонны, а retry того же
  запуска использует тот же `run_number`, тег и `versionCode`.
- Gradle читает `PROTOM_VERSION_CODE` и `PROTOM_VERSION_NAME` из окружения
  (`clients/android/app/build.gradle.kts`); без переменных сохраняются
  значения по умолчанию `1`/`1.0.0`. Подпись в Gradle не настраивается.
- Повторный запуск на том же SHA переиспользует существующий тег/релиз;
  существующий тег на другом коммите не переставляется. Старые релизы и теги
  не удаляются.

## Сборка, подпись и состав релиза

Job `build` (`contents: read`) выполняет:

1. Go 1.27.5, `GOWORK=off`, `go vet ./...` и `go test ./...`.
2. `bash scripts/build.sh <version> <out>` — 5 CLI-архивов (Linux/Windows/
   Android).
3. `bash scripts/build-clients.sh <out>` — desktop Linux, desktop Windows и
   `protom-android-arm64.aar` (с иконками/ресурсами из скрипта).
4. `bash scripts/ci-android.sh build-unsigned <out>` — Gradle
   `:app:assembleRelease` без ключей и без keystore-переменных; берётся только
   `app-release-unsigned.apk` для `arm64-v8a`.
5. `bash scripts/ci-release.sh collect` — собирает релизные архивы и
   unsigned APK в artifact; debug APK и промежуточные файлы исключаются.

Job `publish` (`contents: write`) скачивает artifact, затем отдельным шагом
`bash scripts/ci-android.sh sign` выравнивает APK (`zipalign -P 16 4`) и
подписывает `apksigner` из Android build-tools (`PKCS12`, alias `protom`,
keypass = storepass), проверяет подпись, 16 KB alignment и наличие
`lib/arm64-v8a/libgojni.so`. Затем `bash scripts/ci-release.sh stage` кладёт
в релиз CLI-архивы, desktop-архивы, AAR и `protom-android-arm64-release.apk`
и формирует единый `SHA256SUMS` на все релизные файлы. Публикация идёт через
черновик: поиск релиза по точному тегу в `gh api --paginate repos/.../releases`
(черновик не возвращается `GET /releases/tags/<tag>`), чтение по `id`,
загрузка, сверка удалённых имён/размеров/дайджестов, повторная проверка
`main == GITHUB_SHA`, затем `gh release edit --draft=false --latest`.
Так частичный набор файлов не становится публичным. `SHA256SUMS` проверяется
командой `sha256sum -c SHA256SUMS`; debug/unsigned/keystore в релиз не
попадают.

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

- Версия SDK меняется в `go.mod` и `go.sum`; workflow не хардкодит `v0.1.4`,
  а берёт точный тег из `go.mod` и проверяет хеши перед сборкой.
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
- Единый клиентский релизный номер `PROTOM_VERSION_NAME=1.0.<run_number>`
  прошивается в Desktop (`internal/appversion.Version` через ldflags) и Android
  (`BuildConfig.VERSION_NAME`); сравнение обновлений идёт с этим номером, а не с
  версией SDK. GUI и Android при запуске показывают немодальную верхнюю шторку
  обновления (slide+fade, автоскрытие ~8 с, один раз на версию за сеанс, установка
  только по нажатию после проверки `SHA256SUMS`); ручная проверка и CLI сохранены.
