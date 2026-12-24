export interface Server {
  id: string;
  name: string;
  host: string;
  port: number;
  username: string;
  auth_type: 'key' | 'password' | string;
  host_key_fingerprint: string;
  created_at: string;
}

export interface ServerInput {
  name: string;
  host: string;
  port: number;
  username: string;
  auth_type: 'key' | 'password';
  private_key: string;
  passphrase: string;
  password: string;
}

export interface Project {
  id: string;
  server_id: string;
  name: string;
  remote_path: string;
  created_at: string;
}

export interface Session {
  id: string;
  project_id: string;
  title: string;
  kimi_session_id: string;
  mode: string;
  model: string;
  harness: string;
  options?: Record<string, string>;
  created_at: string;
  updated_at: string;
}

export interface HarnessInfo {
  id: string;
  name: string;
  available: boolean;
}

export interface SlashCommand {
  name: string;
  description?: string;
  input?: { hint?: string } | null;
}

export interface Tree {
  servers: Server[];
  projects: Project[];
  sessions: Session[];
}

export interface DirEntry {
  name: string;
  path: string;
  is_dir: boolean;
  size: number;
}

export interface ConfigOptionChoice {
  value: string;
  name: string;
  description?: string;
}

export interface ConfigOption {
  type: string;
  id: string;
  name: string;
  category?: string;
  currentValue: string;
  options: ConfigOptionChoice[];
}

export interface ToolContent {
  type: string;
  content?: { type: string; text?: string };
  path?: string;
  oldText?: string;
  newText?: string;
  terminalId?: string;
}

export interface ChatItem {
  seq: number;
  kind: string; // user | assistant | thought | tool | plan | error
  text?: string;
  toolCallId?: string;
  title?: string;
  status?: string;
  command?: string;
  file_path?: string;
  path?: string;
  outputText?: string;
  content?: ToolContent[];
  entries?: { content?: string; status?: string; priority?: string }[];
}

export interface PermOption {
  optionId: string;
  name: string;
  kind: string;
}

export interface PermissionReq {
  requestId: string;
  toolCall: { toolCallId?: string; title?: string; rawInput?: Record<string, unknown> };
  options: PermOption[];
}

export type Tab =
  | { id: string; type: 'chat'; sessionId: string }
  | { id: string; type: 'terminal'; serverId: string; serverName: string; cwd?: string; cwdLabel?: string };

export interface UserSSHKeyInfo {
  name: string;
  file_name: string;
  public_key: string;
  fingerprint: string;
  has_private: boolean;
}

export interface UserSSHKeysResponse {
  username: string;
  home_dir: string;
  ssh_dir: string;
  keys: UserSSHKeyInfo[];
}

export interface KimiStatus {
  bin: string;
  found: boolean;
  version: string;
  logged_in: boolean;
}
