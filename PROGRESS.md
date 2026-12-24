# PROGRESS.md — журнал прогресса проекта SlipTerm

## Статус на 2026-12-24

### Что уже реализовано и работает
1. **Инфраструктура проекта и репозиторий**
   - Git-репозиторий инициализирован, привязан `origin = git@github.com:danila-panteleev/slipterm.git`, локальная ветка `main` синхронизирована с `origin/main`. В `.gitignore` исключены бинарник `slipterm`, `web/node_modules`, `web/dist`, файлы SQLite.
   - Makefile (`build`, `test`, `run`, `web`, `go`, `clean`) и полный `README.md` на русском.

2. **SSH-слой (`internal/sshexec`)**
   - Авторизация по ключу (PEM/OpenSSH с passphrase и без) и по паролю (`ssh.Password` + `ssh.KeyboardInteractive` для PAM).
   - TOFU-проверка host key: при первом соединении SHA256-фингерпринт сохраняется в БД, далее сверяется (`sshkeys` / `Pool`).
   - Пул `*ssh.Client` по серверу с мультиплексированием всех операций (Bash агента, SFTP, MCP-поиск, пользовательские PTY-терминалы) и keepalive/переподключением.
   - Асинхронные удалённые процессы с лимитом вывода (`outputByteLimit`), объединённым stdout/stderr, таймаутами, отменой по закрытию канала и kill.
   - SFTP: чтение, запись с созданием каталогов, листинг подпапок (с учётом симлинков через Stat), `MkdirAll` и `RealPath`. Интерактивный PTY (`xterm-256color`) с resize.

3. **База данных (`internal/store`, SQLite)**
   - `modernc.org/sqlite` без CGO, `journal_mode=WAL`, `synchronous=NORMAL`, `busy_timeout`, `foreign_keys=ON`.
   - Раздельные пулы: чтение (`MaxOpenConns(16)`) и единственный писатель (`MaxOpenConns(1)`), батч-флеш событий ленты раз в 300 мс из памяти.
   - AES-GCM шифрование приватных ключей, passphrase и паролей в БД (`~/.local/share/slipterm/secret.key`, 0600).
   - Миграции `ALTER TABLE` через `PRAGMA table_info` для безопасного обновления существующих БД: добавлены колонки `sessions.harness` и `sessions.options_json` (сохранение выборов модели/режима/thinking и др.).
   - Тест 40 параллельно работающих сессий с записью/чтением без ошибок `database is locked` и тест шифрования на диске.

4. **Харнесс и мост инструментов в SSH (`internal/acp`, `internal/session`, `internal/mcp`, `internal/harness`)**
   - Реестр харнессов `internal/harness` с единственной зарегистрированной реализацией `kimi-code` (Kimi Code CLI 2.8.1). API `GET /api/harnesses` возвращает только его; поле `harness` хранится в сессии и валидируется.
   - ACP JSON-RPC клиент (NDJSON stdio) к локальному `kimi acp` (использует OAuth подписку пользователя из `~/.kimi-code`, без API-ключа), упорядоченная очередь уведомлений `notifCh`, супервизор процесса с рестартом и восстановлением сессий (`session/resume` → `session/load` → `session/new`).
   - Перехват клиентских методов `fs/read_text_file` и `fs/write_text_file` через SFTP на удалённом сервере и `terminal/create`, `output`, `wait_for_exit`, `kill`, `release` через SSH exec.
   - Защита от локального выполнения `Glob`/`Grep`: `deny` правила в `.kimi-code/local.toml` песочницы, авто-отказ в `session/request_permission`, инструкции в `AGENTS.md` и замена через MCP-инструменты `ssh_glob` и `ssh_grep` (`internal/mcp`, локальный HTTP MCP на loopback с токеном сессии в URL). `ssh_grep` использует `rg`, если есть на сервере, иначе fallback на `grep -rnE`.
   - Восстановление контекста проверено живьём: после `SIGKILL` процесса `kimi acp` следующий запрос сам перезапустил процесс, сделал resume и Kimi вспомнил контекст без инструментов.

5. **Опции Kimi Code в интерфейсе и slash-команды**
   - Компактные переключатели в нижней панели ввода (как в Kimi Code):
     - Режим: `Default`, `Plan`, `Auto`, `YOLO` (иконки + цветовая подсветка).
     - Модель: все модели из конфига пользователя с названиями (`K2.8 Preview` … `K3.2 Flash`).
     - Сила размышления: `Low`, `High`, `Max`.
     - Универсальная отрисовка прочих `configOptions` (select и boolean).
   - Доступны **сразу при открытии новой и существующей сессии до первого сообщения** через кэшированный каталог ACP (`ensureCatalogOptions`, создаётся одна пробная сессия на поколение процесса `kimi acp` и закрывается).
   - Если сессия уже активна в `kimi acp` — выбор применяется сразу; если ещё не создана — сохраняется в `options_json` и применяется через `session/set_config_option` до `session/prompt` (модель → прочие/thinking → режим).
   - Меню slash-команд при вводе `/` (14 команд Kimi: `/compact`, `/status`, `/usage` и т.д.), навигация клавишами, Tab и Enter.

