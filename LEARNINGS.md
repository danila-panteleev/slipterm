# LEARNINGS.md — технические выводы и подводные камни

Фиксируются выводы из реального исследования бинарника Kimi Code 2.8.1, тестов и живого запуска (дата начала: 2026-12-24).

## 1. Kimi Code 2.8.1 в режиме `kimi acp`
Проверено как чтением строк/схем zod внутри бинарника `~/.kimi-code/bin/kimi`, так и живыми пробниками.

- **Транспорт — NDJSON, а не Content-Length фреймы LSP:** по одному JSON-RPC 2.0 сообщению на строку (`\n`) в stdin/stdout процесса `kimi acp`. Клиентские stdout-сообщения логируются в stderr Kimi — stderr можно перенаправлять в лог, на протокол не влияет.
- **Рукопожатие `initialize`:** параметры `{protocolVersion: 1, clientCapabilities: {fs: {readTextFile: true, writeTextFile: true}, terminal: true}, clientInfo: {name, version}}`. Ответ содержит `agentCapabilities` (`loadSession: true`, `sessionCapabilities` с `resume`, `list`, `close`, `fork`, `mcpCapabilities: {http: true, sse: true}`) и `authMethods` (terminal login `kimi login`).
- **`session/new` возвращает полные опции:**
  - `configOptions`: массив селекторов `{type: "select", id, name, category, currentValue, options: [{value, name, description?}]}`:
    - `id: "model"` — все модели из конфига пользователя с красивыми именами (`K2.8 Preview`, `K3.2 Flash`, …), `currentValue` вида `kimi-code/k3.2-flash`;
    - `id: "thinking"` — `low`/`high`/`max`, названия вида `Thinking High`;
    - `id: "mode"` — `default`/`plan`/`auto`/`yolo` с описаниями (`modes.availableModes` дублирует режимы).
  - Менять опции лучше через `session/set_config_option` `{sessionId, configId, value}` (для режима есть fallback `session/set_mode` `{sessionId, modeId}`). Ответ `set_config_option` содержит обновлённый полный `configOptions`.
  - Если у сессии ещё не было `session/new` в текущем процессе, хочется показать эти селекторы в UI — можно сделать **одну каталожную ACP-сессию** (`session/new` в отдельной папке с `mcpServers: []`), взять её `configOptions` и закрыть её `session/close`. Выбранные пользователем значения применять на реальной сессии до `session/prompt`.
  - `session/resume` может вернуть пустой `configOptions` — на этот случай у нас подменяются кэшированным каталогом + сохранёнными `options`.
- **Какие инструменты реально перехватываются (`packages/acp-server`):**
  - `AcpProcessService.spawn` перехватывает **только** `isBashToolInvocation(args, options)`: `args.length === 2 && args[0] === "-c" && options.env.NO_COLOR === "1" && options.env.TERM === "dumb"`. Всё остальное уходит в `this.local.spawn` — **локально** на машине, где запущен `kimi acp`.
  - `AcpHostFileSystem` маршрутизирует на клиент через `fs/read_text_file`/`fs/write_text_file` только `readText`, `writeText`, `appendText`, `readLines` и `writeBytes` (utf-8 текст). Методы `stat`, `lstat`, `realpath`, `readdir`, `walk`, `mkdir`, `remove`, `readBytes`, `readFileHead`, `createExclusive` — идут в локальный `HostFileSystem`!
  - Поэтому встроенные `Glob`/`Grep` (работают через локальный `walk`/процесс) в этой версии Kimi ACP **небезопасны для централизованного SSH-сценария** — их обязательно надо блокировать и подменять своими SSH-инструментами через MCP.
- **Параметры `terminal/*` и `fs/*` из схем zod ACP:**
  - `fs/read_text_file`: `{sessionId, path, line?, limit?}` → ответ `{content: string}`.
  - `fs/write_text_file`: `{sessionId, path, content}` → ответ `{}` (пустой объект, не null).
  - `terminal/create`: `{sessionId, command, args, env: [{name, value}], cwd?, outputByteLimit?}` → ответ `{terminalId}`. `env` — **массив объектов**, не map.
  - `terminal/output`: `{sessionId, terminalId}` → `{output: string, truncated: bool, exitStatus?: {exitCode, signal}}` (exitStatus опущен/отсутствует пока процесс работает). Kimi поллит `terminal/output` каждые 250 мс (`OUTPUT_POLL_MS`) и сам режет вывод — поэтому в `terminal/output` надо отдавать накопленный output с начала (с учётом обрезки от начала при переполнении лимита), а не только дельту!
  - `terminal/wait_for_exit` → `{exitCode, signal?}` (int exitCode).
  - `terminal/kill`, `terminal/release` → `{}`.
