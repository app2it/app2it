import {useRef, useState, type FormEvent} from 'react';
import type {AdminIdentity, CreatedSCIMToken, SCIMToken} from '../api/types';
import {APIError, request} from '../api/client';
import {reloadPage} from '../shared/navigation';
import {Loading, Problem, useResource} from '../shared/Resource';
import {ConfirmDialog} from '../projects/Operations';
import {createdLabel} from '../projects/format';

// Identity & provisioning (DECISIONS.md D82): SCIM tokens are created,
// rotated and revoked here; single sign-on is shown read-only.

function failure(error: unknown) {
  return error instanceof APIError ? error.message : 'The request did not finish. Check the page before trying again.';
}

function lifetimeLabel(days: number) {
  return days === 0 ? 'Never expires' : days === 365 ? '1 year' : days + ' days';
}

function duration(seconds?: number) {
  if (!seconds) return '—';
  const hours = seconds / 3600;
  return hours >= 1 ? hours + (hours === 1 ? ' hour' : ' hours') : Math.round(seconds / 60) + ' minutes';
}

export function tokenState(token: SCIMToken, now = Date.now()) {
  if (token.revoked_at) return {label: 'Revoked', tone: ''};
  if (token.expires_at && Date.parse(token.expires_at) <= now) return {label: 'Expired', tone: ''};
  if (token.expires_at && Date.parse(token.expires_at) - now <= 14 * 24 * 3600 * 1000) return {label: 'Expires soon', tone: 'warn'};
  return {label: 'Active', tone: 'good'};
}

function CopyButton({text, label}: {text: string; label: string}) {
  const [done, setDone] = useState(false);
  return <button type="button" onClick={() => { void navigator.clipboard?.writeText(text).then(() => setDone(true), () => setDone(false)); }}>{done ? 'Copied' : label}</button>;
}

export function AdminIdentityPage() {
  const result = useResource<AdminIdentity>('/api/admin/identity');
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || !result.data.scim) return <Loading/>;
  const {sso, scim} = result.data;
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>Identity &amp; provisioning</h1><p>Single sign-on and SCIM provisioning from your identity provider.</p></div></div>
    {scim.state === 'expiring' ? <p className="notice warn" role="status">The SCIM token expires {scim.expires_at ? createdLabel(scim.expires_at) : 'soon'}. Create a new token and update your identity provider before then, or provisioning stops.</p> : null}
    {scim.state === 'off' ? <p className="notice" role="status">SCIM provisioning is off. Your identity provider cannot create or deactivate accounts until you create a token.</p> : null}
    <SSOCard sso={sso}/>
    <SCIMCard scim={scim}/>
  </>;
}

function SSOCard({sso}: {sso: AdminIdentity['sso']}) {
  return <section className="card" aria-labelledby="sso-title">
    <div className="card-head"><h2 id="sso-title">Single sign-on</h2><span className={sso.enabled ? 'badge good' : 'badge'}><span className="dot" aria-hidden="true"/>{sso.enabled ? 'Configured' : 'Not configured'}</span></div>
    {sso.enabled ? <dl className="card-body details">
      <div><dt>Issuer</dt><dd>{sso.issuer}</dd></div>
      <div><dt>Client ID</dt><dd>{sso.client_id}</dd></div>
      <div><dt>Sign-in redirect URI</dt><dd>{sso.callback_url}</dd></div>
      <div><dt>Browser sessions</dt><dd>{duration(sso.idle_timeout_seconds)} idle · {duration(sso.max_lifetime_seconds)} maximum</dd></div>
    </dl> : <div className="card-body"><p>Browser sign-in is off. An operator turns it on with <code>host-config --oidc-issuer …</code>.</p></div>}
    <div className="card-body"><p>These settings are read-only here. Operators change them with <code>host-config</code> and an upgrade; the client secret is never shown.</p></div>
  </section>;
}