6. **HTTP/WebSocket API и безопасность (`internal/api`)**
   - REST для серверов, тестирования подключения до сохранения, SFTP-браузера каталогов (`GET /api/servers/{id}/dirs`), создания папок (`POST .../mkdir`), проектов, сессий (с указанием `harness`), истории событий, runtime-информации сессии (`config_options`, `commands`, `permissions`).
   - Единый WebSocket чатов `/api/ws`: `send`, `cancel`, `set_config`/`set_mode`, `permission_response`; потоковые `item`, `status`, `meta`, `permission_request`, `permission_resolved`. Вкладки браузера при отключении WS не останавливают агента — задача продолжается в фоне.
   - WebSocket SSH PTY терминала `/api/terminal?server_id=...&project_id=...|cwd=...` с поддержкой resize и бинарным выводом.
   - Публичный ключ текущего пользователя: `GET /api/ssh/user-keys` (список `.pub` с fingerprint и признаком наличия приватного ключа, приватные ключи в ответе НЕ возвращаются) и `POST /api/ssh/use-user-key` (строго по проверенному имени ключа в `~/.ssh` без путей).
   - Токен доступа (`-token` / `SLIPTERM_TOKEN`): автоматически генерируется и становится обязательным при биндинге не на loopback. Проверяется на `/api/*` (кроме `/api/health`) по header `X-SlipTerm-Token`, `Authorization: Bearer` или query `?token=` (для WebSocket). `/mcp/` защищён своими токенами сессий, статика фронтенда открыта, чтобы UI мог показать форму ввода токена.

7. **Фронтенд (`web/`, React + TS + Vite + zustand + xterm.js)**
   - Тёмная IDE-тема, вся иерархия в сайдбаре: **Сервер → Проект → Сессия** (раскрытие, создание, переименование по двойному клику/иконке, удаление с подтверждением, тег `Kimi` и индикатор активного run).
   - Модалка сервера (ключ через файл/текст + passphrase или пароль, «Проверить подключение» с SHA256 отпечатком), модалка проекта (SFTP-браузер папок по серверу + создание новой папки прямо на сервере), отображение публичного ключа пользователя внизу сайдбара и в модалке сервера с кнопкой «Подставить приватный ключ».
   - Многовкладочная рабочая область: чат и терминалы остаются смонтированными при переключении (`display:none`), терминал не теряет SSH-сессию, чат — историю.
   - Сохранение токена доступа из `?token=` ссылки в `localStorage` (URL очищается), автоматическая переподключка WS и догрузка истории при переподключении, форма ввода токена при 401.

### Выполненная проверка (всё зелёное)
- `go test -timeout 60s ./...` и `go vet ./...` — проходят на всех пакетах. Покрыты: store (CRUD, шифрование, конкуррентность, миграции), sshexec (password, kbd-interactive, pubkey, TOFU mismatch, exec cwd/exit code, kill, SFTP read/write/list, PTY), session+bridge+mcp (полный цикл с mock ACP агентом поверх настоящего SSH/SFTP сервера и выбор опций до первого сообщения), api (конфликты маршрутов, токен-защита, пути ключей).
- `npm run build` (`tsc --noEmit` + `vite build`) и `make build` — собираются без ошибок.
- **Живой E2E с настоящим `kimi acp` (OAuth) и OpenSSH** на временно добавленном тестовом ключе: инструменты `Read` (SFTP), `Bash` (SSH exec) и `Write` (SFTP) выполнились на удалённой стороне SSH, Kimi вернул правильный ответ; после убийства `kimi acp` контекст восстановился; PTY-терминал по WS вернул shell-вывод. Временный ключ из `authorized_keys` удалён, тестовые процессы и каталоги очищены.
- **Проверка UI в Playwright:** сайдбар «сервер → проект → сессия», чат с карточками инструментов, терминал в папке проекта (`dan@...:/tmp/...$`), SFTP-модалка с 37 каталогами, вывод и копирование публичного ключа, подстановка приватного ключа, токен-форма и вход по `?token=`, панель опций (`Default` / `K3.2 Flash` / `High`) и меню slash-команд. Ошибок приложения в консоли нет (кроме ожидаемых 401 до ввода токена).

### Текущее развёрнутое состояние на этой машине
- Работает процесс `/home/dan/slipterm/slipterm -addr 0.0.0.0:8080 -token <token>` (запущен detached через `setsid`).
- Токен доступа: в файле `~/.local/share/slipterm/access.token` (0600). Ссылка формата `http://5.129.255.70:8080/?token=<token>` — пользователь уже открывал UI.
- БД пользователя: `~/.local/share/slipterm/slipterm.db` — содержит реальный сервер пользователя `v-aromate` (`v-aromate.ru`, `/var/www/v-aromate.ru`) и его сессию. Не удалять при тестах!
- Лог работающего сервера: `~/.local/share/slipterm/server.log`.
