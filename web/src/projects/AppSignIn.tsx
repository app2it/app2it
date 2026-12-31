import {useEffect, useId, useRef, useState, type FormEvent} from 'react';
import type {AppAuthInfo, AppGrant, TeamInfo} from '../api/types';
import {APIError, request} from '../api/client';
import {Loading, Problem, useResource} from '../shared/Resource';
import {failure, useLock} from '../shared/operations';
import {ProtectionBadge} from './ProtectionBadge';

// AppSignIn is the owner's control for app2it sign-in: protection
// and app-access grants. Each change shows the policy the API returns and
// reports the new protection to onChange.
export function AppSignIn({slug, orgSlug, onChange, noun = 'app'}: {slug: string; orgSlug?: string; noun?: 'app' | 'page'; onChange?: (protectedNow: boolean) => void}) {
  const path = '/api/projects/' + encodeURIComponent(slug) + '/app-auth';
  const loaded = useResource<AppAuthInfo>(path);
  const [policy, setPolicy] = useState<AppAuthInfo>();
  const [message, setMessage] = useState('');
  const [confirming, setConfirming] = useState(false);
  const [status, setStatus] = useState('');
  const makePublic = useRef<HTMLButtonElement>(null);
  const protect = useRef<HTMLButtonElement>(null);
  // The button that was pressed disappears when protection changes; move
  // focus to the one that replaces it.
  const [refocus, setRefocus] = useState(false);
  const lock = useLock();
  const current = policy ?? loaded.data;
  const isProtected = current?.protected;
  useEffect(() => {
    if (!refocus || isProtected === undefined) return;
    (isProtected ? makePublic : protect).current?.focus();
    setRefocus(false);
  }, [refocus, isProtected]);
  if (loaded.error) return <Problem error={loaded.error}/>;
  if (!current) return <Loading/>;

  async function send(method: string, url: string, body: unknown, done: string) {
    if (!lock.begin()) return false;
    const was = current?.protected;
    setMessage('');
    setStatus('');
    try {
      const next = await request<AppAuthInfo>(url, {method, body});
      setPolicy(next);
      onChange?.(next.protected);
      if (next.protected !== was) setRefocus(true);
      setStatus(done);
      return true;
    } catch (error) {
      setMessage(failure(error));
      if (error instanceof APIError && error.status === 502) {
        // 502: the setting was saved but routes are not updated yet. Keep the
        // message, show the policy the API now holds and close the dialog.
        setConfirming(false);
        try {
          const fresh = await request<AppAuthInfo>(path);
          setPolicy(fresh);
          onChange?.(fresh.protected);
          if (fresh.protected !== was) setRefocus(true);
        } catch {
          // The message already says the change did not finish.
        }
      }
      return false;
    } finally {
      lock.end();
    }
  }
  const grantBody = (g: AppGrant) => g.subject_type === 'team' ? {team: g.name, role: g.role} : {user: g.name, role: g.role};

  return <section className="card card-body" aria-labelledby="app-sign-in-title">
    <div className="card-head"><h2 id="app-sign-in-title">{noun === 'page' ? 'Who can open this page' : 'App sign-in'}</h2><ProtectionBadge protected={current.protected}/></div>
    <p>{current.protected ? 'Visitors must sign in with app2it.' : 'Anyone with the link can ' + (noun === 'page' ? 'open this page.' : 'use this app.')}</p>
    {!current.available ? <p className="notice warn">This installation cannot enforce app2it sign-in: it needs CloudFront routing and the control plane at api.&lt;domain&gt;.</p> : null}
    {current.public_request ? <p className="notice">Waiting for a platform admin to make this {noun} public. Reason given: {current.public_request}</p> : null}
    {message && !confirming ? <p role="alert">{message}</p> : null}
    <p role="status" className="sr-only">{status}</p>
    <div className="form-actions">
      {current.protected
        ? <button type="button" ref={makePublic} disabled={lock.pending} onClick={() => { setMessage(''); setConfirming(true); }}>Make public</button>
        : <button type="button" ref={protect} className="button primary" disabled={lock.pending || !current.available} onClick={() => { void send('PUT', path, {enabled: true}, (noun === 'page' ? 'Page' : 'App') + ' is now protected. It can take a minute or two to reach every visitor.'); }}>Protect</button>}
    </div>
    {confirming ? <ConfirmPublic slug={slug} noun={noun} pending={lock.pending} message={message} needsApproval={current.public_needs_approval ?? false} asked={current.public_request ?? ''}
      onConfirm={async reason => {
        const next = await send('PUT', path, {enabled: false, ...(reason ? {reason} : {})}, current.public_needs_approval ? 'Saved' : (noun === 'page' ? 'Page' : 'App') + ' is now public');
        if (next) setConfirming(false);
      }}
      onClose={() => { setMessage(''); setConfirming(false); makePublic.current?.focus(); }}/> : null}
    <h3>Who may sign in</h3>
    {current.grants.length === 0
      ? <p>{current.protected ? 'Only the project’s owner and teams with access to the project can open the ' + noun + ' until you add grants.' : 'No grants yet.'}</p>
      : <ul>{current.grants.map(g => <li key={`${g.subject_type}:${g.subject_id}:${g.role}`}>
          {g.subject_type === 'team' ? 'Team ' : ''}<span>{g.name}</span> · {g.role}{' '}
          <button type="button" aria-label={`Remove ${g.name} (${g.role})`} disabled={lock.pending} onClick={() => { void send('DELETE', path + '/grants', grantBody(g), 'Grant removed'); }}>Remove</button>
        </li>)}</ul>}
    <AppGrantForm orgSlug={orgSlug} roles={current.grants.map(g => g.role)} pending={lock.pending} onGrant={body => send('POST', path + '/grants', body, 'Grant added')}/>
  </section>;
}

