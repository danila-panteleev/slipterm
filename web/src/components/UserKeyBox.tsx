import { useEffect, useState } from 'react';
import { Check, Copy, KeyRound, Loader2 } from 'lucide-react';
import type { UserSSHKeyInfo, UserSSHKeysResponse } from '../types';
import { api } from '../api';

interface Props {
  variant: 'sidebar' | 'modal';
  onUsePrivateKey?: (privateKey: string, name: string) => void;
}

export default function UserKeyBox({ variant, onUsePrivateKey }: Props) {
  const [data, setData] = useState<UserSSHKeysResponse | null>(null);
  const [sel, setSel] = useState(0);
  const [copied, setCopied] = useState(false);
  const [used, setUsed] = useState(false);
  const [err, setErr] = useState('');
  const [open, setOpen] = useState(variant === 'modal');

  useEffect(() => {
    api.userSSHKeys().then(setData).catch((e) => setErr((e as Error).message));
  }, []);

  const copyText = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      const ta = document.createElement('textarea');
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
    }
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1800);
  };

  if (!data && !err) {
    return <div className={`userkey-box ${variant}`}><Loader2 size={13} className="spin" /> Ключ пользователя…</div>;
  }

  const key: UserSSHKeyInfo | undefined = data?.keys?.[sel] || data?.keys?.[0];

  if (variant === 'sidebar') {
    return (
      <div className="userkey-box sidebar">
        <button className="userkey-toggle" onClick={() => setOpen(!open)}>
          <KeyRound size={13} />
          <span className="flex-1">Публичный ключ ({data?.username || '…'})</span>
          <span className="userkey-chev">{open ? '−' : '+'}</span>
        </button>
        {open && (
          <div className="userkey-body">
            {!key && (
              <p className="muted small">В ~/.ssh текущего пользователя не найдено публичных ключей (.pub).</p>
            )}
            {key && (
              <>
                <div className="userkey-meta">
                  <span className="mono">{key.name}</span>
                  <button className="btn secondary small" onClick={() => copyText(key.public_key)}>
                    {copied ? <Check size={12} /> : <Copy size={12} />} {copied ? 'Скопирован' : 'Копировать'}
                  </button>
                </div>
                <pre className="userkey-pre mono" title={key.public_key}>{key.public_key}</pre>
                <p className="userkey-hint muted">Добавьте этот публичный ключ в ~/.ssh/authorized_keys на сервере, к которому хотите подключиться.</p>
              </>
            )}
          </div>
        )}
      </div>
    );
  }

  return (
    <div className="userkey-box modal-keybox">
      <div className="userkey-title">
        <KeyRound size={14} />
        <span>Публичный ключ текущего пользователя{data?.username ? ` (${data.username})` : ''}</span>
      </div>
      {err && <p className="small alert alert-err">{err}</p>}
      {data && data.keys.length === 0 && (
        <p className="muted small">В {data.ssh_dir} не найдено ключей .pub. Сгенерируйте пару ключей на центральной машине командой ssh-keygen -t ed25519.</p>
      )}
      {data && data.keys.length > 0 && (
        <>
          {data.keys.length > 1 && (
            <div className="userkey-tabs">
              {data.keys.map((k, i) => (
                <button key={k.name} className={`seg-tab ${i === sel ? 'active' : ''}`} onClick={() => { setSel(i); setUsed(false); }}>{k.name}</button>
              ))}
            </div>
          )}
          {key && (
            <>
              <div className="userkey-pub-row">
                <code className="mono userkey-inline" title={key.public_key}>{key.public_key}</code>
                <button className="icon-btn" title="Скопировать публичный ключ" onClick={() => copyText(key.public_key)}>
                  {copied ? <Check size={14} className="text-green" /> : <Copy size={14} />}
                </button>
              </div>
              {key.fingerprint && <div className="userkey-fp mono muted">SHA256: {key.fingerprint.replace(/^SHA256:/, '')}</div>}
              <div className="userkey-actions">
                {key.has_private && onUsePrivateKey && (
                  <button
                    className="btn secondary small"
                    onClick={async () => {
                      try {
                        const r = await api.useUserKey(key.name);
                        onUsePrivateKey(r.private_key, key.name);
                        setUsed(true);
                      } catch (e) {
                        setErr((e as Error).message);
                      }
                    }}
                  >
                    Подставить приватный ключ ({key.name})
                  </button>
                )}
                {used && <span className="small userkey-ok"><Check size={12} /> Приватный ключ подставлен в поле ниже</span>}
                <span className="muted userkey-note">Публичный ключ должен быть в authorized_keys на целевом сервере</span>
              </div>
            </>
          )}
        </>
      )}
    </div>
  );
}
