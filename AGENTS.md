# AGENTS.md — правила и контекст для агентов-разработчиков SlipTerm

Этот файл предназначен для агентов (Kimi Code, Claude Code и др.), которые будут дорабатывать кодовую базу SlipTerm. Описывает назначение, архитектуру, команды сборки/тестирования, специфику окружения и критические уроки, которые нельзя нарушать.

## 1. Суть продукта и принципиальные инварианты
SlipTerm — централизованный сервис, запускающий подписочный харнесс на центральной машине, а работу (команды, чтение/запись файлов, поиск) выполняющий на удалённых серверах **строго по SSH/SFTP**.

- **На целевые серверы НИЧЕГО не устанавливается и не копируется** (никаких агентов, бинарников SlipTerm или Kimi, временных скриптов-файлов). Используются только штатный SSH exec и SFTP.
- **Харнессы подключаются через реестр** `internal/harness`. Сейчас в реестре **только `kimi-code`** (`Kimi Code`), другие харнессы НЕ добавлять без явного запроса пользователя. Если пользователь попросит другой харнесс — реализовывать отдельный драйвер под его протокол, сохраняя существующий интерфейс БД/событий.
- **Kimi Code берётся локальный на центральной машине** (`~/.kimi-code/bin/kimi` или `-kimi-bin`/`SLIPTERM_KIMI_BIN`), работает через `kimi acp` и использует OAuth-подписку пользователя из `~/.kimi-code`. Не путать с платным API-ключом — ключи в цикл запросов не вводить.
- **Инструменты харнесса не должны исполняться на центральной машине.** Любое новое место вызова инструментов обязано идти через `internal/sshexec` на сервер сессии. Встроенные локальные `Glob`/`Grep` в Kimi ACP специально заблокированы (см. раздел 4).
- **Секреты никогда не утекают наружу:** приватные ключи и пароли не отдаются в JSON (поля `json:"-"`), хранятся в SQLite зашифрованными AES-GCM. Публичный ключ — можно, приватный — только внутрь формы сервера по проверенному имени из `~/.ssh`. Никогда не печатать токены/ключи в stdout лишний раз (единственное исключение — лог запуска сервиса со своим токеном).

## 2. Окружение этой машины (dev/prod VPS `5.129.255.70`)
- ОС Ubuntu 24.04, архитектура x86_64. Node.js `v22` и npm в PATH (`/usr/bin`).
- **Go в стандартном PATH НЕ установлен.** Go 1.27.5 распакован пользователем в `~/.local/go-sdk`. Перед любыми `go`/`make` командами делайте:
  ```bash
  export PATH=$HOME/.local/go-sdk/bin:$PATH
  ```
- Kimi Code CLI 2.8.1: `~/.kimi-code/bin/kimi`, авторизован по OAuth, `kimi acp` работает.
- Системный `sshd` на localhost активен. ВНИМАНИЕ: ключ `~/.ssh/id_ed25519` НЕ входит в `~/.ssh/authorized_keys` по умолчанию — для E2E-тестов добавляйте **временный** ключ с уникальным комментарием-маркером и **обязательно удаляйте его из `authorized_keys`** в конце, не трогая чужие строки.
- Постоянный экземпляр SlipTerm запущен на `0.0.0.0:8080` с токеном из `~/.local/share/slipterm/access.token`, лог `~/.local/share/slipterm/server.log`, БД `~/.local/share/slipterm/slipterm.db`. Перезапуская его, сохраняйте токен (`-token "$(cat ~/.local/share/slipterm/access.token)"`) и **не удаляйте базу пользователя**.

## 3. Команды сборки и проверки
```bash
export PATH=$HOME/.local/go-sdk/bin:$PATH
make test    # go test -timeout 60s ./... && go vet ./...
make build   # web (npm install + tsc --noEmit && vite build) + go build -o slipterm ./cmd/slipterm
```
Запуск dev-режима: `./slipterm -addr 127.0.0.1:8080` + `cd web && npm run dev` (Vite на `:5173` с прокси `/api` и `/mcp`).

## 4. Архитектура и карта кода
```
cmd/slipterm/main.go        — entrypoint: конфиг, store, pool, session.Manager, MCP, HTTP listener (MCP URL всегда loopback)
internal/config             — флаги/env, путь к бинарнику kimi, ключ AES-GCM (secret.key 0600), авто-генерация токена на non-loopback bind
internal/store              — SQLite modernc.org/sqlite (pure Go). Модели Server/Project/Session/Event, миграции, AES-GCM
internal/sshexec            — пул *ssh.Client (мультиплексирование каналов, keepalive, reconnect), Dial (key/password/kbd-interactive, TOFU),
                              StartRemoteProcess (async SSH process + буфер outputByteLimit + Kill), SFTP list/read/write/mkdir, PTY
internal/sshexec/sshtest    — тестовый in-process SSH-сервер (password, kbd-interactive, pubkey, exec, SFTP, PTY)
internal/acp                — ACP JSON-RPC клиент к процессу `kimi acp` (NDJSON по stdio). Одна очередь notifCh для упорядоченных уведомлений
internal/session            — ядро сервиса (менеджер контекстных окон и мост Kimi ACP ↔ SSH):
  manager.go                — состояния сессий, каталог configOptions, опции модели/thinking/mode до первого промпта, Send/Cancel/resume
  bridge.go                 — client-side ACP методы: fs/read_text_file, fs/write_text_file, terminal/create, output, wait_for_exit, kill,
                              release, session/request_permission; агрегация чанков в элементы ленты (seq) и батч-флеш в БД
internal/mcp                — локальный HTTP MCP-сервер (Streamable HTTP JSON POST, ответ application/json). Инструменты ssh_glob, ssh_grep
internal/api                — REST + WebSocket `/api/ws` (чаты) и `/api/terminal` (PTY), статика из web/dist, токен middleware
internal/harness            — расширяемый реестр харнессов (пока только Kimi Code)
web/src                     — React 18 + TypeScript + Vite + zustand + xterm.js + react-markdown:
  store.ts, ws.ts, api.ts, auth.ts — состояние, WS-клиент с reconnect, REST-клиент с токеном, хранение токена (?token= -> localStorage)
  components/Sidebar.tsx    — трёхуровневое дерево Сервер → Проект → Сессия (вся иерархия в сайдбаре)
  components/ChatView.tsx   — лента, карточки инструментов, разрешения, панель опций Kimi (mode/model/thinking/...), slash-меню
  components/TerminalView.tsx — xterm.js + WebSocket к SSH PTY; вкладки остаются смонтированными (display:none), не теряют shell
  components/UserKeyBox.tsx — вывод публичного ключа текущего пользователя и подстановка приватного ключа в форму
```

