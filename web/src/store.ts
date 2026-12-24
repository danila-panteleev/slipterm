import { create } from 'zustand';
import type { ChatItem, ConfigOption, HarnessInfo, KimiStatus, PermissionReq, SlashCommand, Tab, Tree } from './types';

interface AppState {
  tree: Tree;
  harnesses: HarnessInfo[];
  kimiStatus: KimiStatus | null;
  tabs: Tab[];
  activeTabId: string | null;
  expandedServers: Record<string, boolean>;
  expandedProjects: Record<string, boolean>;
  sidebarError: string | null;

  items: Record<string, Record<number, ChatItem>>;
  itemsLoaded: Record<string, boolean>;
  runStatus: Record<string, string>;
  runError: Record<string, string>;
  configOptions: Record<string, ConfigOption[]>;
  commands: Record<string, SlashCommand[]>;
  permissions: Record<string, Record<string, PermissionReq>>;

  setTree: (tree: Tree) => void;
  setHarnesses: (h: HarnessInfo[]) => void;
  setKimiStatus: (s: KimiStatus) => void;
  toggleServer: (id: string) => void;
  toggleProject: (id: string) => void;
  setExpandedServer: (id: string, v: boolean) => void;

  openSessionTab: (sessionId: string) => void;
  openTerminalTab: (serverId: string, serverName: string, cwd?: string, cwdLabel?: string) => void;
  closeTab: (tabId: string) => void;
  setActiveTab: (tabId: string) => void;

  setSessionItems: (sessionId: string, items: ChatItem[]) => void;
  upsertItem: (sessionId: string, item: ChatItem) => void;
  setRunStatus: (sessionId: string, status: string, error?: string) => void;
  setConfigOptions: (sessionId: string, opts: ConfigOption[]) => void;
  setCommands: (sessionId: string, cmds: SlashCommand[]) => void;
  setPermissions: (sessionId: string, perms: PermissionReq[]) => void;
  addPermission: (sessionId: string, p: PermissionReq) => void;
  removePermission: (sessionId: string, requestId: string) => void;
  updateSessionInTree: (s: import('./types').Session) => void;
}

export const useStore = create<AppState>((set) => ({
  tree: { servers: [], projects: [], sessions: [] },
  harnesses: [],
  kimiStatus: null,
  tabs: [],
  activeTabId: null,
  expandedServers: {},
  expandedProjects: {},
  sidebarError: null,

  items: {},
  itemsLoaded: {},
  runStatus: {},
  runError: {},
  configOptions: {},
  commands: {},
  permissions: {},

  setTree: (tree) =>
    set((st) => {
      const expandedServers = { ...st.expandedServers };
      for (const s of tree.servers) {
        if (!(s.id in expandedServers)) expandedServers[s.id] = true;
      }
      return { tree, expandedServers };
    }),
  setKimiStatus: (s) => set({ kimiStatus: s }),
  setHarnesses: (h) => set({ harnesses: h }),
  toggleServer: (id) => set((st) => ({ expandedServers: { ...st.expandedServers, [id]: !st.expandedServers[id] } })),
  toggleProject: (id) => set((st) => ({ expandedProjects: { ...st.expandedProjects, [id]: !st.expandedProjects[id] } })),
  setExpandedServer: (id, v) => set((st) => ({ expandedServers: { ...st.expandedServers, [id]: v } })),

  openSessionTab: (sessionId) =>
    set((st) => {
      const id = `chat:${sessionId}`;
      const tabs = st.tabs.some((t) => t.id === id) ? st.tabs : [...st.tabs, { id, type: 'chat', sessionId } as Tab];
      // find project to expand its ancestors
      const sess = st.tree.sessions.find((s) => s.id === sessionId);
      const expandedProjects = { ...st.expandedProjects };
      const expandedServers = { ...st.expandedServers };
      if (sess) {
        expandedProjects[sess.project_id] = true;
        const proj = st.tree.projects.find((p) => p.id === sess.project_id);
        if (proj) expandedServers[proj.server_id] = true;
      }
      return { tabs, activeTabId: id, expandedProjects, expandedServers };
    }),

  openTerminalTab: (serverId, serverName, cwd, cwdLabel) =>
    set((st) => {
      const id = `term:${serverId}:${cwd || ''}`;
      const tab: Tab = { id, type: 'terminal', serverId, serverName, cwd, cwdLabel };
      const tabs = st.tabs.some((t) => t.id === id) ? st.tabs : [...st.tabs, tab];
      return { tabs, activeTabId: id };
    }),

  closeTab: (tabId) =>
    set((st) => {
      const idx = st.tabs.findIndex((t) => t.id === tabId);
      const tabs = st.tabs.filter((t) => t.id !== tabId);
      let activeTabId = st.activeTabId;
      if (activeTabId === tabId) {
        activeTabId = tabs[Math.min(Math.max(idx, 0), tabs.length - 1)]?.id ?? null;
      }
      return { tabs, activeTabId };
    }),

  setActiveTab: (tabId) => set({ activeTabId: tabId }),

  setSessionItems: (sessionId, items) =>
    set((st) => {
      const map: Record<number, ChatItem> = {};
      for (const it of items) map[it.seq] = it;
      return {
        items: { ...st.items, [sessionId]: map },
        itemsLoaded: { ...st.itemsLoaded, [sessionId]: true },
      };
    }),

  upsertItem: (sessionId, item) =>
    set((st) => ({
      items: { ...st.items, [sessionId]: { ...(st.items[sessionId] || {}), [item.seq]: item } },
    })),

  setRunStatus: (sessionId, status, error) =>
    set((st) => ({
      runStatus: { ...st.runStatus, [sessionId]: status },
      runError: { ...st.runError, [sessionId]: error || '' },
    })),

  setConfigOptions: (sessionId, opts) =>
    set((st) => ({ configOptions: { ...st.configOptions, [sessionId]: opts } })),

  setCommands: (sessionId, cmds) =>
    set((st) => ({ commands: { ...st.commands, [sessionId]: cmds || [] } })),

  setPermissions: (sessionId, perms) =>
    set((st) => {
      const map: Record<string, PermissionReq> = {};
      for (const p of perms || []) map[p.requestId] = p;
      return { permissions: { ...st.permissions, [sessionId]: map } };
    }),

  addPermission: (sessionId, p) =>
    set((st) => ({
      permissions: {
        ...st.permissions,
        [sessionId]: { ...(st.permissions[sessionId] || {}), [p.requestId]: p },
      },
    })),

  removePermission: (sessionId, requestId) =>
    set((st) => {
      const cur = { ...(st.permissions[sessionId] || {}) };
      delete cur[requestId];
      return { permissions: { ...st.permissions, [sessionId]: cur } };
    }),

  updateSessionInTree: (s) =>
    set((st) => {
      const sessions = st.tree.sessions.map((x) => (x.id === s.id ? { ...x, ...s } : x));
      const exists = sessions.some((x) => x.id === s.id);
      if (!exists) sessions.push(s);
      return { tree: { ...st.tree, sessions } };
    }),
}));
