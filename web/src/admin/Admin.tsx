import {useRef, useState} from 'react';
import type {Activity, AuditEvent, UserSummary} from '../api/types';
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
  const result = useResource<UserSummary[]>('/api/admin/users?all=1');
  const [erasing, setErasing] = useState<UserSummary>();
  if (result.error) return <Problem error={result.error}/>;
  if (!Array.isArray(result.data)) return <Loading/>;
  const gone = result.data.filter(user => user.status === 'deleted' || user.status === 'erased');
  const accounts = result.data.filter(user => !gone.includes(user));
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>Users</h1><p>Every account on this installation and how many projects each owns.</p></div></div>
    <section className="card"><div className="table-wrap"><table><caption className="sr-only">Users</caption><thead><tr><th scope="col">Name</th><th scope="col">Email</th><th scope="col">Status</th><th scope="col">Projects</th></tr></thead><tbody>{accounts.map(user => <tr key={user.id}><td>{user.name || '—'}</td><td>{user.email}</td><td>{user.status}</td><td>{user.project_count}</td></tr>)}</tbody></table></div></section>
    {gone.length === 0 ? null : <section className="card"><div className="card-head"><h2>Deleted users</h2></div><div className="table-wrap"><table><caption className="sr-only">Deleted users</caption><thead><tr><th scope="col">Email</th><th scope="col">Status</th><th scope="col">Actions</th></tr></thead><tbody>{gone.map(user => <tr key={user.id}><td>{user.email}</td><td>{user.status}</td><td>{user.status === 'deleted' ? <button type="button" onClick={() => setErasing(user)}>Erase {user.email}</button> : '—'}</td></tr>)}</tbody></table></div></section>}
    {erasing ? <EraseDialog user={erasing} onClose={() => setErasing(undefined)}/> : null}
  </>;
}

function EraseDialog({user, onClose}: {user: UserSummary; onClose: () => void}) {
  const [confirm, setConfirm] = useState('');
  const [message, setMessage] = useState('');
  const held = useRef(false);
  const [pending, setPending] = useState(false);
  const matches = confirm.trim().toLowerCase() === user.email.toLowerCase();
  async function submit() {
    if (held.current || !matches) return;
    held.current = true;
    setPending(true); setMessage('');
    try {
      await request('/api/admin/users/' + encodeURIComponent(user.id) + '/erase', {method: 'POST', body: {confirm: confirm.trim()}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      held.current = false;
      setPending(false);
    }
  }
  return <ConfirmDialog title={'Erase ' + user.email} confirmLabel="Erase for good" pending={pending} disabled={!matches} message={message} onConfirm={() => { void submit(); }} onCancel={() => { if (!pending) onClose(); }}>
    <p>This removes the person's name, email address and sign-in from app2it. It can't be undone. The audit log stays complete and shows their user ID instead.</p>
    <label htmlFor="erase-confirm">Type {user.email} to confirm</label>
    <input id="erase-confirm" type="email" value={confirm} autoComplete="off" onChange={event => setConfirm(event.target.value)}/>
  </ConfirmDialog>;
}

// An erased user's name already says "erased user".
function auditTarget(event: AuditEvent) {
  const name = event.names?.[event.target_id];
  return name?.startsWith('erased user ') ? name : event.target_type + ' ' + (name ?? event.target_id);
}

export function AdminAudit() {
  const result = useResource<AuditEvent[]>('/api/admin/audit');
  if (result.error) return <Problem error={result.error}/>;
  if (!Array.isArray(result.data)) return <Loading/>;
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>Audit log</h1><p>Append-only record of who changed what, newest last.</p></div></div>
    {result.data.length === 0 ? <p>No audit events.</p> : <section className="card"><div className="table-wrap"><table><caption className="sr-only">Audit events</caption><thead><tr><th scope="col">When</th><th scope="col">Action</th><th scope="col">Actor</th><th scope="col">Target</th></tr></thead><tbody>{result.data.map(event => <tr key={event.seq}><td><time dateTime={event.time}>{createdLabel(event.time)}</time></td><td>{event.action}</td><td>{event.actor}</td><td>{auditTarget(event)}</td></tr>)}</tbody></table></div></section>}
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
