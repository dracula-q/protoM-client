# Руководство по клиентам protoM (Linux, Windows, Android)

Полное описание архитектуры, возможностей, установки, настройки и команд клиентов protoM для **Linux (amd64)**, **Windows (amd64)** и **Android (arm64-v8a)**.

- Протокол и криптография: [protocol.md](https://github.com/dracula-q/protoM/blob/master/docs/protocol.md)
- Сервер, ретранслятор, Admin API и метрики: [README.md](https://github.com/dracula-q/protoM/blob/master/README.md)
- Визуальная дизайн-система и токены (тёмная «Obsidian» и светлая «Лён»): [design-system.md](design-system.md) · [design-tokens.json](design-tokens.json)
- Архитектурное сравнение с Throne: [throne-comparison.md](throne-comparison.md)
- Отчёт приёмки и проверки исправлений (Linux / Windows / Android): [redesign-acceptance-report.md](redesign-acceptance-report.md)
- Конвейер скелета и атласа маскота: [mascot-rig.md](mascot-rig.md)
- Android VPN без локального SOCKS5/HTTP: [android-network.ru.md](android-network.ru.md)
- Иконки, установка Linux/Noctalia и Windows-ресурсы: [icons.ru.md](icons.ru.md)
- Автоматические релизы, подпись и секреты: [releases.ru.md](releases.ru.md)
- English guide: [clients.md](clients.md)

---

## 1. Какие программы входят в проект

| Программа | Платформы | Назначение |
| --- | --- | --- |
| **`protom-gui`** | Linux, Windows | Основной безрамочный графический клиент (Gio) с поддержкой **тёмной (`Obsidian`)** и **светлой (`Лён`)** тем: адаптивное единое окно (`440×680`–`1920×1080`), стыкуемая 4-панельная рабочая область мониторинга (Графики `1m`/`5m`/`15m` RX/TX и потоки, Статистика, живые Соединения с определением приложения, Логи), общая библиотека серверов и сохранение профилей без потерь с независимыми слоями маршрутов, неблокирующий многострочный импорт и нативные диалоги (включая «Сохранить как…» для экспорта отчётов через XDG Portal / Win32 `GetSaveFileNameW`), прокручиваемый редактор 100+ правил с каталогом Throne/GeoSite/GeoIP и разведёнными пресетами (`Обход РФ`, `Антизапрет`, `Re:filter`, `Заблокированные РФ`, `Обход Ирана`, `Обход Китая`, `Заблокированные КНР`), раздельным туннелированием приложений на ПК (`Приложения`), подписками, Kill Switch, скелетным 2D-маскотом (47 костей, физика лент 1/120 с, непрерывный взгляд по окну, 2-звенная IK-опора), треем, автообновлением и RU/EN. |
| **`protom-desktop`** | Linux, Windows | Консольный клиент и демон (`CGO_ENABLED=0`) управления шифрованными профилями, серверами, подписками, настройками (включая `--theme dark\|light` и `--mirror direct\|jsdelivr_fastly\|jsdelivr_cf`), обновлениями, локальным IPC, единой доменной и поприложенческой маршрутизацией TUN и минимальным привилегированным **TUN helper** (`protom-desktop helper`). |
| **`protom-client`** | Linux, Windows, Android CLI | Минималистичный статический CLI-клиент локального `SOCKS5`/`HTTP` из `client.json` (для серверов, роутеров, Termux и скриптов). |
| **Android-приложение** | Android 8.0+ (API 26+) | Нативный клиент на Kotlin + Jetpack Compose + `gomobile` (`VpnService`) с **тёмной** и **светлой («Лён»)** темами: 5 нижних разделов на телефоне и боковая панель на планшетах (до 200% масштаба шрифта, учёт IME и вырезов), общая библиотека серверов и профили без потерь, асинхронный импорт + SAF-выбор файлов + `CreateDocument` для экспорта отчётов, 100+ правил с независимыми слоями маршрутов и двухуровневым обновлением Throne/GeoSite/GeoIP, вкладка «Домены» (общий список доменов и сетей, как на Desktop), раздельное туннелирование приложений с реальными иконками ОС, вкладки Трафик/Соединения/Логи, Quick Settings Tile, автозапуск, Kill Switch и RU/EN. |
| **`protom-server`** / **`protom-relay`** | Linux (`amd64`, `arm64`) | Выходной сервер (с Admin HTTP API, `/sub/{token}` и Prometheus `/metrics`) и слепой ретранслятор (с `/metrics`). |

---

## 2. Режимы работы десктопных клиентов

1. **`local`** — локальные прокси `SOCKS5` и `HTTP/HTTPS` на `127.0.0.1` без изменения сетевых настроек ОС и без прав администратора.
2. **`system-proxy`** — дополнительно автоматически настраивает системный прокси ОС и ведёт журнал восстановления:
   - **Linux**: независимо сохраняет и восстанавливает механизмы **GNOME** (`gsettings`) и **KDE** (`kioslaverc` + D-Bus); при внешнем изменении настроек пользователем не затирает их.
   - **Windows**: `WinINet` (без прав администратора).
3. **`tun`** — полный системный туннель через пользовательский TCP/IP-стек **gVisor** (`internal/tunnel/`):
   - **Единая политика доменных правил и строгих привязок (`F01`)**: профильные доменные правила (точное имя, суффикс, ключевое слово), CIDR, наборы правил и `balance.pin` (`twitch.tv → Amsterdam`, `google.com → Helsinki`) работают в TUN одинаково в GUI, CLI и Android VPN без ложного отказа `strict domain pin is not supported in TUN mode`. При недоступности строго закреплённого сервера возвращается явная ошибка `ErrPinnedServerUnavailable` даже при `failover: true`; противоречивые правила и отсутствующие серверы отвергаются до изменения маршрутов ОС.
   - Маршрутизирует **IPv4 и IPv6** (политика `-ipv6 block` исключает любые утечки IPv6).
   - **DNS на Linux (3-уровневый каскад)**: `systemd-resolved` (`resolvectl`) → `resolvconf` (`openresolv`) → атомарная подмена `/etc/resolv.conf` с резервной копией и восстановлением, плюс перехват порта 53 (UDP и TCP) с TTL-кэшем «IP → домен» и сбросом кэша при смене сети (`OnNetworkOrPowerChange`).
   - **Извлечение TLS SNI и HTTP `Host` до выбора выхода**: распознаёт домен на общем IP нескольких сайтов без повторной отправки первых байтов и с сохранением исходного адреса назначения на проводе. Если на общем IP с конфликтующими строгими привязками идёт протокол без SNI/Host, поток безопасно блокируется (`conflict:shared_ip_pin`) без угадывания случайного домена и без прямого обхода.
   - **Точная атрибуция каждого UDP-потока (`F04`)**: выбранный сервер привязывается к конкретной UDP-ассоциации, назначению и поколению сессии (`DialUDPBalanced` / `AttributedDatagrams`), обновляется при переключении выхода и показывает `—`, пока сервер ещё не подтверждён отправкой (без попадания чужого сервера из соседнего потока).

### Как выбор клиента влияет на WARP

Профиль решает, отправлять ли соединение на сервер protoM и какой сервер использовать. Затем выбранный сервер применяет [свои правила `egress`](https://github.com/dracula-q/protoM/blob/master/docs/egress.ru.md). Например, если клиент закрепил сайт за вторым VPS, изменение `server.json` на первом VPS на этот сайт не повлияет. Клиентское действие `direct` обходит protoM. Серверное `DIRECT` оставляет трафик в туннеле до VPS и открывает соединение с IP этого VPS.

В TUN стандартный перехваченный DNS направляется на `1.1.1.1:53`. Сервер с поддержкой DNS через SOCKS5 сам передаёт подходящие запросы по TCP. Для этой функции достаточно обновить сервер. Сравнить результаты в TUN и через локальный SOCKS5 можно по [инструкции проверки](https://github.com/dracula-q/protoM/blob/master/docs/egress.ru.md#проверка-после-обновления).

Фактическая схема DNS: внутри TUN (включая Android VPN) виртуальный DNS — `198.18.0.2`; UDP и TCP на порт 53 перехватываются, обычные запросы уходят через туннель protoM на фиксированный upstream `1.1.1.1:53` (сервер с поддержкой SOCKS5 может отправить DNS-over-TCP). Статические direct IP/CIDR-правила могут вывести DNS-сервер из туннеля, но исключённые **домены** DNS не обходят: их запросы всё равно идут в туннель, а напрямую идёт уже соединение к полученному IP. Пользовательской настройки DNS/DoH/DoT нет, DoH/DoT как DNS не перехватываются, IPv6 в TUN блокируется (AAAA кэшируется, соединения по IPv6 не открываются). Участок клиент → сервер protoM шифруется протоколом; сервер → `1.1.1.1:53` — обычный DNS. Подробности для Android — в [android-network.ru.md](android-network.ru.md#фактическая-схема-dns).

---

## 3. Привилегированный TUN helper (`protom-desktop helper`)

Чтобы **не запускать графический клиент `protom-gui` от `root` / Администратора**, используется минимальный процесс-хелпер:

```bash
sudo ./protom-desktop helper --allow-uid "$(id -u)"
```

- Не хранит профили, ключи, ссылки `protom://` и пользовательский трафик; принимает только команды `tun.up`, `tun.down`, `tun.status`, `tun.update_bypass`, `tun.kill_switch` по защищённому локальному IPC (`0600` + `SO_PEERCRED` на Linux; Windows Named Pipe с SDDL ACL).
- При падении или `SIGKILL` клиента мгновенно фиксирует закрытие lease-дескриптора и снимает TUN, маршруты и DNS.

---

## 4. Интерфейс, темы и функциональность

### Тёмная и светлая тема «Лён» (`T01`–`T04`) и единое окно
- **Мгновенное переключение темы без потери состояния**: переключатель `Тёмная` / `Светлая` (`Dark` / `Light`) расположен в `Настройки -> Общие -> Внешний вид -> Тема` на ПК и `Ещё -> Настройки -> Внешний вид -> Тема` на Android (компактный сегментированный контрол без лишней кнопки в шапке). Свежая установка, старые настройки без ключа `theme` и неизвестные значения используют `dark`. В режиме `--memory-only` выбор хранится только в ОЗУ. Смена темы (включая многократное переключение в активной VPN-сессии) применяется сразу ко всем поверхностям, заголовку окна / Windows DWM и системным панелям Android до первого кадра при запуске (без тёмной вспышки в светлой теме) и не сбрасывает ID сессии, счётчики, экран, скролл, раскладку панелей или несохранённые черновики.
- **Desktop (`protom-gui`)**: безрамочное окно (`1440×900` по умолчанию, полоса перетаскивания `38dp`, три кнопки окна `46×38dp` с защитой от дублирования при SSD в Wayland/Niri/X11) и левая боковая панель (`240dp`, компактный режим `72dp`, выдвижное меню `< 960dp`, перенос вкладок в 2 строки на `440×680`).
- **4-панельная рабочая область на Обзоре**: сохраняемое дерево делений и вкладок (**Графики**, **Статистика**, **Соединения**, **Логи**) с перетаскиваемыми разделителями (`≥ 8dp`), drag-and-drop стыковкой и меню `...`.

### Сохранение без потерь (`F02`), пресеты Throne, редактор 100+ правил (`F03`) и выбор приложений (`F05`)
- **Сохранение профилей и правил без потерь (`F02`)**: частичные правки обновляют только изменённые поля с проверкой ревизии (`ExpectedRevision` / `ErrProfileConflict`), сохраняя `active=0` («Все»), `DefaultRouteAction` («Остальное»), `block_quic=false`, `disable_udp=true`, `idle_reap_sec`, `idle_junk_sec`, полную структуру `rotation`, `socks5`/`http` и зашифрованный `socks5_auth`, `failover`, порядок всех `rule_set_ids`, выключенные правила (`Enabled=false`), `Strict`, `Comment`, `ServerID` при переименовании сервера, `AppSplit` и `SubscriptionID`. Последнее правило можно удалить; кнопка «Отмена» не изменяет хранилище.
- **Пресеты маршрутизации в 1 клик, доменные зоны и редактор 100+ правил (`F03`)**:
  - **Пресеты в стиле Throne**: полоса пресетов (`Весь трафик`, `Обход РФ`, `Антизапрет`, `Заблокированные РФ`, `Обход Ирана`, `Обход Китая`) атомарно переключает действие по умолчанию (`Через VPN` или `Напрямую`), подключает к профилю нужные встроенные наборы и включает их без удаления личных правил пользователя.
  - **Доменные зоны и IDN Punycode**: кнопки быстрого добавления зон `.ru`, `.рф`, `.ir`, `.cn`, `.by`, `.kz` и префиксы `domain:`, `full:`, `suffix:`, `keyword:`, `ip:`, `cidr:`, `+.`, `*.` с автоматической нормализацией кириллических доменов по UTS #46 (`.рф` → `xn--p1ai`) и микросекундным поиском в `core.Router` ($O(\text{меток})$ по хеш-таблицам доменов и $O(\log N)$ по объединённым интервалам IPv4/IPv6 CIDR).
  - **Список 100+ правил, выбор «Остальное» и единая Проверка маршрута**: плавная прокрутка даже в окне `440×680`, перетаскивание и кнопки «Выше / Ниже», поиск по типам и серверам, приоритеты `#1..#N`, пометка `Перекрыто #1`, переключение строки **«Остальное»** (`Через VPN`, `Напрямую`, `Блокировать`) и **Проверка маршрута**, использующая тот же единый компилятор `routingcompile.BuildCoreRoutingConfig`, что и боевой туннель (полное совпадение с вкладкой «Домены», наборами и `AppSplit`).
- **Синхронизированные наборы правил, зеркала и форматы `.txt`/`.lst`/`.json`/`.srs` (`F03`)**:
  - **Точный статус подключения и управление в 1 клик**: отображается реальный статус относительно активного профиля — `Подключён` (в профиле и включён), `В профиле (выкл.)` (привязан к профилю, но `Enabled=false` — **не маршрутизирует трафик**) и `Не подключён`, плюс кнопка **«Подключить к профилю / Отключить»** и переключатель **«Включён»**.
  - **Каталог GeoSite/GeoIP/AntiZapret и зеркала**: включает `Bypass LAN / Private` (включён) и выключенные по умолчанию региональные наборы `Bypass Russia`, `Proxy AntiZapret / Re:filter`, `Proxy Russia Blocked (RunetFreedom)`, `Bypass Iran`, `Bypass China`, `Block Ads` с честной подписью стартовых офлайн-суффиксов (`0` встроенных GeoIP CIDR) и обновлением из нескольких HTTPS-источников в 1 клик через зеркала **`GitHub`**, **`jsDelivr Fastly`** или **`jsDelivr CF`** (поддержка списков `.txt`/`.lst`, JSON `sing-box` и бинарных `.srs` v1..v4 до `16 МиБ` на файл и `500 000` записей с предпросмотром diff и сохранением рабочей базы при сбое).

### Когда и откуда обновляются базы маршрутизации (`Bypass Russia`, `Bypass China`, `Bypass Iran`, `AntiZapret`)

- **Политика обновления**: встроенные и пользовательские наборы правил обновляются **вручную по явному действию пользователя** (на ПК: `Маршрутизация → Наборы правил → Обновить базы` → предпросмотр diff `+добавлено / -удалено` → `Применить обновление` → `Сохранить`; на Android: кнопка `Обновить` в карточке набора или редакторе). Автоматических фоновых запросов к GitHub/CDN по таймеру клиент не делает (в отличие от подписок серверов), чтобы не создавать скрытых обращений и не менять правила маршрутизации без ведома пользователя.
- **Что работает сразу офлайн («из коробки»)**: каждый региональный набор содержит стартовые доменные зоны и ключевые сервисы (`.ru`/`.рф`/`.su` + банки/госуслуги для РФ; `.ir` для Ирана; `.cn` для Китая), но `0` встроенных GeoIP CIDR. После первого нажатия **«Обновить базы»** скачиваются и сохраняются локально полные списки GeoSite + GeoIP / Re:filter / RunetFreedom; при ошибке сети или невалидном ответе сохраняется последняя рабочая версия без поломки правил.
- **Как часто обновляются внешние источники**: репозитории `MetaCubeX/meta-rules-dat`, `1andrevich/Re-filter-lists` и `runetfreedom/russia-v2ray-rules-dat` пересобираются ежедневно по расписанию CI. Если GitHub недоступен или замедлен, выберите зеркало **`jsDelivr Fastly`** или **`jsDelivr CF`** (клиент автоматически переписывает `raw.githubusercontent.com` на `fastly.jsdelivr.net` / `testingcf.jsdelivr.net`).

| Встроенный набор / пресет | Действие по умолчанию | Источники при нажатии «Обновить базы» |
| --- | --- | --- |
| **`Bypass LAN / Private`** | `Напрямую` | Встроенные диапазоны RFC 1918 / RFC 6598 / IPv6 ULA + `.local`/`.lan` (офлайн, не требует загрузки) |
| **`Bypass Russia (GeoSite + GeoIP RU)`** | `Напрямую` (остальное → VPN) | Профиль Throne из 4 зависимостей (`geoip-ru`, `geosite-ru`, `geosite-category-ru`, `geosite-ru-available-only-inside`) |
| **`Proxy Antizapret`** | `Через VPN` (остальное → Напрямую) | `savely-krasovsky/antizapret-sing-box` (`antizapret.srs`) |
| **`Proxy Refilter (Re:filter)`** | `Через VPN` (остальное → Напрямую) | `1andrevich/Re-filter-lists` (`ruleset-domain-refilter_domains.srs` + `ruleset-ip-refilter_ipsum.srs`) |
| **`Proxy Russia Blocked (RunetFreedom)`** | `Через VPN` (остальное → Напрямую) | `runetfreedom/russia-v2ray-rules-dat` (`geosite-ru-blocked.srs` + `geoip-ru-blocked.srs`) |
| **`Bypass Iran (GeoSite + GeoIP IR)`** | `Напрямую` (остальное → VPN) | Профиль Throne для Ирана (`geoip-ir`, `geosite-ir`, `geosite-category-ir`) |
| **`Bypass China (GeoSite + GeoIP CN)`** | `Напрямую` (остальное → VPN) | Профиль Throne для Китая (`geoip-cn`, `geosite-cn`) |
| **`Proxy China Blocked`** | `Через VPN` (остальное → Напрямую) | Профиль Throne (`geosite-geolocation-!cn`) |
| **`Block Ads (Category Ads)`** | `Блокировать` | `MetaCubeX/meta-rules-dat` (`sing/geo/geosite/category-ads-all.json`) |
- **Раздельное туннелирование приложений (`F05`)**:
  - **Android (`Правила -> Приложения`)**: полноценная фильтрация `VpnService.Builder` («Исключить из VPN» / «Только выбранные») с реальными иконками ОС, отображением и очисткой удалённых пакетов, поиском по имени и `package name` и совместной работой с доменными правилами.
  - **Desktop (`Маршруты -> Приложения` на Linux и Windows)**: рабочее поприложенческое разделение трафика (`Выключено` / `Исключить из VPN` / `Только через VPN`) во всех режимах (`Локальный`, `Системный прокси`, `TUN`): на Linux — через Netlink `SOCK_DIAG` (с резервом `/proc/net`), кэшированное чтение `/proc/<pid>/fd` + `/proc/<pid>/exe` и каталог `.desktop`; на Windows (`CGO_ENABLED=0`) — через `iphlpapi.dll` (`GetExtendedTcpTable`/`GetExtendedUdpTable`) + `QueryFullProcessImageNameW` + `CreateToolhelp32Snapshot`, с поиском, меткой `запущено`, ручным добавлением процесса/пути (`firefox`, `chrome.exe`), сохранением без потерь в `ProfileMeta.AppSplit` и честной сводкой области действия (процессы текущего пользователя без прав root/Администратора и особенности общих системных DNS-служб).

### Подписки, Kill Switch, скелетный 2D-маскот Desktop, экспорт «Сохранить как…», трей и обновления
- **Подписки по URL**: строгая маскировка `scheme://host/••••••`, автообновление и сводка `+добавлено / ~обновлено / -удалено` без потери пользовательских настроек профиля.
- **Нативный экспорт отчёта «Сохранить как…»**: на Linux (XDG Desktop Portal `SaveFile` с резервом Wayland/Niri/X11), Windows (Unicode `GetSaveFileNameW` с предупреждением перезаписи) и Android (`ActivityResultContracts.CreateDocument` через `ContentResolver`) предлагается имя `protom-diag-YYYYMMDD-HHMMSS.json`, без промежуточных копий в `stateDir/exports`, с правами `0600`, безопасной отменой и отдельным действием «Копировать»/«Поделиться», без записи путей или приватных URI в лог.
- **Kill Switch**: `ip` + `nft` `inet protom_killswitch` на Linux; blackhole-маршруты IPv4/IPv6 на Windows; блокирующий TUN + переход в Always-on VPN на Android.
- **Скелетный 2D-маскот Desktop (`A1`–`A6`)**: персонаж в кремовом капюшоне со светящимися глазами и двумя длинными лентами шарфа из атласа (`atlas.png` + `rig.json`; Desktop v2 — 50 деталей и 47 костей; см. [mascot-rig.md](mascot-rig.md)) с рендерингом через Gio (Linux/Windows) и тонким тёплым контуром `#856B52` в светлой теме «Лён». Работает по монотонным часам экрана с физикой ткани 1/120 с (Verlet S-кривые), непрерывным слежением глазами по всему окну, плавным морганием, 2-звенной IK-опорой на краях панелей, глобусом выбора сервера с орбитами, переносом за капюшон с отменой `Esc`, ПКМ / «Вернуть на место», точным пропуском кликов по прозрачности, миграцией настроек `shoroh` → `mascot` без потерь и полной остановкой цикла при отключении, сокращении движения, сворачивании или фоне. В Android маскота и его настроек нет.
- **Системный трей, автозапуск, сон и проверенные обновления**: трей без CGO, `-minimized`, автозапуск, восстановление после сна и проверка `SHA256SUMS`.

---

## 5. Запуск и справочник команд

### Установка готовых сборок

Релизы публикуются в приватном репозитории `dracula-q/protoM-client` workflow `.github/workflows/release.yml` (см. [releases.ru.md](releases.ru.md)); для скачивания нужна учётная запись с доступом на чтение. Без тега `gh release download` берёт последний опубликованный релиз:

```bash
gh auth login --hostname github.com --web
gh release download --repo dracula-q/protoM-client --pattern 'protom-desktop-linux-amd64.tar.gz'
```

- **Linux amd64:** распакуйте `protom-desktop-linux-amd64.tar.gz` и выполните `./protom-desktop-linux-amd64/install.sh` (без root). Внутри архива лежат `protom-gui`, `protom-desktop`, `install.sh`, `share/applications/dev.protom.client.desktop` и `share/icons/hicolor/scalable/apps/dev.protom.client.svg`. Установщик атомарно копирует их в `${XDG_BIN_HOME:-$HOME/.local/bin}` и `${XDG_DATA_HOME:-$HOME/.local/share}`, подставляет абсолютный путь к `protom-gui` в `.desktop`; ярлык и SVG-иконка `dev.protom.client` доступны в Noctalia и других XDG-лаунчерах без зависимости от PATH. Удаление — `install.sh --uninstall`; профили, настройки и данные не удаляются. Для GUI нужны системные EGL/GLES/Vulkan и X11/Wayland библиотеки; подробнее — [icons.ru.md](icons.ru.md).
- **Windows amd64:** скачайте самостоятельный `protom-gui.exe` (готовый GUI одним файлом, обязательных sidecar нет) либо полный комплект `protom-desktop-win-amd64.zip` (`protom-gui.exe`, `protom-desktop.exe`, пример конфига, иконка, лицензия и памятка Wintun). Для TUN положите официальный `amd64/wintun.dll` рядом с `.exe` или передайте его путь через `-wintun-dll`; локальный и системный прокси работают без Wintun и без прав администратора. Автообновление поддерживается обоими вариантами.
- **Android arm64-v8a:** установите подписанный `protom-android-arm64-release.apk` (Android 8.0 / API 26+). `protom-android-arm64-debug.apk` и unsigned APK — только для разработки; `protom-android-arm64.aar` — библиотека Go-моста для встраивания.
- **CLI:** архивы `protom-client-linux-amd64.tar.gz`, `protom-client-linux-arm64.tar.gz`, `protom-client-win-amd64.zip`, `protom-client-win-arm64.zip`, `protom-client-android-arm64.zip` (Termux).
- **Контрольные суммы:** `SHA256SUMS` покрывает все файлы релиза; проверка — `sha256sum -c SHA256SUMS`.

### Десктопный GUI (`protom-gui`)

```bash
# Linux amd64 (Wayland / X11 + EGL / Vulkan)
./protom-gui
./protom-gui -minimized
./protom-gui -memory-only

# Windows amd64 (wintun.dll рядом с exe или через -wintun-dll)
.\protom-gui.exe
```

Флаги `protom-gui`: `-state-dir`, `-memory-only`, `-minimized`, `-wintun-dll`, `-tun-name`, `-tun-cidr`, `-tun-dns`, `-ipv6`, `-version`.

### Десктопный CLI (`protom-desktop`)

Сырые ссылки `protom://` и ключи в аргументах командной строки отвергаются (код выхода `2`) — передавайте их только через `--file` или `stdin`:

```bash
# Валидация профиля в памяти (без открытия портов)
protom-desktop validate --file configs/client.example.json

# Импорт профиля из файла или stdin
protom-desktop import --file my-profile.json --name "Home"
cat my-profile.link | protom-desktop import --name "VPS"

# Управление профилями
protom-desktop profiles list
protom-desktop profiles show --id <ID>
protom-desktop profiles delete --id <ID>

# Запуск сессии (local | system-proxy | tun)
protom-desktop start --profile <ID> --mode tun --kill-switch
protom-desktop start --profile <ID> --mode local --split-mode exclude --split-domain "local.lan,example.org" --split-cidr "10.0.0.0/8"

# Однопроцессный запуск в режиме memory-only из файла или stdin
protom-desktop start --memory-only --file configs/client.example.json --mode local
cat my-profile.json | protom-desktop start --memory-only --file - --mode local

# Управление запущенной сессией по локальному IPC
protom-desktop status
protom-desktop stop

# Проверка доступности и полная диагностика
protom-desktop probe --profile <ID>
protom-desktop diagnose --profile <ID>

# Подписки по URL
protom-desktop sub add --url https://example.com/sub/<TOKEN> --name "Main" --auto-update --interval 12
protom-desktop sub list
protom-desktop sub update
protom-desktop sub remove --id <SUB_ID> --delete-profiles

# Настройки (включая тему dark | light и зеркало наборов direct | jsdelivr_fastly | jsdelivr_cf) и обновления
protom-desktop settings show
protom-desktop settings set --theme light --mirror jsdelivr_fastly --language ru --autostart=true --auto-connect=true --minimize-to-tray=true --kill-switch=true --split-mode exclude --split-domain "local.lan" --split-cidr "192.168.0.0/16"

protom-desktop update check
protom-desktop update apply

# Привилегированный TUN helper и управление блокировкой Kill Switch
sudo protom-desktop helper --allow-uid "$(id -u)"
protom-desktop kill-switch status
protom-desktop kill-switch disengage
```

---

## 6. Сборка из исходников

Для сборки нужен Go 1.27.4 или новее (см. [go.mod](../go.mod)). Команды выполняются из корня репозитория.

```bash
# Клиентские релиз-артефакты в отдельный каталог (Linux, Windows и Android при наличии SDK/NDK/gomobile)
OUT=$(mktemp -d)
bash scripts/build-clients.sh "$OUT"

# Архивы консольного клиента
bash scripts/build-cli.sh

# Те же архивы с необязательными тегом версии и каталогом вывода
bash scripts/build.sh [version] [output-dir]
```

Для Android нужны JDK 21, Android SDK 35, NDK `27.2.12479018` и `gomobile` (см. [scripts/versions.env](../scripts/versions.env)). В чистом клоне нет `android/app/libs/protom.aar`: скрипт `build-clients.sh` сначала собирает эту библиотеку из `./mobile`, затем запускает тесты, lint и сборку APK через Gradle. Без Android-инструментов скрипт может пропустить этот этап (`SKIP`), даже если сборка настольных клиентов прошла успешно.

Версия protocol SDK закреплена в `go.mod` и `go.sum` (без `replace`) и получается Go по тегу релиза при сборке; при работе клиент подключается к серверу по сети. Для локальной сборки используйте Go workspace с заменой на локальное дерево SDK (см. [README.md](../README.md#локальная-разработка-в-двух-репозиториях)) либо локальный file proxy точного дерева SDK через `GOPROXY="file:///path/to/sdkproxy,$(go env GOPROXY)"`. Контрольные суммы `go.sum` проверяются без отключения `GOSUMDB`. Если локальный proxy используется для версии SDK, отсутствующей в публичном Go proxy, задайте `GONOSUMDB=github.com/dracula-q/protoM`: временный модуль внутри `gomobile bind` не имеет `go.sum` и иначе обращается к публичной базе сумм; для остальных модулей проверка сохраняется.

### Локальные проверки

```bash
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...

# JVM-тесты Android после сборки android/app/libs/protom.aar
cd android && ./gradlew :app:testDebugUnitTest
```

После успешной сборки Android проверь подпись и при необходимости установи отладочный APK на подключённое устройство:

```bash
apksigner verify --verbose "$OUT/protom-android-arm64-debug.apk"
adb install -r "$OUT/protom-android-arm64-debug.apk"
```

### Обновления, подписание и релизы

- **Проверка обновлений**: GUI, CLI (`protom-desktop update check`) и Android по умолчанию запрашивают опубликованные GitHub Releases репозитория `dracula-q/protoM-client` (`https://api.github.com/repos/dracula-q/protoM-client/releases/latest`) без токена. Пока репозиторий приватный, анонимный запрос ограничен (часто HTTP 404); после открытия источникам служит публичный `/releases/latest`. Токен в приложение не встраивается. Пользователь может задать собственный `update_repo` или `update_endpoint` в настройках — сохранённое значение не перезаписывается. Вручную релизы скачиваются через `gh release download --repo dracula-q/protoM-client` под своей учётной записью.
- **Немодальная шторка обновления (GUI и Android)**: если включена `auto_update_check`, версия не пропущена и фоновая проверка нашла доступное для установки обновление, при запуске сверху плавно выезжает и проявляется компактная шторка; через ~8 секунд она сама плавно скрывается. Она не забирает фокус ввода, не имеет подложки и перехватывает ввод только в пределах карточки, поэтому работа под ней не блокируется; закрывать вручную необязательно. Одна версия показывается не более одного раза за сеанс; таймеры отменяются при пропуске версии, отключении автопроверки, смене версии или начале загрузки. Учитываются RU/EN, тёмная/светлая темы, масштаб интерфейса и шрифта, компактные окна и reduced motion (мгновенное появление/скрытие). Офлайн, HTTP 404 приватного репозитория, ошибки контрольной суммы и отсутствие обновления не выводят в шторке ошибки, URL или токены. Единственное действие — кнопка «Установить»/Install: по явному нажатию запускается существующая загрузка с проверкой `SHA256SUMS` и политикой доверенных HTTPS/loopback URL. На Desktop проверенный бинарник применяется, а «Перезапустить»/Restart предлагается только по нажатию; активная VPN-сессия не останавливается неожиданно. На Android запускается существующая загрузка и открывается штатный системный установщик, включая переход в настройки разрешения «неизвестных источников» и возврат в приложение. Тихая автоматическая установка отсутствует. Ручная проверка и `protom-desktop update check`/`apply` сохранены и не зависят от `auto_update_check`/пропуска версии; CLI шторку не рисует. Тесты покрывают loopback/mock: нет обновления, офлайн, 404, повтор, установку, ошибки контрольной суммы, анимацию и автоскрытие.
- **Релизы и подпись**: push в `main` запускает `.github/workflows/release.yml`. Тег `v1.0.<github.run_number>` задаёт `versionName=1.0.<run_number>` и `versionCode=1+<run_number>`. Job `build` собирает CLI-архивы, desktop-архивы, самостоятельный `protom-gui.exe`, `protom-android-arm64.aar` и неподписанный release APK; job `publish` подписывает APK (`zipalign` + `apksigner`, PKCS12, alias `protom`) секретами `ANDROID_KEYSTORE_BASE64`/`ANDROID_KEYSTORE_PASSWORD`, формирует единый `SHA256SUMS`, проверяет удалённые ассеты и свежесть `main`, затем публикует черновик как latest. Сборка Android не зависит от маскота и проверяет отсутствие `assets/mascot/` в APK. Подробнее — [releases.ru.md](releases.ru.md).
