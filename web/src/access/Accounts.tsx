import {useRef, useState, type FormEvent} from 'react';
import type {CreatedToken, Organization, OrgDetail, ServiceAccount, Session, TeamInfo, TokenRecord} from '../api/types';
import {APIError, request} from '../api/client';
import {reloadPage} from '../shared/navigation';
import {Loading, Problem, useResource} from '../shared/Resource';
import {QuotaSummary} from './Quota';
import {TeamGroupLink} from './TeamGroupLink';

function failure(error: unknown) {
  return error instanceof APIError ? error.message : 'The request did not finish. Check the page before trying again.';
}

function useLock() {
  const held = useRef(false);
  const [pending, setPending] = useState(false);
  return {
    pending,
    begin() {
      if (held.current) return false;
      held.current = true;
      setPending(true);
      return true;
    },
    end() {
      held.current = false;
      setPending(false);
    },
  };
}

export function OrgList({organizations}: {organizations: Organization[]}) {
  return <>
    <div className="pagehead"><div><div className="eyebrow">Workspace</div><h1>Organizations</h1><p>The organizations you belong to.</p></div></div>
    <section className="card card-body">
      {organizations.length ? organizations.map(org => <article key={org.id}><h2><a href={'/console/organizations/' + encodeURIComponent(org.slug)}>{org.name}</a></h2><p>{org.slug} · {org.role || 'Member'}</p></article>) : <p>You do not belong to an organization. Ask a platform administrator for access.</p>}
    </section>
  </>;
}

export function AccountPage({session}: {session: Session}) {
  return <>
    <div className="pagehead"><div><div className="eyebrow">Workspace</div><h1>Account</h1><p>Your identity, browser session and personal tokens.</p></div></div>
    <section className="card card-body"><dl>
      <dt>Name</dt><dd>{session.user.name || 'Not provided'}</dd>
      <dt>Email</dt><dd>{session.user.email}</dd>
      <dt>Idle timeout</dt><dd>{session.idle_timeout_seconds / 60} minutes</dd>
      <dt>Maximum session lifetime</dt><dd>{session.max_lifetime_seconds / 60} minutes</dd>
      <dt>Idle deadline</dt><dd><time dateTime={session.idle_expires_at}>{new Date(session.idle_expires_at).toLocaleString()}</time></dd>
      <dt>Absolute deadline</dt><dd><time dateTime={session.expires_at}>{new Date(session.expires_at).toLocaleString()}</time></dd>
      <dt>Platform role</dt><dd>{session.can_administer_platform ? 'Administrator' : 'Developer'}</dd>
    </dl></section>
    <Tokens/>
  </>;
}

function Tokens() {
  const listed = useResource<TokenRecord[]>('/api/tokens');
  const [name, setName] = useState('');
  const [secret, setSecret] = useState('');
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      const created = await request<CreatedToken>('/api/tokens', {method: 'POST', body: {name: name.trim()}});
      setSecret(created.token);
      setName('');
      lock.end();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <section className="card card-body">
    <h2>Personal tokens</h2>
    {secret ? <section aria-label="New token secret"><p>This token secret is shown once.</p><pre className="codebox">{secret}</pre></section> : null}
    <form aria-label="Create a personal token" className="form" onSubmit={event => { void submit(event); }}>
      {message ? <p role="alert">{message}</p> : null}
      <label htmlFor="token-name">Token name</label>
      <input id="token-name" value={name} autoComplete="off" required onChange={event => setName(event.target.value)}/>
      <div className="form-actions"><button type="submit" className="button primary" disabled={lock.pending}>{lock.pending ? 'Creating token…' : 'Create token'}</button></div>
    </form>
    {listed.error ? <Problem error={listed.error}/> : !Array.isArray(listed.data) ? <Loading/> : listed.data.length === 0 ? <p>No personal tokens yet.</p> : <ul>{listed.data.map(token => <li key={token.id}>{token.name} <span>{token.prefix}</span></li>)}</ul>}
  </section>;
}

export function OrganizationPage({slug, canAdminister}: {slug: string; canAdminister: boolean}) {
  const detail = useResource<OrgDetail>('/api/orgs/' + encodeURIComponent(slug));
  if (detail.error) return <Problem error={detail.error}/>;
  if (!detail.data || !detail.data.slug) return <Loading/>;
  const org = detail.data;
  const canManage = org.role === 'owner' || canAdminister;
  const teams = Array.isArray(org.teams) ? org.teams : [];
  const members = Array.isArray(org.members) ? org.members : [];
  return <>
    <a href="/console/organizations">Organizations</a>
    <div className="pagehead"><div><div className="eyebrow">{org.slug} / Organization</div><h1>{org.name}</h1><p>{org.role === 'owner' ? 'You own this organization.' : org.role ? 'You are a member.' : 'Viewed as a platform administrator.'}</p></div></div>
    <section className="card card-body"><h2>Members</h2><ul>{members.map(member => <li key={member.user_id}>{member.email || member.user_id} · {member.role}</li>)}</ul></section>
    {canManage ? <QuotaSummary slug={org.slug}/> : null}
    <h2>Teams</h2>
    {teams.map(team => <TeamCard key={team.id} orgSlug={org.slug} team={team} canManage={canManage}/>)}
    {canManage ? <CreateTeam slug={org.slug}/> : null}
    <ServiceAccounts slug={org.slug} canManage={canManage}/>
  </>;
}

