import { useEffect, useRef } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { getToken } from '../auth';
import '@xterm/xterm/css/xterm.css';

interface Props {
  serverId: string;
  cwd?: string;
  active: boolean;
  label: string;
}

export default function TerminalView({ serverId, cwd, active, label }: Props) {
  const boxRef = useRef<HTMLDivElement>(null);
  const activeRef = useRef(active);
  activeRef.current = active;

  useEffect(() => {
    if (!boxRef.current) return;
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: "'JetBrains Mono', 'Fira Code', Menlo, Consolas, monospace",
      fontSize: 13,
      theme: {
        background: '#0d0f15',
        foreground: '#d8dee9',
        cursor: '#7c8cff',
        selectionBackground: '#2d3561',
      },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(boxRef.current);
    try { fit.fit(); } catch { /* ignore */ }

    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const params = new URLSearchParams({ server_id: serverId });
    if (cwd) params.set('cwd', cwd);
    const tok = getToken();
    if (tok) params.set('token', tok);
    const ws = new WebSocket(`${proto}//${location.host}/api/terminal?${params.toString()}`);
    ws.binaryType = 'arraybuffer';

    ws.onopen = () => {
      ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }));
    };
    ws.onmessage = (e) => {
      if (e.data instanceof ArrayBuffer) term.write(new Uint8Array(e.data));
      else term.write(String(e.data));
    };
    ws.onclose = () => term.write('\r\n\x1b[90m[соединение с терминалом закрыто]\x1b[0m\r\n');

    const sub = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'input', data }));
    });

    const sendResize = () => {
      if (!activeRef.current) return;
      try {
        fit.fit();
        if (ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }));
        }
      } catch { /* ignore */ }
    };
    const ro = new ResizeObserver(sendResize);
    ro.observe(boxRef.current);

    const interval = window.setInterval(() => {
      if (activeRef.current) sendResize();
    }, 1000);

    return () => {
      window.clearInterval(interval);
      ro.disconnect();
      sub.dispose();
      ws.close();
      term.dispose();
    };
  }, [serverId, cwd, label]);

  useEffect(() => {
    if (active) {
      const t = window.setTimeout(() => window.dispatchEvent(new Event('resize')), 50);
      return () => window.clearTimeout(t);
    }
  }, [active]);

  return (
    <div className="terminal-wrap">
      <div className="terminal-info mono">{label}</div>
      <div className="terminal-box" ref={boxRef} />
    </div>
  );
}