function ConfirmPublic({slug, noun, pending, message, needsApproval, asked, onConfirm, onClose}: {slug: string; noun: string; pending: boolean; message: string; needsApproval: boolean; asked: string; onConfirm: (reason: string) => void; onClose: () => void}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleID = useId();
  const descriptionID = useId();
  const reasonID = useId();
  const [reason, setReason] = useState(asked);
  useEffect(() => { dialog.current?.showModal(); }, []);
  function close() { dialog.current?.close(); onClose(); }
  return <dialog className="confirm" ref={dialog} aria-labelledby={titleID} aria-describedby={descriptionID}
    onCancel={event => { event.preventDefault(); if (!pending) close(); }}>
    <h2 id={titleID}>Make {slug} public?</h2>
    <p id={descriptionID}>Anyone with the link will be able to {noun === 'page' ? 'open the page' : 'use the app'} without signing in. Grants are kept.{needsApproval ? ' A platform admin must approve it. If you are one, it becomes public now.' : ''}</p>
    {needsApproval ? <><label htmlFor={reasonID}>Why should it be public?</label>
      <input id={reasonID} required maxLength={500} autoComplete="off" value={reason} onChange={event => setReason(event.target.value)}/></> : null}
    {message ? <p role="alert">{message}</p> : null}
    <div className="form-actions">
      <button type="button" className="button primary" disabled={pending || (needsApproval && reason.trim() === '')} onClick={() => onConfirm(reason.trim())}>{pending ? 'Saving…' : 'Yes, make public'}</button>
      <button type="button" disabled={pending} onClick={close}>Cancel</button>
    </div>
  </dialog>;
}

// AppGrantForm offers teams only when the owner can list the project's
// organization (orgSlug); otherwise it grants to users.
function AppGrantForm({orgSlug, roles, pending, onGrant}: {orgSlug?: string; roles: string[]; pending: boolean; onGrant: (body: {team?: string; user?: string; role?: string}) => Promise<boolean>}) {
  const [kind, setKind] = useState<'team' | 'user'>(orgSlug ? 'team' : 'user');
  const [who, setWho] = useState('');
  const [role, setRole] = useState('user');
  const roleList = useId();
  // Suggest roles already granted, plus the two most apps start with.
  const suggestions = [...new Set(['user', 'admin', ...roles])].sort();
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const name = who.trim();
    if (name === '') return;
    const body = {[kind]: name, ...(role.trim() && role.trim() !== 'user' ? {role: role.trim()} : {})};
    if (await onGrant(body)) setWho('');
  }
  return <form aria-label="Grant app sign-in" className="form" onSubmit={event => { void submit(event); }}>
    <label htmlFor="app-grant-kind">Grant to</label>
    <select id="app-grant-kind" value={kind} onChange={event => { setKind(event.target.value as 'team' | 'user'); setWho(''); }}>
      {orgSlug ? <option value="team">Team</option> : null}
      <option value="user">User</option>
    </select>
    {!orgSlug ? <p>Teams are listed only for members of the project's organization; grant to a user instead.</p> : null}
    {kind === 'team' && orgSlug
      ? <TeamSelect orgSlug={orgSlug} value={who} onChange={setWho}/>
      : <><label htmlFor="app-grant-user">User email</label>
          <input id="app-grant-user" type="email" required autoComplete="off" value={who} onChange={event => setWho(event.target.value)}/></>}
    <label htmlFor="app-grant-role">Role</label>
    <input id="app-grant-role" list={roleList} value={role} autoComplete="off" onChange={event => setRole(event.target.value)}/>
    <datalist id={roleList}>{suggestions.map(r => <option key={r} value={r}/>)}</datalist>
    <div className="form-actions"><button type="submit" disabled={pending}>Grant</button></div>
  </form>;
}

function TeamSelect({orgSlug, value, onChange}: {orgSlug: string; value: string; onChange: (slug: string) => void}) {
  const teams = useResource<TeamInfo[]>('/api/orgs/' + encodeURIComponent(orgSlug) + '/teams');
  const list = Array.isArray(teams.data) ? teams.data : [];
  if (teams.error) return <p>Teams could not be loaded; grant to a user instead.</p>;
  return <><label htmlFor="app-grant-team">Team</label>
    <select id="app-grant-team" required value={value} onChange={event => onChange(event.target.value)}>
      <option value="">Choose a team</option>
      {list.map(t => <option key={t.id} value={t.slug}>{t.name}</option>)}
    </select></>;
}