- **`session/prompt` и стрим:** `{sessionId, prompt: [{type: "text", text}]}` → ответ приходит **в конце всего хода** `{stopReason: "end_turn"|"cancelled"|...}`. Пока ход идёт, агент шлёт нотификации `session/update` `{sessionId, update: {sessionUpdate, ...}}` с типами `agent_message_chunk` (`content: {type:"text", text}`), `agent_thought_chunk`, `tool_call`, `tool_call_update`, `plan`, `current_mode_update`, `config_option_update`, `session_info_update` (с авто-заголовком `title` по первому сообщению — штатно обновляем в БД и сайдбаре!), `available_commands_update`.
  - У `tool_call_update` поля приходят частично — сливаем по ключам в существующий элемент по `toolCallId` (иначе теряем `command` или `rawInput`).
  - Slash-команды приходят в `available_commands_update` сразу после `session/new` (14 штук: `/compact`, `/status`, `/usage`, `/mcp`, `/tasks` и т.д.). Отправляются модели/агенту как обычный prompt-текст, начинающийся с `/`.
- **Отмена и завершение:** `session/cancel` — это **нотификация** (без `id`), параметры `{sessionId}`. Входящие запросы от агента (`terminal/*`, `fs/*`, `session/request_permission`) обязательно обрабатывать в отдельных горутинах — `terminal/wait_for_exit` и `request_permission` могут ждать минутами, а следующие запросы от агента продолжают приходить.
- **`session/request_permission`:** ответ `{outcome: {outcome: "selected", optionId}}` либо `{outcome: {outcome: "cancelled"}}`. `options` содержат `kind` вида `allow_once`, `reject_once` — по префиксу `reject` находится вариант авто-отказа для запрещённых `Glob`/`Grep`.
- **Формат правил локального конфига:** `.kimi-code/local.toml` в корне cwd (`projectRoot`), таблица массива `[[permission.rules]]` с полями `{decision: "deny", pattern: "Glob", scope: "project", reason: "..."}` (`pattern` без скобок матчит имя инструмента целиком).
- **Проверено в живом E2E:** убийство процесса `kimi acp` (`SIGKILL`) и последующее `session/resume` на новом процессе полностью восстанавливает контекст диалога — Kimi вспомнил слово из файла без повторного чтения и без инструментов.

## 2. `golang.org/x/crypto/ssh` и SFTP
- Один `*ssh.Client` отлично мультиплексирует множество каналов (`client.NewSession()` на каждую команду/SFTP/PTY). Keepalive через `client.SendRequest("keepalive@openssh.com", false, nil)` дешёвый.
- `ssh.Dial` не принимает `context.Context` для handshake — чтобы уважать таймаут/отмену, поднимаем `net.Dialer.DialContext`, ставим `conn.SetDeadline(...)` на время handshake (`ssh.NewClientConn`) и снимаем deadline (`SetDeadline(time.Time{})`) после успешного подключения, чтобы не убить долгоживущий канал.
- `BuildCommandLine`: `cd '<quoted>' && export KEY='<quoted>'; exec '<cmd>' '<arg>'...` передаётся в `session.Start(cmdLine)` — удалённый sshd выполняет её через login shell `-c`. Это работает с bash/sh/zsh без требования bash на удалённой машине.
- `session.Stdout` и `session.Stderr` можно направить в один потокобезопасный `OutputBuffer` (для ACP terminal нужен объединённый вывод — так ожидает `AcpTerminalProcess`, который сам закрывает свой stderr). При превышении `outputByteLimit` срезаем **старое** начало буфера и ставим `truncated = true`.
- В `sftp.ReadDir` `info.IsDir()` не разворачивает симлинки на каталоги — для файлового браузера лучше проверять `c.Stat(fullPath)` (Stat, не Lstat) и пропускать ошибки доступа.
- **Подвох тестового SSH-сервера:** `cmd.Stdin = ch` (`ssh.Channel` — не `*os.File`) заставляет `os/exec` создать `io.Copy` горутину, которую `cmd.Wait()` ждёт до EOF канала. Если `sh` завершился, а клиент EOF не послал, `Wait()` висит вечно. Лечение: передавать в `cmd.Stdin` читающий конец настоящего `os.Pipe()` (тогда `exec` передаёт fd напрямую без своей copy-горутины), а копирование `ch → pipeWriter` делать своей горутиной и закрывать writer при завершении процесса. Для `"exec"` команд stdin вообще оставлять `nil` (`/dev/null`).
- Чтобы убивание SSH-сессии убивало и внучатые процессы (`sh -c "sleep 30"`), на сервере-процессе запускаем через `Setpgid: true` и убиваем группу `syscall.Kill(-pid, SIGKILL)`; на реальном OpenSSH при закрытии сессии sshd шлёт SIGHUP процессам сессии, а мы также шлём `ssh.SIGKILL` и `session.Close()`.