function SCIMCard({scim}: {scim: AdminIdentity['scim']}) {
  const lifetimes = scim.lifetimes.length ? scim.lifetimes : [30, 90, 180, 365, 0];
  const [days, setDays] = useState(90);
  const [created, setCreated] = useState<CreatedSCIMToken | null>(null);
  const [message, setMessage] = useState('');
  const [confirming, setConfirming] = useState(false);
  const [pending, setPending] = useState(false);
  const held = useRef(false);
  const active = scim.state !== 'off';
  async function run(action: () => Promise<void>) {
    if (held.current) return;
    held.current = true; setPending(true); setMessage('');
    try { await action(); } catch (error) { setMessage(failure(error)); } finally { held.current = false; setPending(false); }
  }
  function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void run(async () => { setCreated(await request<CreatedSCIMToken>('/api/admin/scim/token', {method: 'POST', body: {expires_in_days: days}})); });
  }
  function revoke() {
    void run(async () => { await request('/api/admin/scim/token', {method: 'DELETE'}); setConfirming(false); reloadPage(); });
  }
  const statusLabel = {off: 'Off', active: 'Active', expiring: 'Expires soon', overlap: 'Rotation overlap'}[scim.state];
  return <section className="card" aria-labelledby="scim-title">
    <div className="card-head"><h2 id="scim-title">SCIM provisioning</h2><span className={scim.state === 'active' ? 'badge good' : scim.state === 'off' ? 'badge' : 'badge warn'}><span className="dot" aria-hidden="true"/>{statusLabel}</span></div>
    <div className="card-body">
      <p>Your identity provider creates, updates and deactivates app2it accounts with these settings. Use the token as an HTTP header (bearer) credential, and <code>userName</code> as the unique identifier.</p>
      <dl className="details">
        <div><dt>SCIM connector base URL</dt><dd><code>{scim.base_url}</code> <CopyButton text={scim.base_url} label="Copy URL"/></dd></div>
        <div><dt>Current token expires</dt><dd>{!active ? 'No active token' : scim.expires_at ? createdLabel(scim.expires_at) : 'Never'}</dd></div>
      </dl>
      {message ? <p role="alert">{message}</p> : null}
      {created ? <section className="notice good" aria-label="New SCIM token">
        <div>
          <p><strong>Copy this token now. It is shown only once.</strong> {active ? 'Earlier tokens keep working for 24 hours while you update your identity provider.' : ''}</p>
          <pre className="codebox">{created.token}</pre>
          <p>Expires: {created.expires_at ? createdLabel(created.expires_at) : 'never'}</p>
          <div className="form-actions"><CopyButton text={created.token} label="Copy token"/><button type="button" onClick={() => { setCreated(null); reloadPage(); }}>Done</button></div>
        </div>
      </section> : <form className="form" aria-label={active ? 'Rotate the SCIM token' : 'Create a SCIM token'} onSubmit={create}>
        <label htmlFor="scim-lifetime">Token lifetime</label>
        <select id="scim-lifetime" value={days} onChange={event => setDays(Number(event.target.value))}>{lifetimes.map(n => <option key={n} value={n}>{lifetimeLabel(n)}</option>)}</select>
        <p>{active ? 'A new token replaces the current one. The current token keeps working for 24 hours, so provisioning continues while you update your identity provider.' : 'Creating a token turns provisioning on.'}</p>
        <div className="form-actions">
          <button type="submit" className="button primary" disabled={pending}>{pending ? 'Working…' : active ? 'Rotate token' : 'Create token'}</button>
          {active ? <button type="button" disabled={pending} onClick={() => { setConfirming(true); setMessage(''); }}>Revoke all tokens</button> : null}
        </div>
      </form>}
    </div>
    <TokenTable tokens={scim.tokens}/>
    {confirming ? <ConfirmDialog title="Revoke every SCIM token" confirmLabel="Revoke all tokens" pending={pending} message={message} onConfirm={revoke} onCancel={() => setConfirming(false)}>
      <p>Provisioning stops immediately. Your identity provider can no longer create, update or deactivate accounts until you create a new token.</p>
    </ConfirmDialog> : null}
  </section>;
}

function TokenTable({tokens}: {tokens: SCIMToken[]}) {
  if (tokens.length === 0) return <div className="card-body"><p>No tokens yet.</p></div>;
  return <div className="table-wrap"><table><caption className="sr-only">SCIM tokens</caption>
    <thead><tr><th scope="col">Token</th><th scope="col">Created</th><th scope="col">Expires</th><th scope="col">Last used</th><th scope="col">State</th></tr></thead>
    <tbody>{tokens.map(token => {
      const state = tokenState(token);
      return <tr key={token.id}>
        <td><code>{token.prefix}…</code></td>
        <td>{createdLabel(token.created_at)}<small>{token.created_by}</small></td>
        <td>{token.expires_at ? createdLabel(token.expires_at) : 'Never'}</td>
        <td>{token.last_used_at ? createdLabel(token.last_used_at) : 'Not yet'}</td>
        <td><span className={'badge ' + state.tone}><span className="dot" aria-hidden="true"/>{state.label}</span></td>
      </tr>;
    })}</tbody>
  </table></div>;
}
