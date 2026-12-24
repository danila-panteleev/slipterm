import type { ConfigOption, DirEntry, KimiStatus, PermissionReq, Server, ServerInput, Session, Tree } from './types';
import { getToken } from './auth';

async function req<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    ...opts,
    headers: { 'Content-Type': 'application/json', 'X-SlipTerm-Token': getToken(), ...(opts?.headers || {}) },
  });
  if (res.status === 401) {
    window.dispatchEvent(new Event('slipterm-unauthorized'));
  }
  if (!res.ok) {
    let msg = `${res.status} ${res.statusText}`;
    try {
      const j = await res.json();
      if (j.error) msg = j.error;
    } catch {
      // ignore
    }
    throw new Error(msg);
  }
  return res.json() as Promise<T>;
}

export const api = {
  tree: () => req<Tree>('/api/tree'),
  kimiStatus: () => req<KimiStatus>('/api/kimi/status'),
  userSSHKeys: () => req<import('./types').UserSSHKeysResponse>('/api/ssh/user-keys'),
  useUserKey: (name: string) =>
    req<{ private_key: string }>('/api/ssh/use-user-key', { method: 'POST', body: JSON.stringify({ name }) }),

  testServer: (data: Partial<ServerInput> & { id?: string }) =>
    req<{ ok: boolean; fingerprint?: string; error?: string }>('/api/servers/test', {
      method: 'POST',
      body: JSON.stringify(data),
    }),
  createServer: (data: ServerInput) =>
    req<Server>('/api/servers', { method: 'POST', body: JSON.stringify(data) }),
  updateServer: (id: string, data: Partial<ServerInput>) =>
    req<Server>(`/api/servers/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
  deleteServer: (id: string) => req<{ ok: boolean }>(`/api/servers/${id}`, { method: 'DELETE' }),

  listDirs: (serverId: string, path?: string) =>
    req<{ path: string; entries: DirEntry[] }>(
      `/api/servers/${serverId}/dirs${path ? `?path=${encodeURIComponent(path)}` : ''}`,
    ),
  mkdir: (serverId: string, parent: string, name: string) =>
    req<{ path: string }>(`/api/servers/${serverId}/mkdir`, {
      method: 'POST',
      body: JSON.stringify({ parent, name }),
    }),
  createProject: (serverId: string, data: { name: string; remote_path: string; create_dir?: boolean }) =>
    req(`/api/servers/${serverId}/projects`, { method: 'POST', body: JSON.stringify(data) }),
  deleteProject: (id: string) => req(`/api/projects/${id}`, { method: 'DELETE' }),

  createSession: (projectId: string, title?: string, harness?: string) =>
    req<Session>(`/api/projects/${projectId}/sessions`, {
      method: 'POST',
      body: JSON.stringify({ title: title || '', harness: harness || 'kimi-code' }),
    }),
  harnesses: () => req<import('./types').HarnessInfo[]>('/api/harnesses'),
  renameSession: (id: string, title: string) =>
    req<Session>(`/api/sessions/${id}`, { method: 'PUT', body: JSON.stringify({ title }) }),
  deleteSession: (id: string) => req(`/api/sessions/${id}`, { method: 'DELETE' }),

  sessionEvents: (id: string) => req<import('./types').ChatItem[]>(`/api/sessions/${id}/events`),
  sessionRuntime: (id: string) =>
    req<{
      running: boolean;
      config_options: ConfigOption[];
      permissions: PermissionReq[];
      commands?: import('./types').SlashCommand[];
      harness?: string;
    }>(`/api/sessions/${id}/runtime`),
};