### Ключевые механизмы моста Kimi ACP (не ломать!)
1. При `initialize` передаются `clientCapabilities.fs.readTextFile/writeTextFile = true` и `terminal = true`. В бинарнике Kimi 2.8.1 (`AcpEnvironmentOverlay`):
   - `Bash` вызывает `bash -c` с `NO_COLOR=1` и `TERM=dumb` → перехватывается как ACP `terminal/create` (`AcpProcessService`).
   - `Read`/`Write`/`Edit` вызывают `readText`/`writeText` → идут через `fs/read_text_file` / `fs/write_text_file`.
2. **Локальные песочницы и маппинг путей:** для `session/new` передаётся `cwd` = локальная песочница `<data-dir>/workspaces/<session_id>`, а в `mapPath` пути с префиксом песочницы переписываются в `projectPath` (путь папки проекта на удалённом сервере). Произвольные абсолютные пути Kimi остаются как есть (это пути на удалённой машине). Относительные пути резолвятся от `projectPath`.
3. **Блокировка локальных `Glob`/`Grep`:** в песочнице создаются `AGENTS.md` (инструкция работать только на удалённой машине и использовать MCP `ssh_glob`/`ssh_grep`) и `.kimi-code/local.toml` с правилами `[[permission.rules]] decision="deny" pattern="Glob"|"Grep" scope="project"`. Дополнительно `handlePermission` автоматически отвечает deny на `session/request_permission` с заголовком `Glob`/`Grep`.
4. **Жизненный цикл `terminal/create`:** процессу передаётся `context.Background()` (а не ctx HTTP/ACP-запроса, у которого `defer cancel()` при возврате из обработчика УБЁТ процесс сразу!). Остановка — через `terminal/kill` или `Cancel(sessionID)`.
5. **Маппинг `sessionId`:** в клиентских запросах от Kimi поле `sessionId` — это **Kimi sessionId** (`session_...`), не наш UUID сессии. Ищем `s` через `m.byKimiID[kimiSessionID]`, который заполняется при `session/new` и `session/resume`.
6. **События ленты:** элементы хранятся в памяти `s.items[seq]` с ключом `_kind` и маркируются в `s.dirty[seq]`. Горячий стрим рассылается по WS немедленно как `WSEvent{Type:"item", Item:{seq, kind, ...}}`, а в SQLite (`UpsertEvent` по `(session_id, seq)`) пишется батчером раз в 300 мс. Фронтенд хранит элементы по `seq` — поэтому потеря промежуточного WS-сообщения не ломает состояние (следующий апдейт перезаписывает целиком).

## 5. Правила работы с кодом и инструментами (проверено на ошибках!)
- **НИКОГДА не запускайте сборку (`npm run build`, `go build`, `make build`) или тесты (`go test`) в одном параллельном блоке вызовов инструментов с Edit/Write по исходникам этого проекта.** Параллельные Bash-команды стартуют раньше завершения Edit и компилируют СТАРЫЙ код — из-за этого уже многократно ловились ложные ошибки компиляции и тестов. Сначала завершите все Edit/Write, а в СЛЕДУЮЩЕМ шаге отдельным вызовом Bash запускайте сборку/тесты.
- **Не используйте `pgrep -f` или `kill -TERM $(pgrep -f ...)` по строке, которая есть в самой командной строке вашего bash.** `pgrep -f` матчит сам bash-процесс и `kill` убивает вашу же сессию (было падение с exit code -1). Используйте `pgrep -x slipterm`.
- **Никогда не делайте `git push` без проверки `git fetch origin` и `git log HEAD..origin/main`.** Не использовать `git reset --hard` или force push. При коммитах на этой машине git user.name/email могут быть не заданы глобально — проверяйте `git config` (в репозитории настроен локально `Danila <58772219+danila-panteleev@users.noreply.github.com>`).
- После любых `Edit`/`Write` следите, чтобы комментарии, `README.md` и `AGENTS.md` не расходились с реальным поведением кода.

## 6. Рабочие журналы проекта
Проект ведётся вместе с журналами в корне (поддерживайте их при крупных изменениях):
- `README.md` — пользовательская документация (запуск, архитектура, флаги, API поведение).
- `LEARNINGS.md` — технические выводы и подводные камни (Kimi ACP, SSH, SQLite, Go stdlib, инструменты агента).
- `PROGRESS.md` — что уже сделано и проверено, текущее развёрнутое состояние.
- `BACKLOG.md` — план дальнейших улучшений и известные ограничения.
