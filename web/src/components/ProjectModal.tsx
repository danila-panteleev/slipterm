import { useEffect, useState } from 'react';
import { ArrowUp, Folder, FolderPlus, Loader2, X } from 'lucide-react';
import type { DirEntry, Server } from '../types';
import { api } from '../api';

interface Props {
  server: Server;
  onClose: () => void;
  onSaved: () => Promise<void>;
}

export default function ProjectModal({ server, onClose, onSaved }: Props) {
  const [current, setCurrent] = useState('');
  const [selected, setSelected] = useState('');
  const [pathInput, setPathInput] = useState('');
  const [entries, setEntries] = useState<DirEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState('');
  const [newName, setNewName] = useState('');
  const [projectName, setProjectName] = useState('');
  const [busy, setBusy] = useState(false);

  const load = async (p?: string) => {
    setLoading(true);
    setErr('');
    try {
      const res = await api.listDirs(server.id, p);
      setCurrent(res.path);
      setPathInput(res.path);
      setEntries(res.entries || []);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const pick = (p: string) => {
    setSelected(p);
    setProjectName(p.replace(/\/+$/, '').split('/').pop() || p);
  };

  const goUp = () => {
    if (!current || current === '/') return;
    const parent = current.replace(/\/+$/, '').split('/').slice(0, -1).join('/') || '/';
    setSelected(current);
    load(parent);
  };

  const createFolder = async () => {
    if (!newName.trim()) return;
    setBusy(true);
    setErr('');
    try {
      const res = await api.mkdir(server.id, current, newName.trim());
      setNewName('');
      await load(current);
      pick(res.path);
      setSelected(res.path);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const chooseSelected = async () => {
    if (!selected) return;
    setBusy(true);
    setErr('');
    try {
      await api.createProject(server.id, { name: projectName, remote_path: selected, create_dir: true });
      await onSaved();
      onClose();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal wide" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h3>Проект на сервере «{server.name}»</h3>
          <button className="icon-btn" onClick={onClose}><X size={18} /></button>
        </div>

        <div className="modal-body">
          <p className="muted small" style={{ marginTop: 0 }}>
            Выберите существующую папку на сервере или создайте новую. Работа в ней пойдёт через SSH.
          </p>

          <div className="browser-bar">
            <button className="icon-btn bordered" title="Вверх" onClick={goUp}><ArrowUp size={15} /></button>
            <input
              className="mono flex-1"
              value={pathInput}
              onChange={(e) => setPathInput(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') load(pathInput); }}
            />
            <button className="btn secondary small" onClick={() => load(pathInput)} disabled={loading}>Перейти</button>
            <button className="btn secondary small" onClick={() => pick(current)}>Выбрать текущую</button>
          </div>

          <div className="dir-list">
            {loading && <div className="dir-placeholder"><Loader2 size={16} className="spin" /> Загрузка…</div>}
            {!loading && entries.length === 0 && <div className="dir-placeholder">Подпапок нет</div>}
            {!loading && entries.map((en) => (
              <div
                key={en.path}
                className={`dir-row ${selected === en.path ? 'selected' : ''}`}
                onClick={() => pick(en.path)}
                onDoubleClick={() => { setSelected(''); load(en.path); }}
              >
                <Folder size={15} className="folder-icon" />
                <span className="flex-1">{en.name}</span>
                <button className="btn-link" onClick={(e) => { e.stopPropagation(); load(en.path); }}>Открыть</button>
              </div>
            ))}
          </div>

          <div className="new-folder-row">
            <FolderPlus size={15} className="muted" />
            <input
              className="flex-1"
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              placeholder="Имя новой папки в текущем каталоге"
              onKeyDown={(e) => { if (e.key === 'Enter') createFolder(); }}
            />
            <button className="btn secondary small" onClick={createFolder} disabled={busy || !newName.trim()}>Создать папку</button>
          </div>

          <div className="selected-project-box">
            <label className="field">
              <span>Папка проекта на сервере</span>
              <input className="mono" value={selected} onChange={(e) => { setSelected(e.target.value); setPathInput(e.target.value); }} placeholder="/path/to/project" />
            </label>
            <label className="field">
              <span>Название проекта</span>
              <input value={projectName} onChange={(e) => setProjectName(e.target.value)} placeholder="my-project" />
            </label>
          </div>

          {err && <div className="alert alert-err"><span>{err}</span></div>}
        </div>

        <div className="modal-foot">
          <div className="spacer" />
          <button className="btn secondary" onClick={onClose}>Отмена</button>
          <button className="btn primary" onClick={chooseSelected} disabled={busy || !selected.trim()}>
            {busy && <Loader2 size={14} className="spin" />}
            Добавить проект
          </button>
        </div>
      </div>
    </div>
  );
}
