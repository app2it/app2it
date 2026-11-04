import {useCallback, useEffect, useRef, useState} from 'react';
import type {Observation, PlatformStatus} from '../api/types';
import {APIError, request} from '../api/client';
import {useSession} from '../auth/session';
import {Loading, Problem} from '../shared/Resource';
import {failure, useLock} from '../shared/operations';

const stateLabel = {healthy: 'Healthy', degraded: 'Degraded', unknown: 'Unknown'} as const;
const stateClass = {healthy: 'badge good', degraded: 'badge bad', unknown: 'badge warn'} as const;
const detailOrder = ['uptime', 'latency', 'connections', 'executor', 'queued', 'running', 'oldest_wait', 'last_batch', 'note'];

// age describes when an observation was taken, relative to now.
export function age(checkedAt: string, now = Date.now()) {
  const t = Date.parse(checkedAt);
  if (!Number.isFinite(t) || t <= 0) return 'Never';
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 60) return `${s} second${s === 1 ? '' : 's'} ago`;
  const m = Math.round(s / 60);
  return `${m} minute${m === 1 ? '' : 's'} ago`;
}

function details(o: Observation) {
  const d = o.detail ?? {};
  return Object.keys(d).sort((a, b) => (detailOrder.indexOf(a) + 1 || 99) - (detailOrder.indexOf(b) + 1 || 99))
    .map(k => k === 'note' ? d[k] : `${k.replaceAll('_', ' ')} ${d[k]}`).join(' · ');
}

const configured = (on: boolean) => on ? 'Configured' : 'Not configured';

// AdminStatus is the platform admin's view of live health (D90).
export function AdminStatus() {
  const [status, setStatus] = useState<PlatformStatus>();
  const [error, setError] = useState<Error>();
  const [message, setMessage] = useState('');
  const [announce, setAnnounce] = useState('');
  const lock = useLock();
  const {invalidate} = useSession();
  const invalidateRef = useRef(invalidate);
  invalidateRef.current = invalidate;
  const refreshing = useRef(false);
  const sequence = useRef(0);
  const inflight = useRef<AbortController | undefined>(undefined);
  // Only the latest request may change what the page shows.
  const load = useCallback(async () => {
    if (refreshing.current) return; // a refresh in flight must not be overtaken
    const mine = ++sequence.current;
    inflight.current?.abort();
    const controller = new AbortController();
    inflight.current = controller;
    try {
      const next = await request<PlatformStatus>('/api/admin/status', {signal: controller.signal});
      if (mine !== sequence.current) return;
      setStatus(next); setError(undefined);
    } catch (e) {
      if (mine !== sequence.current || controller.signal.aborted) return;
      if (e instanceof APIError && e.status === 401) { invalidateRef.current(); return; }
      setError(e instanceof Error ? e : new Error(String(e)));
    }
  }, []);
  useEffect(() => {
    void load();
    const timer = setInterval(() => { if (document.visibilityState === 'visible') void load(); }, 30_000);
    const visible = () => { if (document.visibilityState === 'visible') void load(); };
    document.addEventListener('visibilitychange', visible);
    return () => {
      clearInterval(timer);
      document.removeEventListener('visibilitychange', visible);
      sequence.current++;
      inflight.current?.abort();
    };
  }, [load]);

  async function refresh() {
    if (!lock.begin()) return;
    refreshing.current = true;
    setMessage(''); setAnnounce('');
    const mine = ++sequence.current;
    inflight.current?.abort();
    try {
      const next = await request<PlatformStatus>('/api/admin/status/refresh', {method: 'POST', body: {}});
      if (mine !== sequence.current) return;
      setStatus(next); setError(undefined); setAnnounce('Observations refreshed');
    } catch (e) {
      if (mine !== sequence.current) return;
      if (e instanceof APIError && e.status === 401) { invalidateRef.current(); return; }
      setMessage(failure(e));
    } finally { refreshing.current = false; lock.end(); }
  }

  if (error && !status) return <Problem error={error}/>;
  if (!status) return <Loading/>;
  const components = Array.isArray(status.components) ? status.components : [];
  const attention = components.filter(o => o.state !== 'healthy');
  return <>
    <div className="pagehead">
      <div><div className="eyebrow">Platform administration</div><h1>Platform status</h1><p>Observed state, freshness and configured capabilities.</p></div>
      <div className="actions"><button type="button" disabled={lock.pending} onClick={() => { void refresh(); }}>{lock.pending ? 'Refreshing…' : 'Refresh observations'}</button></div>
    </div>
    <p role="status" className="sr-only">{announce}</p>
    {error ? <p className="notice warn">Could not refresh observations: {failure(error)} Showing the last result.</p> : null}
    {message ? <p role="alert">{message}</p> : null}
    {components.length === 0
      ? <p className="notice warn">This installation reports no live observations.</p>
      : attention.length > 0
        ? <p className="notice warn">Needs attention: {attention.map(o => `${o.name} (${o.state})`).join(', ')}.</p>
        : status.ready ? <p className="notice">All components healthy.</p> : null}
    {components.length > 0 ? <section className="card">
      <div className="card-head"><h2 id="observations-title">Component observations</h2></div>
      <div className="table-wrap"><table aria-labelledby="observations-title">
        <thead><tr><th scope="col">Component</th><th scope="col">State</th><th scope="col">Detail</th><th scope="col">Checked</th></tr></thead>
        <tbody>{components.map(o => {
          const when = age(o.checked_at);
          const stamp = Date.parse(o.checked_at);
          return <tr key={o.component}>
            <th scope="row">{o.name}</th>
            <td><span className={stateClass[o.state] ?? 'badge warn'}>{stateLabel[o.state] ?? o.state}</span>{o.reason && o.state !== 'healthy' ? <small>{o.reason}</small> : null}</td>
            <td>{details(o) || '—'}</td>
            <td>{when === 'Never' ? 'Never' : <time dateTime={o.checked_at} title={new Date(stamp).toISOString()}>{when}</time>}</td>
          </tr>;
        })}</tbody>
      </table></div>
    </section> : null}
    <section className="card card-body" aria-labelledby="installation-title">
      <h2 id="installation-title">Installation details</h2>
      <dl className="details">
        <div><dt>Databases</dt><dd>{configured(status.databases)}</dd></div>
        <div><dt>GitHub App</dt><dd>{configured(status.github)}</dd></div>
        <div><dt>Preview links</dt><dd>{configured(status.preview_links)}</dd></div>
        <div><dt>Jobs</dt><dd>{configured(status.jobs)}</dd></div>
        <div><dt>Runtime log history</dt><dd>{configured(status.runtime_history)}</dd></div>
      </dl>
    </section>
  </>;
}
