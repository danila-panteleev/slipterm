import { useCallback, useEffect, useState } from 'react';
import { Plus, Server as ServerIcon, SquareTerminal, Sparkles, X } from 'lucide-react';
import { api } from './api';
import { connectWS, reconnectWS } from './ws';
import { setToken } from './auth';
import { useStore } from './store';
import type { Server } from './types';
import Sidebar from './components/Sidebar';
import ServerModal from './components/ServerModal';
import ProjectModal from './components/ProjectModal';
import ChatView from './components/ChatView';
import TerminalView from './components/TerminalView';

export default function App() {
  const { tree, tabs, activeTabId, setTree, setKimiStatus, setHarnesses, setActiveTab, closeTab, openSessionTab, openTerminalTab } = useStore();
  const [serverModal, setServerModal] = useState<{ open: boolean; server?: Server }>({ open: false });
  const [projectServer, setProjectServer] = useState<Server | null>(null);
  const [authNeeded, setAuthNeeded] = useState(false);
  const [tokenInput, setTokenInput] = useState('');

  useEffect(() => {
    const onUnauth = () => setAuthNeeded(true);
    window.addEventListener('slipterm-unauthorized', onUnauth);
    return () => window.removeEventListener('slipterm-unauthorized', onUnauth);
  }, []);

  const refreshTree = useCallback(async () => {
    try {
      const t = await api.tree();
      setTree(t);
    } catch { /* ignore */ }
  }, [setTree]);

  useEffect(() => {
    refreshTree();
    api.kimiStatus().then(setKimiStatus).catch(() => {});
    api.harnesses().then(setHarnesses).catch(() => {});
    connectWS();
    const t = window.setInterval(refreshTree, 20000);
    return () => window.clearInterval(t);
  }, [refreshTree, setKimiStatus, setHarnesses]);

  const submitToken = () => {
    setToken(tokenInput);
    setTokenInput('');
    setAuthNeeded(false);
    reconnectWS();
    refreshTree();
    api.kimiStatus().then(setKimiStatus).catch(() => {});
  };

  const tabLabel = (t: (typeof tabs)[number]) => {
    if (t.type === 'terminal') return `Терминал: ${t.cwdLabel || t.serverName}`;
    const s = tree.sessions.find((x) => x.id === t.sessionId);
    return s?.title || 'Сессия';
  };

  return (
    <div className="app-shell">
      <Sidebar
        onAddServer={() => setServerModal({ open: true })}
        onEditServer={(s) => setServerModal({ open: true, server: s })}
        onAddProject={(s) => setProjectServer(s)}
        onRefresh={refreshTree}
      />

      <main className="main-area">
        {tabs.length > 0 && (
          <div className="tab-bar">
            {tabs.map((t) => {
              const active = t.id === activeTabId;
              return (
                <div key={t.id} className={`tab ${active ? 'active' : ''}`} onClick={() => setActiveTab(t.id)}>
                  {t.type === 'chat' ? <Sparkles size={13} className="tab-icon" /> : <SquareTerminal size={13} className="tab-icon" />}
                  <span className="tab-title">{tabLabel(t)}</span>
                  <button className="tab-close" onClick={(e) => { e.stopPropagation(); closeTab(t.id); }}>
                    <X size={12} />
                  </button>
                </div>
              );
            })}
          </div>
        )}

        <div className="workspace-area">
          {tabs.length === 0 && (
            <div className="landing">
              <div className="landing-badge"><Sparkles size={22} /></div>
              <h1>Kimi Code на любом сервере — без установки</h1>
              <p className="landing-sub">
                Харнесс Kimi Code работает централизованно, а команды, файлы и поиск выполняются на удалённых серверах через SSH-туннели.
              </p>
              <div className="steps-grid">
                <div className="step-card">
                  <div className="step-num">1</div>
                  <h4>Добавьте серверы</h4>
                  <p>Поддерживаются ключи и пароли SSH. Серверами можно управлять в сайдбаре.</p>
                  <button className="btn primary small" onClick={() => setServerModal({ open: true })}><Plus size={14} /> Добавить сервер</button>
                </div>
                <div className="step-card">
                  <div className="step-num">2</div>
                  <h4>Выберите папку проекта</h4>
                  <p>Разверните сервер в сайдбаре и выберите папку на нём по SFTP или создайте новую.</p>
                </div>
                <div className="step-card">
                  <div className="step-num">3</div>
                  <h4>Откройте сессии и терминал</h4>
                  <p>Внутри папки создавайте контекстные окна с Kimi, а к серверу подключайте живой терминал.</p>
                  {tree.sessions.length > 0 && (
                    <button className="btn secondary small" onClick={() => openSessionTab(tree.sessions[0].id)}>Открыть последнюю сессию</button>
                  )}
                  {tree.servers.length > 0 && tree.sessions.length === 0 && (
                    <button className="btn secondary small" onClick={() => openTerminalTab(tree.servers[0].id, tree.servers[0].name)}>
                      <ServerIcon size={14} /> Терминал к серверу
                    </button>
                  )}
                </div>
              </div>
            </div>
          )}

          {tabs.map((t) => {
            const active = t.id === activeTabId;
            return (
              <div key={t.id} className="tab-pane" style={{ display: active ? 'flex' : 'none' }}>
                {t.type === 'chat'
                  ? <ChatView sessionId={t.sessionId} active={active} />
                  : <TerminalView serverId={t.serverId} cwd={t.cwd} active={active} label={`${t.serverName}${t.cwd ? ':' + t.cwd : ''}`} />}
              </div>
            );
          })}
        </div>
      </main>

      {serverModal.open && (
        <ServerModal server={serverModal.server} onClose={() => setServerModal({ open: false })} onSaved={refreshTree} />
      )}
      {projectServer && (
        <ProjectModal server={projectServer} onClose={() => setProjectServer(null)} onSaved={refreshTree} />
      )}

      {authNeeded && (
        <div className="modal-backdrop">
          <div className="modal" style={{ maxWidth: 440 }}>
            <div className="modal-head"><h3>Требуется токен доступа</h3></div>
            <div className="modal-body">
              <p className="muted small" style={{ margin: 0 }}>
                Этот экземпляр SlipTerm открыт по сети и защищён токеном. Введите токен из ссылки/лога сервера (или сразу откройте полную ссылку вида <code>?token=...</code>).
              </p>
              <input
                className="mono"
                value={tokenInput}
                onChange={(e) => setTokenInput(e.target.value)}
                placeholder="Токен доступа SlipTerm"
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && tokenInput.trim()) submitToken();
                }}
              />
            </div>
            <div className="modal-foot">
              <div className="spacer" />
              <button className="btn primary" disabled={!tokenInput.trim()} onClick={submitToken}>Войти</button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
