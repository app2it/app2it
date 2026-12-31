import {useCallback, useEffect, useRef, useState} from 'react';
import type {TaskRun, TasksInfo} from '../api/types';
import {APIError, request} from '../api/client';
import {useSession} from '../auth/session';
import {Problem} from '../shared/Resource';
import {failure, useLock} from '../shared/operations';
import {ago, createdLabel, duration, roleAtLeast} from './format';
import {limit} from './Jobs';

const refreshRunning = 2_000; // milliseconds between refreshes while a run is open
const refreshIdle = 30_000;

// TasksPanel shows the live release's tasks and the runs that people started,
// with each answer as it arrives.
export function TasksPanel({slug, role}: {slug: string; role?: string}) {
  const base = '/api/projects/' + encodeURIComponent(slug);
  const [info, setInfo] = useState<TasksInfo>();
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
      const next = await request<TasksInfo>(base + '/tasks', {signal: controller.signal});
      if (controller.signal.aborted) return;
      setInfo(next); setError(undefined);
    } catch (e) {
      if (controller.signal.aborted) return;
      if (e instanceof APIError && e.status === 401) { invalidateRef.current(); return; }
      setError(e instanceof Error ? e : new Error(String(e)));
    }
  }, [base]);

  useEffect(() => {
    void load();
    return () => inflight.current?.abort();
  }, [load]);

  const runs = info?.runs ?? [];
  const latest = new Map((info?.latest ?? []).map(run => [run.task, run]));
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

  async function act(path: string, done: string) {
    if (!lock.begin()) return;
    setMessage(''); setAnnounce('');
    try {
      await request(base + path, {method: 'POST', body: {}});
      setAnnounce(done);
      await load();
    } catch (e) {
      setMessage(failure(e));
    } finally { lock.end(); }
  }

  if (error && !info) return <Problem error={error}/>;
  if (!info) return null;
  const tasks = info.tasks ?? [];
  const mayRun = roleAtLeast(role, 'builder');
  return <>
    <p role="status" className="sr-only">{announce}</p>
    {message ? <p role="alert">{message}</p> : null}
    {error ? <p className="notice warn">Could not refresh tasks: {failure(error)} Showing the last result.</p> : null}
    <section className="card">
      <div className="card-head"><h2>Tasks</h2></div>
      {tasks.length === 0 ? <div className="card-body"><p>No tasks in the live release. Declare <code>[[tasks]]</code> in <code>app2it.toml</code> and deploy.</p></div>
        : <div className="table-wrap"><table><caption className="sr-only">Tasks</caption>
          <thead><tr><th scope="col">Task</th><th scope="col">Runs</th><th scope="col">Last run by hand</th>{mayRun ? <th scope="col">Action</th> : null}</tr></thead>
          <tbody>{tasks.map(task => {
            const last = latest.get(task.name);
            return <tr key={task.name}>
              <th scope="row">{task.name}<small>{task.path}</small></th>
              <td>{task.trigger === 'deploy' ? 'On deploy, or by hand' : 'By hand'}<small>Up to {limit(task.timeout_seconds)}</small></td>
              <td>{last ? <><Result run={last}/><small><time dateTime={last.started_at} title={createdLabel(last.started_at)}>{ago(last.started_at)}</time></small></> : 'Never'}</td>
              {mayRun ? <td><button type="button" aria-label={'Run task ' + task.name} disabled={lock.pending || Boolean(last && !last.finished_at)}
                onClick={() => { void act('/tasks/' + encodeURIComponent(task.name) + '/run', 'Started ' + task.name); }}>Run now</button></td> : null}
            </tr>;
          })}</tbody></table></div>}
    </section>
    {runs.length === 0 ? null : <section className="card">
      <div className="card-head"><h2>Task runs</h2></div>
      <div className="table-wrap"><table><caption className="sr-only">Task runs</caption>
        <thead><tr><th scope="col">Task</th><th scope="col">Started</th><th scope="col">Duration</th><th scope="col">Result</th></tr></thead>
        <tbody>{runs.map(run => <tr key={run.id}>
          <th scope="row">{run.task}<small>{run.branch ? 'On the preview of ' + run.branch : 'On the live app'}</small></th>
          <td><time dateTime={run.started_at}>{ago(run.started_at)}</time><small>{run.started_by_email || run.started_by || createdLabel(run.started_at)}</small></td>
          <td>{run.finished_at ? duration(run.started_at, run.finished_at) || '—' : '—'}</td>
          <td className="job-result"><Result run={run}/>
            {run.error && run.finished_at ? <small>{run.error}</small> : null}
            {run.output ? <details open={!run.finished_at}><summary>Answer</summary>
              {run.output_dropped ? <small>The first {run.output_dropped.toLocaleString('en')} bytes aren't kept.</small> : null}
              <pre className="codebox">{run.output}</pre></details> : null}
            {mayRun && !run.finished_at ? <button type="button" aria-label={'Cancel ' + run.task} disabled={lock.pending}
              onClick={() => { void act('/task-runs/' + encodeURIComponent(run.id) + '/cancel', 'Cancelled ' + run.task + '. The app may go on working.'); }}>Cancel</button> : null}
          </td>
        </tr>)}</tbody></table></div>
    </section>}
  </>;
}

function Result({run}: {run: TaskRun}) {
  if (!run.finished_at) return <span className="badge warn">Running</span>;
  return run.error ? <span className="badge bad">Failed</span> : <span className="badge good">Succeeded</span>;
}
