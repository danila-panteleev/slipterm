import { useState } from 'react';
import {
  ChevronDown, ChevronRight, Folder, FolderPlus, MessageSquare, Plus, Server as ServerIcon,
  SquareTerminal, Trash2, Pencil, Sparkles,
} from 'lucide-react';
import type { Server } from '../types';
import { useStore } from '../store';
import { api } from '../api';
import UserKeyBox from './UserKeyBox';

interface Props {
  onAddServer: () => void;
  onEditServer: (s: Server) => void;
  onAddProject: (s: Server) => void;
  onRefresh: () => Promise<void>;
}

export default function Sidebar({ onAddServer, onEditServer, onAddProject, onRefresh }: Props) {
  const {
    tree, kimiStatus, expandedServers, expandedProjects, runStatus,
    toggleServer, toggleProject, openSessionTab, openTerminalTab, activeTabId,
  } = useStore();
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renameVal, setRenameVal] = useState('');
  const [hoverId, setHoverId] = useState<string | null>(null);

  const activeSessionId = (() => {
    const t = useStore.getState().tabs.find((x) => x.id === activeTabId);
    return t && t.type === 'chat' ? t.sessionId : null;
  })();

  const handleDeleteServer = async (s: Server) => {
    if (!window.confirm(`Удалить сервер «${s.name}» из SlipTerm? Его проекты и сессии будут удалены (файлы на сервере не тронутся).`)) return;
    await api.deleteServer(s.id);
    await onRefresh();
  };

  const handleDeleteProject = async (pId: string, name: string) => {
    if (!window.confirm(`Удалить проект «${name}» из списка? Файлы на удалённом сервере останутся.`)) return;
    await api.deleteProject(pId);
    await onRefresh();
  };

  const handleDeleteSession = async (sId: string, title: string) => {
    if (!window.confirm(`Удалить сессию «${title}»?`)) return;
    await api.deleteSession(sId);
    await onRefresh();
  };

  const handleNewSession = async (projectId: string) => {
    const harnessId = useStore.getState().harnesses[0]?.id || 'kimi-code';
    const s = await api.createSession(projectId, undefined, harnessId);
    await onRefresh();
    useStore.getState().openSessionTab(s.id);
  };

  const commitRename = async (id: string) => {
    const title = renameVal.trim();
    if (title) {
      await api.renameSession(id, title).catch(() => {});
      await onRefresh();
    }
    setRenamingId(null);
  };

  return (
    <aside className="sidebar">
      <div className="sidebar-brand">
        <div className="brand-logo"><Sparkles size={18} /></div>
        <div>
          <div className="brand-title">SlipTerm</div>
          <div className="brand-sub">Kimi Code over SSH</div>
        </div>
      </div>

      <div className="kimi-status-card" title={kimiStatus ? `${kimiStatus.bin}\n${kimiStatus.version}` : 'Проверка Kimi Code…'}>
        <span className={`status-dot ${kimiStatus?.found && kimiStatus?.logged_in ? 'green' : 'amber'}`} />
        <div className="kimi-status-text">
          <div className="kimi-status-name">Kimi Code CLI</div>
          <div className="kimi-status-detail">
            {!kimiStatus ? 'Проверка…' : !kimiStatus.found ? 'Бинарник не найден' : !kimiStatus.logged_in ? 'Требуется kimi login' : `${kimiStatus.version || 'готов'}`}
          </div>
        </div>
      </div>

      <div className="sidebar-section-head">
        <span>Серверы</span>
        <button className="icon-btn accent" onClick={onAddServer} title="Добавить сервер">
          <Plus size={15} />
        </button>
      </div>

      <div className="sidebar-tree">
        {tree.servers.length === 0 && (
          <div className="empty-sidebar">
            <ServerIcon size={28} strokeWidth={1.4} />
            <p>Пока нет серверов</p>
            <p className="muted small">Добавьте SSH-сервер по ключу или паролю — ничего устанавливать на него не нужно.</p>
            <button className="btn primary small" onClick={onAddServer}>+ Добавить сервер</button>
          </div>
        )}

        {tree.servers.map((srv) => {
          const open = !!expandedServers[srv.id];
          const projs = tree.projects.filter((p) => p.server_id === srv.id);
          return (
            <div key={srv.id} className="tree-group">
              <div
                className="tree-row server-row"
                onClick={() => toggleServer(srv.id)}
                onMouseEnter={() => setHoverId(srv.id)}
                onMouseLeave={() => setHoverId(null)}
              >
                {open ? <ChevronDown size={14} className="chev" /> : <ChevronRight size={14} className="chev" />}
                <ServerIcon size={15} className="node-icon server-icon" />
                <span className="node-label" title={`${srv.username}@${srv.host}:${srv.port}`}>{srv.name}</span>
                <div className={`row-actions ${hoverId === srv.id ? 'visible' : ''}`} onClick={(e) => e.stopPropagation()}>
                  <button className="icon-btn" title="Терминал сервера" onClick={() => openTerminalTab(srv.id, srv.name)}>
                    <SquareTerminal size={14} />
                  </button>
                  <button className="icon-btn" title="Добавить проект (папку)" onClick={() => onAddProject(srv)}>
                    <FolderPlus size={14} />
                  </button>
                  <button className="icon-btn" title="Изменить сервер" onClick={() => onEditServer(srv)}>
                    <Pencil size={13} />
                  </button>
                  <button className="icon-btn danger" title="Удалить сервер" onClick={() => handleDeleteServer(srv)}>
                    <Trash2 size={13} />
                  </button>
                </div>
              </div>

              {open && (
                <div className="tree-children">
                  {projs.length === 0 && (
                    <div className="tree-hint" onClick={() => onAddProject(srv)}>+ Выбрать папку проекта</div>
                  )}
                  {projs.map((proj) => {
                    const pOpen = !!expandedProjects[proj.id];
                    const sessions = tree.sessions.filter((s) => s.project_id === proj.id);
                    return (
                      <div key={proj.id} className="tree-group">
                        <div
                          className="tree-row project-row"
                          onClick={() => toggleProject(proj.id)}
                          onMouseEnter={() => setHoverId(proj.id)}
                          onMouseLeave={() => setHoverId(null)}
                        >
                          {pOpen ? <ChevronDown size={13} className="chev" /> : <ChevronRight size={13} className="chev" />}
                          <Folder size={14} className="node-icon folder-icon" />
                          <span className="node-label" title={proj.remote_path}>{proj.name}</span>
                          <div className={`row-actions ${hoverId === proj.id ? 'visible' : ''}`} onClick={(e) => e.stopPropagation()}>
                            <button className="icon-btn" title="Новая сессия (контекстное окно)" onClick={() => handleNewSession(proj.id)}>
                              <Plus size={14} />
                            </button>
                            <button className="icon-btn" title="Терминал в папке проекта" onClick={() => openTerminalTab(srv.id, srv.name, proj.remote_path, proj.name)}>
                              <SquareTerminal size={13} />
                            </button>
                            <button className="icon-btn danger" title="Удалить проект из списка" onClick={() => handleDeleteProject(proj.id, proj.name)}>
                              <Trash2 size={13} />
                            </button>
                          </div>
                        </div>

                        {pOpen && (
                          <div className="tree-children sessions-children">
                            {sessions.length === 0 && (
                              <div className="tree-hint" onClick={() => handleNewSession(proj.id)}>+ Новая сессия</div>
                            )}
                            {sessions.map((sess) => {
                              const isActive = activeSessionId === sess.id;
                              const running = runStatus[sess.id] === 'running';
                              return (
                                <div
                                  key={sess.id}
                                  className={`tree-row session-row ${isActive ? 'active' : ''}`}
                                  onClick={() => openSessionTab(sess.id)}
                                  onMouseEnter={() => setHoverId(sess.id)}
                                  onMouseLeave={() => setHoverId(null)}
                                >
                                  <MessageSquare size={13} className="node-icon session-icon" />
                                  {renamingId === sess.id ? (
                                    <input
                                      className="inline-input"
                                      autoFocus
                                      value={renameVal}
                                      onChange={(e) => setRenameVal(e.target.value)}
                                      onBlur={() => commitRename(sess.id)}
                                      onKeyDown={(e) => {
                                        if (e.key === 'Enter') commitRename(sess.id);
                                        if (e.key === 'Escape') setRenamingId(null);
                                      }}
                                      onClick={(e) => e.stopPropagation()}
                                    />
                                  ) : (
                                    <span
                                      className="node-label"
                                      onDoubleClick={(e) => {
                                        e.stopPropagation();
                                        setRenamingId(sess.id);
                                        setRenameVal(sess.title);
                                      }}
                                    >
                                      {sess.title}
                                    </span>
                                  )}
                                  <span className="harness-mini" title={`Харнесс: ${sess.harness === 'kimi-code' ? 'Kimi Code' : sess.harness}`}>Kimi</span>
                                  {running && <span className="running-dot" title="Агент работает" />}
                                  <div className={`row-actions ${hoverId === sess.id ? 'visible' : ''}`} onClick={(e) => e.stopPropagation()}>
                                    <button
                                      className="icon-btn"
                                      title="Переименовать"
                                      onClick={() => { setRenamingId(sess.id); setRenameVal(sess.title); }}
                                    >
                                      <Pencil size={12} />
                                    </button>
                                    <button className="icon-btn danger" title="Удалить сессию" onClick={() => handleDeleteSession(sess.id, sess.title)}>
                                      <Trash2 size={12} />
                                    </button>
                                  </div>
                                </div>
                              );
                            })}
                          </div>
                        )}
                      </div>
                    );
                  })}
                  <div className="tree-add-line" onClick={() => onAddProject(srv)}>+ Проект</div>
                </div>
              )}
            </div>
          );
        })}
      </div>
      <UserKeyBox variant="sidebar" />
    </aside>
  );
}
