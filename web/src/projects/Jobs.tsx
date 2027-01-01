import {useCallback, useEffect, useRef, useState} from 'react';
import type {JobRun, JobsInfo} from '../api/types';
import {APIError, request} from '../api/client';
import {useSession} from '../auth/session';
import {Loading, Problem} from '../shared/Resource';
import {failure, useLock} from '../shared/operations';
import {ago, createdLabel, duration, roleAtLeast} from './format';

const refreshRunning = 5_000; // milliseconds between refreshes while a run is open
const refreshIdle = 30_000;

// JobsPanel shows the live release's jobs, each one's last result, and the
// recent runs. It refreshes itself while the page is visible.
export function JobsPanel({slug, role, canRun}: {slug: string; role?: string; canRun: boolean}) {
  const path = '/api/projects/' + encodeURIComponent(slug) + '/jobs';
  const [job, setJob] = useState('');
  const [info, setInfo] = useState<JobsInfo>();
  const [error, setError] = useState<Error>();
  const [message, setMessage] = useState('');
  const [announce, setAnnounce] = useState('');
  const lock = useLock();
  const {invalidate} = useSession();
  const invalidateRef = useRef(invalidate);
  invalidateRef.current = invalidate;
  const inflight = useRef<AbortController | undefined>(undefined);

  // Only the latest request may change what the page shows.
  const load = useCallback(async () => {
    inflight.current?.abort();
    const controller = new AbortController();
    inflight.current = controller;
    try {
      const next = await request<JobsInfo>(path + (job ? '?job=' + encodeURIComponent(job) : ''), {signal: controller.signal});
      if (controller.signal.aborted) return;
      setInfo(next); setError(undefined);
    } catch (e) {
      if (controller.signal.aborted) return;
      if (e instanceof APIError && e.status === 401) { invalidateRef.current(); return; }
      setError(e instanceof Error ? e : new Error(String(e)));
    }
  }, [path, job]);

  useEffect(() => {
    void load();
    return () => inflight.current?.abort();
  }, [load]);

  const runs = Array.isArray(info?.runs) ? info.runs : [];
  const latest = new Map((info?.latest ?? []).map(run => [run.job, run]));
  const open = [...runs, ...latest.values()].some(run => !run.finished_at);
  useEffect(() => {
    const refresh = () => { if (document.visibilityState === 'visible') void load(); };
    const timer = setInterval(refresh, open ? refreshRunning : refreshIdle);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      clearInterval(timer);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [load, open]);

  async function run(name: string) {
    if (!lock.begin()) return;
    setMessage(''); setAnnounce('');
    try {
      await request(path + '/' + encodeURIComponent(name) + '/run', {method: 'POST', body: {}});
      setAnnounce('Started ' + name);
      await load();
    } catch (e) {
      setMessage(failure(e));
    } finally { lock.end(); }
  }

  if (error && !info) return <Problem error={error}/>;
  if (!info) return <Loading/>;
  const jobs = Array.isArray(info.jobs) ? info.jobs : [];
  const mayRun = canRun && roleAtLeast(role, 'builder');
  return <>
    <p role="status" className="sr-only">{announce}</p>
    {message ? <p role="alert">{message}</p> : null}
    {error ? <p className="notice warn">Could not refresh: {failure(error)} Showing the last result.</p> : null}
    {canRun ? null : <p className="notice warn">This installation does not run jobs.</p>}
    <section className="card">
      <div className="card-head"><h2>Scheduled jobs</h2></div>
      {jobs.length === 0 ? <div className="card-body"><p>No jobs in the live release. Declare <code>[[jobs]]</code> in <code>app2it.toml</code> and deploy.</p></div>
        : <div className="table-wrap"><table><caption className="sr-only">Scheduled jobs</caption>
          <thead><tr><th scope="col">Job</th><th scope="col">Schedule (UTC)</th><th scope="col">Next run</th><th scope="col">Last run</th>{mayRun ? <th scope="col">Action</th> : null}</tr></thead>
          <tbody>{jobs.map(item => {
            const last = latest.get(item.name);
            return <tr key={item.name}>
              <th scope="row">{item.name}<small>{item.path}</small></th>
              <td><code>{item.schedule}</code><small>Up to {limit(item.timeout_seconds)}</small></td>
              <td><time dateTime={item.next_run}>{createdLabel(item.next_run)}</time></td>
              <td>{last ? <><Result run={last}/><small><time dateTime={last.started_at} title={createdLabel(last.started_at)}>{ago(last.started_at)}</time></small></> : 'Never'}</td>
              {mayRun ? <td><button type="button" aria-label={'Run job ' + item.name} disabled={lock.pending} onClick={() => { void run(item.name); }}>Run now</button></td> : null}
            </tr>;
          })}</tbody></table></div>}
    </section>
    <section className="card">
      <div className="card-head"><h2>Recent runs</h2>{jobs.length > 1 ? <label className="job-filter">Job <select value={job} onChange={event => setJob(event.target.value)}>
        <option value="">All jobs</option>{jobs.map(item => <option key={item.name}>{item.name}</option>)}</select></label> : null}</div>
      {runs.length === 0 ? <div className="card-body"><p>No runs yet.</p></div>
        : <div className="table-wrap"><table><caption className="sr-only">Recent runs</caption>
          <thead><tr><th scope="col">Job</th><th scope="col">Started</th><th scope="col">Duration</th><th scope="col">Result</th></tr></thead>
          <tbody>{runs.map(item => <tr key={item.id}>
            <th scope="row">{item.job}<small>{item.trigger === 'manual' ? 'Run by hand' : 'On schedule'}</small></th>
            <td><time dateTime={item.started_at}>{ago(item.started_at)}</time><small>{createdLabel(item.started_at)}</small></td>
            <td>{took(item)}</td>
            <td className="job-result"><Result run={item}/>{item.error && item.finished_at ? <small>{item.error.replace(/\s+/g, ' ').trim()}</small> : null}</td>
          </tr>)}</tbody></table></div>}
    </section>
  </>;
}

// Result names a run's outcome; a 2xx answer is a success, as in the CLI.
function Result({run}: {run: JobRun}) {
  if (!run.finished_at) return <span className="badge warn">Running</span>;
  if (run.error?.startsWith('skipped: ')) return <span className="badge">Skipped</span>; // the app was disabled
  const status = run.http_status ?? 0;
  const code = status ? ' (HTTP ' + status + ')' : '';
  return status >= 200 && status < 300 ? <span className="badge good">Succeeded{code}</span> : <span className="badge bad">Failed{code}</span>;
}

function took(run: JobRun) {
  if (!run.finished_at) return '—';
  const ms = Date.parse(run.finished_at) - Date.parse(run.started_at);
  return ms >= 0 && ms < 1000 ? ms + 'ms' : duration(run.started_at, run.finished_at) || '—';
}

// limit is a job's or task's timeout, such as "45 seconds" or "5 minutes".
export function limit(seconds: number) {
  const [n, unit] = seconds >= 60 && seconds % 60 === 0 ? [seconds / 60, 'minute'] : [seconds, 'second'];
  return n + ' ' + unit + (n === 1 ? '' : 's');
}