## 3. SQLite в Go (`modernc.org/sqlite`)
- Нужны два `*sql.DB` на один файл с `_pragma=journal_mode(WAL)`, `_pragma=synchronous(NORMAL)`, `_pragma=busy_timeout(10000)`, `_pragma=foreign_keys(1)`: `wdb.SetMaxOpenConns(1)` (писатель один — `database is locked` не возникает) и `rdb.SetMaxOpenConns(16)` (читатели в WAL не блокируют писателя).
- Проверено тестом: 40 параллельных сессий пишут по 40 `UpsertEvent` и одновременно читают историю — 0 ошибок.
- **Миграции через `PRAGMA table_info`:** обязательно закрыть `rows.Close()` **до** выполнения `ALTER TABLE` на том же `wdb` с `MaxOpenConns(1)` — иначе соединение занято чтением PRAGMA и `Exec` встанет в вечный дедлок на пуле соединений!
- `UpsertEvent` через `INSERT ... ON CONFLICT(session_id, seq) DO UPDATE` позволяет батчеру перезаписывать одну и ту же строку чанков с растущим `text` — история компактная (одна строка = один пузырь сообщения / одна карточка инструмента).

## 4. Go стандартная библиотека и HTTP/WebSocket
- Go 1.22+ `http.ServeMux`: смешение метода-специфичного паттерна `GET /` и бесметодного `/mcp/` вызывает panic на старте (`conflicts with pattern...`). Если одни маршруты бесметодные (catch-all `/` для SPA-статики), соседние широкие паттерны тоже должны быть бесметодными или строго более специфичными (`/api/...` с конкретными методами отлично сосуществуют с `/mcp/` и `/`).
- Токен middleware на сетевом bind должен защищать **только `/api/`** (кроме `/api/health`), а `/mcp/` уже защищён своим неугадываемым токеном сессии. Если защищать `GET /` (index.html), браузер получает JSON 401 вместо приложения — и пользователь вообще не видит форму ввода токена! Проверено вживую в браузере.
- WebSocket клиенты (Node 22 native `WebSocket` и браузер) не умеют произвольные заголовки — поэтому токен для WS принимаем и через query-параметр `?token=...` (рядом с `X-SlipTerm-Token` header и `Authorization: Bearer`). Сравнение — через `subtle.ConstantTimeCompare`.

## 5. Уроки организации работы самого агента-разработчика
- **Параллельные Edit + Bash тест/сборка:** уже не раз давали компиляцию/тесты по старому содержимому файлов (`go test` видел старый `ssh.Config`, `npm run build` упаковывал старый JSX, хотя правки в итоге проходили). Жёсткое правило: никаких Bash сборок/тестов в одном сообщении с Edit/Write по тем же файлам — всегда следующим шагом.
- **`pgrep -f <строка>` самоубивает команду:** строка поиска входит в аргументы самого bash-скрипта → `kill` убивает текущий shell (получали exit code -1 без лога). Использовать `pgrep -x slipterm` по имени исполняемого файла.
- **Python/heredoc при записи JS внутри Go backtick-строк:** двойной бэкслеш `\\n` в raw string Go превращался в буквальный `\n` у Node, а `\\` в JSON параметрах инструмента путал подсчёт экранирований. Проверять содержимое через `Read`/`grep` перед интерпретацией ошибок.
- Файл `/tmp/...` временных скриптов E2E и проверка через `node --check` перед запуском экономят минуты на поиске ошибок синтаксиса в mock-скриптах.
