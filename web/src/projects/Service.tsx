import {useState, type FormEvent} from 'react';
import type {Outage, Project} from '../api/types';
import {request} from '../api/client';
import {reloadPage} from '../shared/navigation';
import {failure, useLock} from '../shared/operations';
import {useSession} from '../auth/session';
import {ConfirmDialog} from './Operations';
import {ago, createdLabel} from './format';

const since = (o: Outage) => <time dateTime={o.since} title={createdLabel(o.since)}>{ago(o.since)}</time>;

// ServiceBadge replaces "Live" while an app is out of service.
export function ServiceBadge({maintenance, disabled}: {maintenance?: Outage; disabled?: Outage}) {
  if (disabled) return <span className="badge bad">Disabled</span>;
  return maintenance ? <span className="badge warn">In maintenance</span> : null;
}

// ServiceNotice says on every section why visitors can't use the app.
export function ServiceNotice({project: p}: {project: Project}) {
  const noun = p.kind === 'page' ? 'page' : 'app';
  return <>
    {p.disabled ? <section className="notice warn" aria-label={'Disabled ' + noun}><div>
      <p><strong>This {noun} is disabled:</strong> {p.disabled.reason}</p>
      <p>Nobody can open it{noun === 'app' ? ', its jobs are skipped, and it gets no deploys' : ''}. Disabled {since(p.disabled)}{p.disabled.by_admin ? ' by a platform admin, who can enable it again' : ''}.</p>
    </div></section> : null}
    {p.maintenance ? <section className="notice warn" aria-label="Maintenance"><div>
      <p><strong>In maintenance:</strong> {p.maintenance.reason}</p>
      <p>{p.disabled ? 'Once the ' + noun + ' is enabled, visitors see' : 'Visitors see'} a holding page with this reason until someone ends the maintenance. Started {since(p.maintenance)}.{p.maintenance.back_at ? ' Expected back ' + createdLabel(p.maintenance.back_at) + '.' : ''}</p>
    </div></section> : null}
  </>;
}

// ServiceControls puts an app in or out of maintenance, and disables or
// enables it. Maintainers only; the server checks that too.
export function ServiceControls({project: p}: {project: Project}) {
  const {state} = useSession();
  const isAdmin = state.kind === 'ready' && state.session.user.is_admin;
  const noun = p.kind === 'page' ? 'page' : 'app';
  const [reason, setReason] = useState('');
  const [backAt, setBackAt] = useState('');
  const [why, setWhy] = useState('');
  const [confirming, setConfirming] = useState(false);
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function send(method: string, action: string, body?: unknown) {
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(p.slug) + '/' + action, {method, body});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  function startMaintenance(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void send('POST', 'maintenance', {reason: reason.trim(), ...(backAt ? {back_at: new Date(backAt).toISOString()} : {})});
  }
  const adminOnly = p.disabled?.by_admin && !isAdmin;
  return <section className="card card-body" aria-labelledby="service-title">
    <h2 id="service-title">Take out of service</h2>
    {message && !confirming ? <p role="alert">{message}</p> : null}
    <h3>Maintenance</h3>
    {p.maintenance ? <>
      <p>Maintenance is on.</p>
      <div className="form-actions"><button type="button" className="button primary" disabled={lock.pending} onClick={() => { void send('DELETE', 'maintenance'); }}>End maintenance</button></div>
    </> : <form aria-label="Start maintenance" className="form" onSubmit={startMaintenance}>
      <p>Shows a holding page at the live address.{noun === 'app' ? ' Previews, jobs and deploys go on.' : ''} It lasts until you end it.</p>
      <label htmlFor="maintenance-reason">Reason</label>
      <input id="maintenance-reason" required maxLength={200} autoComplete="off" aria-describedby="maintenance-reason-help" value={reason} onChange={event => setReason(event.target.value)}/>
      <small id="maintenance-reason-help">Anyone who opens the address reads this, even without signing in.</small>
      <label htmlFor="maintenance-back">Expected back (optional)</label>
      <input id="maintenance-back" type="datetime-local" value={backAt} onChange={event => setBackAt(event.target.value)}/>
      <div className="form-actions"><button type="submit" disabled={lock.pending || reason.trim() === ''}>Start maintenance</button></div>
    </form>}
    <h3>{p.disabled ? 'Disabled' : 'Disable'}</h3>
    {p.disabled ? adminOnly ? <p>A platform admin disabled this {noun}. Only a platform admin can enable it again.</p> : <>
      <p>Enabling it brings it back as it was.</p>
      <div className="form-actions"><button type="button" className="button primary" disabled={lock.pending} onClick={() => { void send('POST', 'enable'); }}>Enable {noun}</button></div>
    </> : <form aria-label={'Disable this ' + noun} className="form" onSubmit={event => { event.preventDefault(); setMessage(''); setConfirming(true); }}>
      <p>Turns the {noun} off everywhere{noun === 'app' ? ', previews included. Jobs are skipped, and deploys, rollbacks and tasks are refused' : ''}. Nothing is deleted.</p>
      <label htmlFor="disable-reason">Reason for disabling</label>
      <input id="disable-reason" required maxLength={200} autoComplete="off" aria-describedby="disable-reason-help" value={why} onChange={event => setWhy(event.target.value)}/>
      <small id="disable-reason-help">For the project’s members and the audit log. Visitors don’t see it.</small>
      <div className="form-actions"><button type="submit" disabled={lock.pending || why.trim() === ''}>Disable {noun}…</button></div>
    </form>}
    {confirming ? <ConfirmDialog title={'Disable ' + p.slug + '?'} confirmLabel={'Yes, disable ' + noun} pending={lock.pending} message={message}
      onConfirm={() => { void send('POST', 'disable', {reason: why.trim()}); }} onCancel={() => { setMessage(''); setConfirming(false); }}>
      <p>Nobody will be able to open it until it is enabled again.</p>
    </ConfirmDialog> : null}
  </section>;
}
