import { useState } from 'react';
import { CheckCircle2, Loader2, X, AlertCircle } from 'lucide-react';
import type { Server, ServerInput } from '../types';
import { api } from '../api';
import UserKeyBox from './UserKeyBox';

interface Props {
  server?: Server;
  onClose: () => void;
  onSaved: () => Promise<void>;
}

export default function ServerModal({ server, onClose, onSaved }: Props) {
  const [form, setForm] = useState<ServerInput>({
    name: server?.name || '',
    host: server?.host || '',
    port: server?.port || 22,
    username: server?.username || '',
    auth_type: server?.auth_type === 'password' ? 'password' : 'key',
    private_key: '',
    passphrase: '',
    password: '',
  });
  const [testing, setTesting] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testResult, setTestResult] = useState<{ ok: boolean; text: string } | null>(null);
  const [err, setErr] = useState('');

  const set = <K extends keyof ServerInput>(k: K, v: ServerInput[K]) => setForm((f) => ({ ...f, [k]: v }));

  const onPickKeyFile = (file?: File) => {
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => set('private_key', String(reader.result || ''));
    reader.readAsText(file);
  };

  const payloadForTest = () => {
    const p: Record<string, unknown> = { ...form };
    if (server) {
      p.id = server.id;
      if (!form.private_key) delete p.private_key;
      if (!form.passphrase) delete p.passphrase;
      if (!form.password) delete p.password;
    }
    return p;
  };

  const handleTest = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const res = await api.testServer(payloadForTest() as never);
      if (res.ok) {
        setTestResult({ ok: true, text: `Подключение успешно. SHA256: ${res.fingerprint}` });
      } else {
        setTestResult({ ok: false, text: res.error || 'Ошибка подключения' });
      }
    } catch (e) {
      setTestResult({ ok: false, text: (e as Error).message });
    } finally {
      setTesting(false);
    }
  };

  const handleSave = async () => {
    setErr('');
    if (!form.host.trim() || !form.username.trim()) {
      setErr('Укажите хост и имя пользователя');
      return;
    }
    setSaving(true);
    try {
      if (server) {
        await api.updateServer(server.id, form);
      } else {
        await api.createServer(form);
      }
      await onSaved();
      onClose();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h3>{server ? 'Изменить сервер' : 'Новый сервер'}</h3>
          <button className="icon-btn" onClick={onClose}><X size={18} /></button>
        </div>

        <div className="modal-body">
          <div className="form-grid-2">
            <label className="field">
              <span>Имя (необязательно)</span>
              <input value={form.name} onChange={(e) => set('name', e.target.value)} placeholder="prod-web-1" />
            </label>
            <label className="field">
              <span>Пользователь</span>
              <input value={form.username} onChange={(e) => set('username', e.target.value)} placeholder="ubuntu" />
            </label>
          </div>
          <div className="form-grid-port">
            <label className="field">
              <span>Хост / IP</span>
              <input value={form.host} onChange={(e) => set('host', e.target.value)} placeholder="192.168.1.10" />
            </label>
            <label className="field">
              <span>Порт</span>
              <input type="number" value={form.port} onChange={(e) => set('port', Number(e.target.value) || 22)} />
            </label>
          </div>

          <div className="seg-tabs">
            <button className={`seg-tab ${form.auth_type === 'key' ? 'active' : ''}`} onClick={() => set('auth_type', 'key')}>По ключу</button>
            <button className={`seg-tab ${form.auth_type === 'password' ? 'active' : ''}`} onClick={() => set('auth_type', 'password')}>По паролю</button>
          </div>

          {form.auth_type === 'key' ? (
            <>
              <UserKeyBox
                variant="modal"
                onUsePrivateKey={(priv) => set('private_key', priv)}
              />
              <div className="field">
                <div className="field-label-row">
                  <span>Приватный ключ (OpenSSH / PEM)</span>
                  <label className="file-btn">
                    Выбрать файл…
                    <input type="file" style={{ display: 'none' }} onChange={(e) => onPickKeyFile(e.target.files?.[0])} />
                  </label>
                </div>
                <textarea
                  rows={4}
                  className="mono"
                  value={form.private_key}
                  onChange={(e) => set('private_key', e.target.value)}
                  placeholder={server ? 'Оставьте пустым, чтобы не менять сохранённый ключ' : '-----BEGIN OPENSSH PRIVATE KEY-----'}
                />
              </div>
              <label className="field">
                <span>Парольная фраза ключа (если задана)</span>
                <input type="password" value={form.passphrase} onChange={(e) => set('passphrase', e.target.value)} placeholder={server ? '•••••• (не менять)' : ''} />
              </label>
            </>
          ) : (
            <label className="field">
              <span>Пароль</span>
              <input type="password" value={form.password} onChange={(e) => set('password', e.target.value)} placeholder={server ? 'Оставьте пустым, чтобы не менять' : 'Пароль пользователя SSH'} />
            </label>
          )}

          <p className="muted small">
            Ключ и пароль хранятся в локальной SQLite базе SlipTerm, зашифрованные AES-GCM. На целевой сервер ничего не копируется.
          </p>

          {testResult && (
            <div className={`alert ${testResult.ok ? 'alert-ok' : 'alert-err'}`}>
              {testResult.ok ? <CheckCircle2 size={16} /> : <AlertCircle size={16} />}
              <span>{testResult.text}</span>
            </div>
          )}
          {err && <div className="alert alert-err"><AlertCircle size={16} /><span>{err}</span></div>}
        </div>

        <div className="modal-foot">
          <button className="btn secondary" onClick={handleTest} disabled={testing || !form.host || !form.username}>
            {testing && <Loader2 size={14} className="spin" />}
            Проверить подключение
          </button>
          <div className="spacer" />
          <button className="btn secondary" onClick={onClose}>Отмена</button>
          <button className="btn primary" onClick={handleSave} disabled={saving}>
            {saving && <Loader2 size={14} className="spin" />}
            Сохранить
          </button>
        </div>
      </div>
    </div>
  );
}
