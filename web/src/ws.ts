import { useStore } from './store';
import { api } from './api';
import { getToken } from './auth';
import type { ChatItem, ConfigOption, PermissionReq, Session, SlashCommand } from './types';

let socket: WebSocket | null = null;
let reconnectTimer: number | null = null;
let ready = false;
const queue: string[] = [];

export function connectWS() {
  if (socket && (socket.readyState === WebSocket.OPEN || socket.readyState === WebSocket.CONNECTING)) return;
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const tok = getToken();
  const ws = new WebSocket(`${proto}//${location.host}/api/ws${tok ? `?token=${encodeURIComponent(tok)}` : ''}`);
  socket = ws;

  ws.onopen = () => {
    ready = true;
    for (const m of queue.splice(0)) ws.send(m);
    // Reload history for open chat tabs to fill any gap during disconnect
    const st = useStore.getState();
    for (const t of st.tabs) {
      if (t.type === 'chat') {
        api.sessionEvents(t.sessionId).then((evs) => useStore.getState().setSessionItems(t.sessionId, evs)).catch(() => {});
        api.sessionRuntime(t.sessionId).then((r) => {
          useStore.getState().setRunStatus(t.sessionId, r.running ? 'running' : 'idle');
          useStore.getState().setConfigOptions(t.sessionId, r.config_options || []);
          useStore.getState().setCommands(t.sessionId, r.commands || []);
          useStore.getState().setPermissions(t.sessionId, r.permissions || []);
        }).catch(() => {});
      }
    }
  };

  ws.onmessage = (e) => {
    let msg: Record<string, any>;
    try {
      msg = JSON.parse(e.data as string);
    } catch {
      return;
    }
    const st = useStore.getState();
    const sid = msg.session_id as string;
    switch (msg.type) {
      case 'item':
        if (sid && msg.item) st.upsertItem(sid, msg.item as ChatItem);
        break;
      case 'status':
        if (sid) st.setRunStatus(sid, msg.status as string, msg.error as string);
        break;
      case 'send_error':
        if (sid) st.setRunStatus(sid, 'error', msg.error as string);
        break;
      case 'meta': {
        if (sid && msg.payload) {
          const p = msg.payload as Record<string, any>;
          if (p.session) st.updateSessionInTree(p.session as Session);
          if (Array.isArray(p.config_options)) st.setConfigOptions(sid, p.config_options as ConfigOption[]);
          if (Array.isArray(p.commands)) st.setCommands(sid, p.commands as SlashCommand[]);
          if (typeof p.running === 'boolean') {
            const cur = st.runStatus[sid];
            if (!p.running && cur === 'running') st.setRunStatus(sid, 'idle');
            else if (p.running) st.setRunStatus(sid, 'running');
          }
        }
        break;
      }
      case 'permission_request':
        if (sid && msg.payload) st.addPermission(sid, msg.payload as PermissionReq);
        break;
      case 'permission_resolved':
        if (sid && msg.payload?.requestId) st.removePermission(sid, msg.payload.requestId as string);
        break;
    }
  };

  ws.onclose = () => {
    ready = false;
    socket = null;
    if (reconnectTimer === null) {
      reconnectTimer = window.setTimeout(() => {
        reconnectTimer = null;
        connectWS();
      }, 1500);
    }
  };
  ws.onerror = () => ws.close();
}

export function reconnectWS() {
  if (reconnectTimer !== null) {
    window.clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  if (socket) {
    socket.onclose = null;
    socket.close();
    socket = null;
  }
  ready = false;
  connectWS();
}

export function sendWS(payload: Record<string, unknown>) {
  const data = JSON.stringify(payload);
  if (ready && socket && socket.readyState === WebSocket.OPEN) socket.send(data);
  else queue.push(data);
}