function TeamCard({orgSlug, team, canManage}: {orgSlug: string; team: TeamInfo; canManage: boolean}) {
  const managed = !!team.scim_group_id;
  const members = team.members ?? [];
  const [email, setEmail] = useState('');
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function change(member: string, add: boolean) {
    if (member === '' || !lock.begin()) return;
    setMessage('');
    try {
      await request('/api/orgs/' + encodeURIComponent(orgSlug) + '/teams/' + encodeURIComponent(team.slug) + '/members/' + encodeURIComponent(member), {method: add ? 'PUT' : 'DELETE', body: add ? {} : undefined});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <section className="card card-body" aria-label={team.name}>
    <h3>{team.name}</h3>
    {managed ? <p>Managed by your identity provider · {team.scim_group_name || team.scim_group_id}</p> : null}
    {canManage ? <TeamGroupLink orgSlug={orgSlug} team={team}/> : null}
    {message ? <p role="alert">{message}</p> : null}
    <ul>{members.map(member => <li key={member}>{member}{canManage && !managed ? <button type="button" disabled={lock.pending} onClick={() => { void change(member, false); }}>Remove {member}</button> : null}</li>)}</ul>
    {canManage && !managed ? <form className="form" aria-label={'Add a member to ' + team.name} onSubmit={event => { event.preventDefault(); void change(email.trim(), true); }}>
      <label htmlFor={'member-' + team.slug}>Member email</label>
      <input id={'member-' + team.slug} type="email" value={email} autoComplete="off" required onChange={event => setEmail(event.target.value)}/>
      <div className="form-actions"><button type="submit" disabled={lock.pending}>Add member</button></div>
    </form> : null}
  </section>;
}

function CreateTeam({slug}: {slug: string}) {
  const [name, setName] = useState('');
  const [teamSlug, setTeamSlug] = useState('');
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request('/api/orgs/' + encodeURIComponent(slug) + '/teams', {method: 'POST', body: {slug: teamSlug.trim(), name: name.trim()}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <form aria-label="Create a team" className="card card-body form" onSubmit={event => { void submit(event); }}>
    <h2>New team</h2>
    {message ? <p role="alert">{message}</p> : null}
    <label htmlFor="team-name">Team name</label>
    <input id="team-name" value={name} autoComplete="off" required onChange={event => setName(event.target.value)}/>
    <label htmlFor="team-slug">Team slug</label>
    <input id="team-slug" value={teamSlug} autoComplete="off" required onChange={event => setTeamSlug(event.target.value)}/>
    <div className="form-actions"><button type="submit" disabled={lock.pending}>{lock.pending ? 'Creating team…' : 'Create team'}</button></div>
  </form>;
}

function ServiceAccounts({slug, canManage}: {slug: string; canManage: boolean}) {
  const listed = useResource<ServiceAccount[]>('/api/orgs/' + encodeURIComponent(slug) + '/service-accounts');
  const [name, setName] = useState('');
  const [message, setMessage] = useState('');
  const [secret, setSecret] = useState('');
  const lock = useLock();
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request('/api/orgs/' + encodeURIComponent(slug) + '/service-accounts', {method: 'POST', body: {name: name.trim()}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  async function issue(account: string, tokenName: string) {
    if (!lock.begin()) return;
    setMessage('');
    try {
      const created = await request<CreatedToken>('/api/orgs/' + encodeURIComponent(slug) + '/service-accounts/' + encodeURIComponent(account) + '/tokens', {method: 'POST', body: {name: tokenName}});
      setSecret(created.token);
      lock.end();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <section className="card card-body">
    <h2>Service accounts</h2>
    {message ? <p role="alert">{message}</p> : null}
    {secret ? <section aria-label="New token secret"><p>This token secret is shown once.</p><pre className="codebox">{secret}</pre></section> : null}
    {listed.error ? <Problem error={listed.error}/> : !Array.isArray(listed.data) ? <Loading/> : listed.data.length === 0 ? <p>No service accounts yet.</p> : listed.data.map(account => <ServiceToken key={account.id} account={account} pending={lock.pending} onIssue={issue}/>)}
    {canManage ? <form aria-label="Create a service account" className="form" onSubmit={event => { void create(event); }}>
      <label htmlFor="service-name">Service account name</label>
      <input id="service-name" value={name} autoComplete="off" required onChange={event => setName(event.target.value)}/>
      <div className="form-actions"><button type="submit" disabled={lock.pending}>{lock.pending ? 'Creating service account…' : 'Create service account'}</button></div>
    </form> : null}
  </section>;
}

function ServiceToken({account, pending, onIssue}: {account: ServiceAccount; pending: boolean; onIssue: (account: string, tokenName: string) => void}) {
  const [tokenName, setTokenName] = useState('ci');
  return <article>
    <h3>{account.name}</h3>
    <form className="form" aria-label={'Issue a token for ' + account.name} onSubmit={event => { event.preventDefault(); onIssue(account.name, tokenName.trim() || 'ci'); }}>
      <label htmlFor={'service-token-' + account.name}>Token name</label>
      <input id={'service-token-' + account.name} value={tokenName} autoComplete="off" onChange={event => setTokenName(event.target.value)}/>
      <div className="form-actions"><button type="submit" disabled={pending}>Issue token</button></div>
    </form>
  </article>;
}
