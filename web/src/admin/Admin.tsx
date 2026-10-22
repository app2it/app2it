import {useRef, useState} from 'react';
import type {Activity, AuditEvent, PlatformStatus, UserSummary} from '../api/types';
import {APIError, request} from '../api/client';
import {reloadPage} from '../shared/navigation';
import {Loading, Problem, useResource} from '../shared/Resource';
import {ConfirmDialog} from '../projects/Operations';
import {createdLabel, shortCommit} from '../projects/format';

function failure(error: unknown) {
  return error instanceof APIError ? error.message : 'The request did not finish. Check the page before trying again.';
}

export function AccessDenied() {
  return <><h1>Access denied</h1><p>Platform administrator access is required.</p></>;
}

export function AdminUsers() {
  const result = useResource<UserSummary[]>('/api/admin/users');
  if (result.error) return <Problem error={result.error}/>;
  if (!Array.isArray(result.data)) return <Loading/>;
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>Users</h1><p>Every account on this installation and how many projects each owns.</p></div></div>
    <section className="card"><div className="table-wrap"><table><caption className="sr-only">Users</caption><thead><tr><th scope="col">Name</th><th scope="col">Email</th><th scope="col">Status</th><th scope="col">Projects</th></tr></thead><tbody>{result.data.map(user => <tr key={user.id}><td>{user.name || '—'}</td><td>{user.email}</td><td>{user.status}</td><td>{user.project_count}</td></tr>)}</tbody></table></div></section>
  </>;
}

export function AdminAudit() {
  const result = useResource<AuditEvent[]>('/api/admin/audit');
  if (result.error) return <Problem error={result.error}/>;
  if (!Array.isArray(result.data)) return <Loading/>;
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>Audit log</h1><p>Append-only record of who changed what, newest last.</p></div></div>
    {result.data.length === 0 ? <p>No audit events.</p> : <section className="card"><div className="table-wrap"><table><caption className="sr-only">Audit events</caption><thead><tr><th scope="col">When</th><th scope="col">Action</th><th scope="col">Actor</th><th scope="col">Target</th></tr></thead><tbody>{result.data.map(event => <tr key={event.seq}><td><time dateTime={event.time}>{createdLabel(event.time)}</time></td><td>{event.action}</td><td>{event.actor_email}</td><td>{event.target_type} {event.target_id}</td></tr>)}</tbody></table></div></section>}
  </>;
}

export function AdminActivity() {
  const result = useResource<Activity>('/api/admin/activity');
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || !Array.isArray(result.data.queue) || !Array.isArray(result.data.failures)) return <Loading/>;
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>Build queue</h1><p>Builds waiting or running, and recent failed deployments.</p></div></div>
    <section className="card card-body"><h2>Build queue</h2>{result.data.queue.length === 0 ? <p>No builds are waiting.</p> : <ActivityTable rows={result.data.queue}/>}</section>
    <section className="card card-body"><h2>Failed deployments</h2>{result.data.failures.length === 0 ? <p>No failed deployments.</p> : <ActivityTable rows={result.data.failures}/>}</section>
  </>;
}

function ActivityTable({rows}: {rows: Activity['queue']}) {
  return <div className="table-wrap"><table><thead><tr><th scope="col">Project</th><th scope="col">Status</th><th scope="col">Commit</th><th scope="col">Trigger</th></tr></thead><tbody>{rows.map(row => <tr key={row.id}><td>{row.project_slug}</td><td>{row.status}{row.error_message ? <small>{row.error_message}</small> : null}{row.wait_reason ? <small>{row.wait_reason}</small> : null}</td><td>{shortCommit(row.commit_sha)}</td><td>{row.trigger}</td></tr>)}</tbody></table></div>;
}

export function AdminStatus() {
  const result = useResource<PlatformStatus>('/api/admin/status');
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || typeof result.data.checked_at !== 'string') return <Loading/>;
  const status = result.data;
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>Platform status</h1><p>Which optional features this installation has configured. Live health checks come in a later version.</p></div></div>
    <section className="card card-body"><dl className="details">
      <div><dt>Checked at</dt><dd><time dateTime={status.checked_at}>{createdLabel(status.checked_at)}</time></dd></div>
      <div><dt>Databases</dt><dd>{status.databases ? 'configured' : 'not configured'}</dd></div>
      <div><dt>GitHub App</dt><dd>{status.github ? 'configured' : 'not configured'}</dd></div>
      <div><dt>Preview links</dt><dd>{status.preview_links ? 'configured' : 'not configured'}</dd></div>
      <div><dt>Jobs</dt><dd>{status.jobs ? 'configured' : 'not configured'}</dd></div>
      <div><dt>Runtime history</dt><dd>{status.runtime_history ? 'available' : 'not configured'}</dd></div>
    </dl></section>
  </>;
}

export function TransferDialog({slug, name, onClose}: {slug: string; name: string; onClose: () => void}) {
  const [email, setEmail] = useState('');
  const [message, setMessage] = useState('');
  const held = useRef(false);
  const [pending, setPending] = useState(false);
  async function submit() {
    if (held.current || email.trim() === '') return;
    held.current = true;
    setPending(true); setMessage('');
    try {
      await request('/api/admin/projects/' + encodeURIComponent(slug) + '/transfer', {method: 'POST', body: {owner: email.trim()}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      held.current = false;
      setPending(false);
    }
  }
  return <ConfirmDialog title={'Transfer ' + name} confirmLabel={'Transfer ' + name} pending={pending} disabled={email.trim() === ''} message={message} onConfirm={() => { void submit(); }} onCancel={() => { if (!pending) onClose(); }}>
    <p>Transfer {name} ({slug}) to an active user.</p>
    <label htmlFor="transfer-owner">New owner email</label>
    <input id="transfer-owner" type="email" value={email} autoComplete="off" onChange={event => setEmail(event.target.value)}/>
  </ConfirmDialog>;
}
