import { useEffect, useMemo, useRef, useState } from 'react';
import ReactMarkdown from 'react-markdown';
import {
  AlertTriangle, Brain, CheckCircle2, ChevronDown, ChevronRight, ClipboardList, Flame,
  Loader2, Send, Server as ServerIcon, Shield, SlidersHorizontal, Sparkles, Square, SquareTerminal, Wrench, Zap,
} from 'lucide-react';
import { useStore } from '../store';
import { api } from '../api';
import { sendWS } from '../ws';
import type { ChatItem, ConfigOption, SlashCommand, ToolContent } from '../types';

interface Props {
  sessionId: string;
  active: boolean;
}

export default function ChatView({ sessionId, active }: Props) {
  const {
    tree, items, itemsLoaded, runStatus, runError, configOptions, commands, harnesses, permissions,
    setSessionItems, setRunStatus, setConfigOptions, setCommands, setPermissions, openTerminalTab,
  } = useStore();
  const [input, setInput] = useState('');
  const [slashIdx, setSlashIdx] = useState(0);
  const [slashClosed, setSlashClosed] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const stickRef = useRef(true);

  const session = tree.sessions.find((s) => s.id === sessionId);
  const project = session ? tree.projects.find((p) => p.id === session.project_id) : undefined;
  const server = project ? tree.servers.find((s) => s.id === project.server_id) : undefined;
  const harnessInfo = harnesses.find((h) => h.id === (session?.harness || 'kimi-code'));

  useEffect(() => {
    api.sessionEvents(sessionId).then((evs) => setSessionItems(sessionId, evs)).catch(() => {});
    api.sessionRuntime(sessionId).then((r) => {
      setRunStatus(sessionId, r.running ? 'running' : 'idle');
      setConfigOptions(sessionId, r.config_options || []);
      setCommands(sessionId, r.commands || []);
      setPermissions(sessionId, r.permissions || []);
    }).catch(() => {});
  }, [sessionId]);

  const list = useMemo(() => {
    const map = items[sessionId] || {};
    return Object.values(map).sort((a, b) => a.seq - b.seq);
  }, [items, sessionId]);

  useEffect(() => {
    if (stickRef.current && scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
    }
  }, [list.length, list[list.length - 1]]);

  useEffect(() => {
    if (active) stickRef.current = true;
  }, [active]);

  const status = runStatus[sessionId] || 'idle';
  const isRunning = status === 'running' || status === 'pending';
  const opts = useMemo(() => sortConfigOptions(configOptions[sessionId] || []), [configOptions, sessionId]);
  const cmds = commands[sessionId] || [];
  const perms = Object.values(permissions[sessionId] || {});
  const errorText = runError[sessionId];

  const slashMatches = useMemo(() => {
    if (slashClosed) return [];
    if (!/^\/[^\s]*$/.test(input)) return [];
    const q = input.slice(1).toLowerCase();
    return cmds.filter((c) => c.name.toLowerCase().includes(q)).slice(0, 8);
  }, [input, cmds, slashClosed]);

  const slashOpen = slashMatches.length > 0 && !(slashMatches.length === 1 && slashMatches[0].name === input.slice(1));

  const applySlash = (c: SlashCommand) => {
    setInput(`/${c.name} `);
    setSlashClosed(true);
    window.setTimeout(() => inputRef.current?.focus(), 0);
  };

  const handleSend = () => {
    const text = input.trim();
    if (!text || isRunning) return;
    stickRef.current = true;
    setInput('');
    setSlashClosed(false);
    setRunStatus(sessionId, 'running');
    sendWS({ type: 'send', session_id: sessionId, text });
  };

  const handleConfig = (opt: ConfigOption, value: string) => {
    const next = opts.map((o) => (o.id === opt.id ? { ...o, currentValue: value } : o));
    setConfigOptions(sessionId, next);
    sendWS({ type: 'set_config', session_id: sessionId, config_id: opt.id, value });
  };

  return (
    <div className="chat-view">
      <div className="chat-header">
        <div className="crumbs">
          <span className="crumb muted">{server?.name || '…'}</span>
          <span className="crumb-sep">/</span>
          <span className="crumb muted">{project?.name || '…'}</span>
          <span className="crumb-sep">/</span>
          <span className="crumb strong">{session?.title || 'Сессия'}</span>
        </div>
        <div className="chat-header-right">
          <span className="harness-badge">{harnessInfo?.name || 'Kimi Code'}</span>
          {server && (
            <button
              className="btn secondary small"
              title={project ? `SSH терминал в ${project.remote_path}` : 'Терминал сервера'}
              onClick={() => openTerminalTab(server.id, server.name, project?.remote_path, project?.name)}
            >
              <SquareTerminal size={14} /> Терминал
            </button>
          )}
        </div>
      </div>

      {project && (
        <div className="project-path-bar mono" title={project.remote_path}>
          <ServerIcon size={12} /> {project.remote_path}
          <span className={`run-pill ${status}`}>{isRunning ? 'Kimi работает…' : status === 'cancelled' ? 'Остановлено' : 'Готово'}</span>
        </div>
      )}

      <div
        className="chat-scroll"
        ref={scrollRef}
        onScroll={() => {
          const el = scrollRef.current;
          if (el) stickRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        {!itemsLoaded[sessionId] && <div className="center-hint">Загрузка истории…</div>}
        {itemsLoaded[sessionId] && list.length === 0 && (
          <div className="chat-welcome">
            <div className="chat-welcome-title">Контекстное окно готово</div>
            <p className="muted">
              Сессия {harnessInfo?.name || 'Kimi Code'} через SSH-мост на сервере{server ? ` «${server.name}»` : ''}{project ? ` в папке ${project.remote_path}` : ''}.
              Ниже можно заранее выбрать модель, режим и силу размышления — они применятся с первым сообщением.
            </p>
            <div className="example-chips">
              {['Покажи структуру проекта и скажи, что это за код', 'Выполни git status и git log -5', 'Найди все TODO в коде и перечисли их'].map((ex) => (
                <button key={ex} className="chip" onClick={() => { setInput(ex); inputRef.current?.focus(); }}>{ex}</button>
              ))}
            </div>
          </div>
        )}

        {list.map((it) => (
          <MessageRow key={it.seq} item={it} />
        ))}

        {isRunning && list.length > 0 && (
          <div className="typing-indicator"><Loader2 size={14} className="spin" /> Kimi обдумывает и выполняет инструменты…</div>
        )}
        {status === 'error' && errorText && (
          <div className="alert alert-err"><AlertTriangle size={16} /><span>{errorText}</span></div>
        )}
      </div>

      {perms.length > 0 && (
        <div className="permissions-panel">
          {perms.map((p) => {
            const cmd = (p.toolCall?.rawInput as Record<string, unknown> | undefined)?.command;
            return (
              <div key={p.requestId} className="perm-card">
                <div className="perm-title">
                  <AlertTriangle size={15} /> Kimi запрашивает разрешение: <b>{p.toolCall?.title || 'инструмент'}</b>
                </div>
                {typeof cmd === 'string' && <pre className="perm-cmd mono">{cmd}</pre>}
                <div className="perm-actions">
                  {(p.options || []).map((o) => (
                    <button
                      key={o.optionId}
                      className={`btn small ${o.kind.startsWith('reject') ? 'danger-btn' : o.kind.includes('allow') ? 'primary' : 'secondary'}`}
                      onClick={() => {
                        useStore.getState().removePermission(sessionId, p.requestId);
                        sendWS({ type: 'permission_response', session_id: sessionId, request_id: p.requestId, option_id: o.optionId });
                      }}
                    >
                      {o.name}
                    </button>
                  ))}
                </div>
              </div>
            );
          })}
        </div>
      )}

      <div className="composer">
        {slashOpen && (
          <div className="slash-menu">
            <div className="slash-menu-title">Команды Kimi</div>
            {slashMatches.map((c, i) => (
              <button
                key={c.name}
                className={`slash-item ${i === slashIdx ? 'active' : ''}`}
                onMouseEnter={() => setSlashIdx(i)}
                onClick={() => applySlash(c)}
              >
                <span className="mono slash-name">/{c.name}</span>
                <span className="slash-desc">{c.description || ''}</span>
                {c.input?.hint && <span className="muted small mono">{c.input.hint}</span>}
              </button>
            ))}
          </div>
        )}

        <div className="composer-input-row">
          <textarea
            ref={inputRef}
            value={input}
            onChange={(e) => { setInput(e.target.value); setSlashIdx(0); setSlashClosed(false); }}
            placeholder={isRunning ? 'Kimi выполняет задачу — можно остановить или дождаться…' : 'Сообщение Kimi или / для команды… (Enter — отправить, Shift+Enter — перенос)'}
            rows={2}
            onKeyDown={(e) => {
              if (slashOpen) {
                if (e.key === 'ArrowDown') { e.preventDefault(); setSlashIdx((slashIdx + 1) % slashMatches.length); return; }
                if (e.key === 'ArrowUp') { e.preventDefault(); setSlashIdx((slashIdx - 1 + slashMatches.length) % slashMatches.length); return; }
                if (e.key === 'Escape') { e.preventDefault(); setSlashClosed(true); return; }
                if (e.key === 'Tab') { e.preventDefault(); applySlash(slashMatches[slashIdx] || slashMatches[0]); return; }
                if (e.key === 'Enter' && !e.shiftKey) {
                  e.preventDefault();
                  const sel = slashMatches[slashIdx] || slashMatches[0];
                  if (input.slice(1).toLowerCase() === sel.name.toLowerCase()) handleSend();
                  else applySlash(sel);
                  return;
                }
              }
              if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault();
                handleSend();
              }
            }}
          />
          {isRunning ? (
            <button className="btn danger-btn" onClick={() => sendWS({ type: 'cancel', session_id: sessionId })}>
              <Square size={13} /> Стоп
            </button>
          ) : (
            <button className="btn primary send-btn" onClick={handleSend} disabled={!input.trim()} title="Отправить">
              <Send size={15} />
            </button>
          )}
        </div>

        <div className="composer-toolbar">
          <div className="option-pills">
            {opts.map((opt) => (
              <OptionPill key={opt.id} opt={opt} onChange={(v) => handleConfig(opt, v)} />
            ))}
            {opts.length === 0 && <span className="muted small">Загрузка опций Kimi…</span>}
          </div>
          <div className="toolbar-right">
            {cmds.length > 0 && (
              <button
                className="slash-hint-btn mono"
                title="Команды Kimi"
                onClick={() => { setInput('/'); setSlashClosed(false); inputRef.current?.focus(); }}
              >
                /
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

function sortConfigOptions(opts: ConfigOption[]): ConfigOption[] {
  const prio = (id: string) => id === 'mode' ? 0 : id === 'model' ? 1 : id === 'thinking' ? 2 : 3;
  return [...opts].sort((a, b) => prio(a.id) - prio(b.id));
}

function optionShortName(opt: ConfigOption, value: string, name?: string): string {
  const raw = name || (opt.options || []).find((o) => o.value === value)?.name || value;
  if (opt.id === 'thinking') return raw.replace(/^Thinking\s+/i, '');
  return raw;
}

function OptionPill({ opt, onChange }: { opt: ConfigOption; onChange: (v: string) => void }) {
  const icon =
    opt.id === 'mode' ? (opt.currentValue === 'plan' ? <ClipboardList size={12} /> : opt.currentValue === 'auto' ? <Zap size={12} /> : opt.currentValue === 'yolo' ? <Flame size={12} /> : <Shield size={12} />)
    : opt.id === 'model' ? <Sparkles size={12} />
    : opt.id === 'thinking' ? <Brain size={12} />
    : <SlidersHorizontal size={12} />;

  const modeCls = opt.id === 'mode' ? ` mode-${opt.currentValue}` : '';

  if (opt.type === 'boolean') {
    const on = String(opt.currentValue) === 'true';
    return (
      <button className={`opt-pill${modeCls}`} onClick={() => onChange(on ? 'false' : 'true')} title={opt.name}>
        {icon} {opt.name}: {on ? 'on' : 'off'}
      </button>
    );
  }

  return (
    <label className={`opt-pill${modeCls}`} title={`${opt.name} — ${opt.currentValue}`}>
      {icon}
      <select value={opt.currentValue} onChange={(e) => onChange(e.target.value)}>
        {(opt.options || []).map((o) => (
          <option key={o.value} value={o.value}>{optionShortName(opt, o.value, o.name)}</option>
        ))}
      </select>
      <ChevronDown size={11} className="opt-chev" />
    </label>
  );
}

function MessageRow({ item }: { item: ChatItem }) {
  const [open, setOpen] = useState(() => item.kind !== 'tool' || (item.status !== 'completed' && item.status !== 'failed'));

  if (item.kind === 'user') {
    return (
      <div className="msg msg-user">
        <div className="user-bubble">{item.text}</div>
      </div>
    );
  }
  if (item.kind === 'assistant') {
    return (
      <div className="msg msg-assistant">
        <div className="assistant-role">Kimi</div>
        <div className="markdown">
          <ReactMarkdown>{item.text || ''}</ReactMarkdown>
        </div>
      </div>
    );
  }
  if (item.kind === 'thought') {
    return (
      <div className="thought-block">
        <button className="thought-head" onClick={() => setOpen(!open)}>
          {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
          <Brain size={13} /> Размышления модели
        </button>
        {open && <div className="thought-body">{item.text}</div>}
      </div>
    );
  }
  if (item.kind === 'plan') {
    return (
      <div className="plan-block">
        <div className="plan-title">План выполнения</div>
        {(item.entries || []).map((e, idx) => (
          <div key={idx} className="plan-entry">• {e.content || ''} <span className="muted">({e.status || ''})</span></div>
        ))}
      </div>
    );
  }
  if (item.kind === 'tool') {
    const running = item.status === 'in_progress' || item.status === 'pending';
    const failed = item.status === 'failed';
    const diffs = (item.content || []).filter((c): c is ToolContent & { path: string } => c.type === 'diff' && !!c.path);
    const hasBody = !!(item.command || item.outputText || diffs.length > 0);
    return (
      <div className={`tool-card ${failed ? 'failed' : ''}`}>
        <button className="tool-head" onClick={() => setOpen(!open)}>
          {open ? <ChevronDown size={14} className="muted" /> : <ChevronRight size={14} className="muted" />}
          <Wrench size={13} className="tool-icon" />
          <span className="tool-title">{item.title || 'Tool call'}</span>
          <span className={`tool-status ${running ? 'running' : failed ? 'failed' : 'ok'}`}>
            {running ? <Loader2 size={12} className="spin" /> : <CheckCircle2 size={12} />}
            {item.status || 'pending'}
          </span>
        </button>
        {item.command && !open && <div className="tool-cmd-preview mono">$ {item.command}</div>}
        {open && hasBody && (
          <div className="tool-body">
            {item.command && (
              <div className="code-block">
                <div className="code-label">Команда (SSH)</div>
                <pre className="mono">{item.command}</pre>
              </div>
            )}
            {item.outputText && <pre className="code-output mono">{item.outputText}</pre>}
            {diffs.map((d, i) => (
              <div key={i} className="diff-box mono">
                <div className="diff-path">{d.path}</div>
                {d.oldText && <pre className="diff-old">{d.oldText}</pre>}
                {d.newText && <pre className="diff-new">{d.newText}</pre>}
              </div>
            ))}
            {!item.outputText && item.content && item.content.length > 0 && diffs.length === 0 && (
              <pre className="code-output mono">{item.content.map((c) => c.content?.text || '').filter(Boolean).join('\n')}</pre>
            )}
          </div>
        )}
      </div>
    );
  }
  return null;
}
