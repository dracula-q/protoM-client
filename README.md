# Клиенты protoM

[English](README.en.md)

Отдельный публичный репозиторий приложений для Linux, Windows и Android: `dracula-q/protoM-client` (ветка `main`), Go-модуль `github.com/dracula-q/protoM-client`. Здесь находятся консольный клиент, настольный интерфейс и утилита `protom-desktop`, Android-приложение и его Go-мост. Формат протокола и сервер относятся к модулю `github.com/dracula-q/protoM`, версия которого закреплена в `go.mod` и `go.sum` без `replace`.

Сервер, установка на VPS и быстрая команда обновления установленного сервера описаны в [README protoM](https://github.com/dracula-q/protoM/blob/main/README.md#быстрое-обновление-установленного-сервера).

## Сборка

Требуется Go 1.27.4 или новее. После публикации указанной версии SDK достаточно этого репозитория и обычного доступа Go к зависимостям.

```sh
go build ./cmd/protom-client                 # консольный клиент
bash scripts/build-cli.sh                    # архивы консольного клиента
```

Для настольных сборок и Android используйте `bash scripts/build-clients.sh`. Linux GUI нужен CGO и системные графические библиотеки. Windows TUN использует Wintun; локальный и системный прокси работают без него. Для Android нужны JDK 21, Android SDK/NDK и `gomobile`: скрипт сначала собирает `protom.aar`, затем APK. См. [инструкцию для клиентов](docs/clients.ru.md), [параметры инструментов](scripts/versions.env) и [дизайн-систему](docs/design-system.md).

## Установка готовых сборок

Репозиторий `dracula-q/protoM-client` публичный: релизы и файлы скачиваются без учётной записи и токена. Ссылка `/releases/latest/download/<файл>` отдаёт файл последнего опубликованного релиза. Например, для Linux amd64:

```sh
curl -fsSL -o SHA256SUMS https://github.com/dracula-q/protoM-client/releases/latest/download/SHA256SUMS
curl -fsSL -o protom-desktop-linux-amd64.tar.gz https://github.com/dracula-q/protoM-client/releases/latest/download/protom-desktop-linux-amd64.tar.gz
grep -E '  protom-desktop-linux-amd64\.tar\.gz$' SHA256SUMS | sha256sum -c -
```

Для другого файла подставьте его имя в обоих запросах `curl` и в `grep`; список файлов опубликован на странице релизов. Если GitHub CLI уже настроен, вместо `curl` можно использовать `gh release download --repo dracula-q/protoM-client --pattern '<файл-из-релиза>'`.

- **Linux amd64 (GUI и CLI):** распакуйте `protom-desktop-linux-amd64.tar.gz` и выполните `./protom-desktop-linux-amd64/install.sh` (без root). Установщик кладёт `protom-gui`, `protom-desktop`, `.desktop` и SVG-иконку `dev.protom.client` в пользовательские XDG-каталоги; ярлык с абсолютным путём находится в Noctalia и других лаунчерах по `.desktop`, отдельный вход в PATH не требуется. Удаление — тем же `install.sh --uninstall`, данные профилей и настроек сохраняются. Подробнее: [docs/icons.ru.md](docs/icons.ru.md). Для запуска GUI нужны системные EGL/GLES/Vulkan и X11/Wayland библиотеки.
- **Windows amd64:** скачайте готовый самостоятельный GUI `protom-gui.exe` (обязательных sidecar нет; для TUN положите официальный `wintun.dll` `amd64` рядом с exe или укажите путь через `-wintun-dll`; локальный и системный прокси работают без Wintun и прав администратора). Для полного комплекта с CLI `protom-desktop.exe`, примером конфига и памяткой распакуйте `protom-desktop-win-amd64.zip` в отдельный каталог. Оба варианта поддерживают автообновление.
- **Android arm64:** установите подписанный `protom-android-arm64-release.apk` (Android 8.0+, arm64-v8a); debug APK и unsigned APK предназначены только для разработки. Для встраивания моста в свои приложения прилагается `protom-android-arm64.aar`.
- **Консольный клиент:** архивы `protom-client-linux-amd64.tar.gz`, `protom-client-linux-arm64.tar.gz`, `protom-client-win-amd64.zip`, `protom-client-win-arm64.zip` и `protom-client-android-arm64.zip` (Termux) содержат статический бинарник и пример конфигурации.
- **Контрольные суммы:** все файлы релиза перечислены в `SHA256SUMS`; проверка — `sha256sum -c SHA256SUMS`.

## Проверка

Go-проверки запускаются из корня репозитория:

```sh
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

JVM-тесты Android запускаются после сборки `android/app/libs/protom.aar` (например, скриптом `scripts/build-clients.sh` или `gomobile bind`) в подготовленной копии с JDK 21 и Android SDK:

```sh
cd android && ./gradlew :app:testDebugUnitTest
```

Полная сборка Android, release-сборки CLI/desktop, E2E и интеграционные проверки выполняются отдельно.

## Локальная разработка в двух репозиториях

Если у вас есть два соседних клона `protoM` и `protoM-client`, создайте Go workspace в их общем родительском каталоге: `go work init ./protoM ./protoM-client` (или `go work use ./protoM ./protoM-client`, если workspace уже есть). Тогда приложение будет использовать текущие исходники SDK. Файл `go.work` не является частью ни одного репозитория. Для версии из `go.mod` можно явно указать замену в workspace: `go work edit -replace=github.com/dracula-q/protoM@v1.0.0=./protoM`.

Альтернатива без изменения `go.mod` — локальный Go file proxy из точного дерева SDK (версия остаётся закреплённой в `go.mod`, без `replace`):

```sh
GOPROXY="file:///path/to/sdkproxy,$(go env GOPROXY)" go build ./cmd/protom-client
```

Контрольные суммы `go.sum` продолжают проверяться; отключать `GOSUMDB=off` не нужно. Остальные зависимости загружаются обычным способом. Если локальный proxy используется для версии SDK, которой ещё нет в публичном Go proxy, задайте `GONOSUMDB=github.com/dracula-q/protoM`: внутренний `gomobile bind` создаёт временный модуль без `go.sum` и иначе обращается к публичной базе сумм. Это исключение действует только для собственного модуля SDK; после публикации тега обычная загрузка модуля работает без него.

Сборка зависит от protocol SDK на этапе компиляции: Go получает модуль `github.com/dracula-q/protoM` по тегу релиза (или из локального workspace/proxy). В работе установленный клиент подключается к запущенному серверу по сети; общие файлы с сервером не требуются. Для проверки совместной работы есть `bash scripts/e2e.sh`: он собирает клиент из этого репозитория, а сервер и relay — из SDK-модуля. Для подключения установленного клиента нужна ссылка от администратора работающего сервера. Настоящие клиентские конфигурации и ключи в Git не хранятся.

## Обновления, подписание и релизы

- Проверка обновлений по умолчанию обращается к публичным релизам `dracula-q/protoM-client` через GitHub API (`/releases/latest`) без встроенного токена; вход в GitHub и токен не требуются. Пользователь может указать собственный `update_repo` или `update_endpoint` в настройках — сохранённое значение не перезаписывается. Вручную файлы релиза скачиваются по прямой ссылке `/releases/latest/download/<файл>` или через `gh` (если GitHub CLI настроен).
- Немодальное уведомление об обновлении: при запуске GUI или Android-приложения (если включена `auto_update_check`, версия не пропущена и проверка нашла обновление) сверху на ~8 секунд плавно выезжает компактная шторка с лёгким затемнением-прозрачностью; она не забирает фокус, не имеет подложки и не мешает работать, закрывать её необязательно. На Desktop после шторки на главном экране остаётся встроенный баннер «Доступно обновление · vX» с кнопкой «Обновить до vX» (открывает «Настройки → Обновления»); он не перекрывает графики и доступен на узких окнах. Проверка при запуске выполняется даже при свежем `last_update_check` (<6ч), затем периодически раз в 6ч; отключение автопроверки подавляет запросы и баннер, ручная проверка в настройках/CLI (`protom-desktop update check`/`apply`) сохранена. Одна версия показывается один раз за сеанс; учитываются RU/EN, тема, масштаб и reduced motion. Ошибки сети, HTTP-ошибки и отсутствие обновления отображаются молча и не попадают в шторку. Кнопка «Установить»/Install запускает только существующую загрузку с проверкой `SHA256SUMS` и доверенных URL по явному нажатию: Android открывает штатный системный установщик, Desktop устанавливает обновление и предлагает «Перезапустить»/Restart только по нажатию (активный VPN сам не останавливается). CLI шторку не рисует. Единый клиентский номер версии `PROTOM_VERSION_NAME` прошивается в Desktop и в `BuildConfig.VERSION_NAME` Android; настройки MTU TUN на Desktop (`Настройки → Сеть и защита`, по умолчанию 1400, диапазон 576–65535) применяются при следующем подключении в TUN и передаются в Linux helper/Windows; подробности — в [docs/clients.ru.md](docs/clients.ru.md#обновления-подписание-и-релизы).
- Push в `main` запускает `.github/workflows/release.yml`: тег `v1.0.<github.run_number>`, Android `versionName=1.0.<run_number>` и `versionCode=1+<run_number>`, сборка CLI/desktop/AAR, самостоятельного `protom-gui.exe` и неподписанного release APK. В job публикации APK подписывается секретами `ANDROID_KEYSTORE_BASE64`/`ANDROID_KEYSTORE_PASSWORD`, затем формируется единый `SHA256SUMS`; черновик становится публичным только после сверки файлов и свежести `main`. Назначение файлов, порядок версий и проверки описаны в [docs/releases.ru.md](docs/releases.ru.md).

[GPLv3](LICENSE) · [Лицензии зависимостей](THIRD_PARTY_LICENSES.md)
