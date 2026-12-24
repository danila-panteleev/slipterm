const KEY = 'slipterm_token';

export function getToken(): string {
  return localStorage.getItem(KEY) || '';
}

export function setToken(t: string) {
  if (t) localStorage.setItem(KEY, t.trim());
  else localStorage.removeItem(KEY);
}

export function initTokenFromURL() {
  const url = new URL(location.href);
  const t = url.searchParams.get('token');
  if (t) {
    setToken(t);
    url.searchParams.delete('token');
    history.replaceState(null, '', url.pathname + url.search + url.hash);
  }
}
