import {useRef, useState, type FormEvent, type ReactNode} from 'react';
import type {AccessEntry, Capabilities, DatabaseInfo, Deployment, EnvVar, JobsInfo, Organization, Preview, Project, TeamInfo} from '../api/types';
import {APIError, request} from '../api/client';
import {reloadPage} from '../shared/navigation';
import {Loading, Problem, useResource} from '../shared/Resource';
import {roleAtLeast, shortCommit} from './format';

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

export function ConfirmDialog({title, children, confirmLabel, pending, disabled, message, onConfirm, onCancel}: {
  title: string; children?: ReactNode; confirmLabel: string; pending: boolean; disabled?: boolean; message: string;
  onConfirm: () => void; onCancel: () => void;
}) {
  return <dialog open className="confirm" aria-labelledby="confirm-title">
    <h2 id="confirm-title">{title}</h2>
    {children}
    {message ? <p role="alert">{message}</p> : null}
    <div className="form-actions">
      <button type="button" className="button primary" disabled={pending || disabled} onClick={onConfirm}>{pending ? 'Working…' : confirmLabel}</button>
      <button type="button" disabled={pending} onClick={onCancel}>Cancel</button>
    </div>
  </dialog>;
}

function waitingRelease(deployments?: Deployment[]) {
  if (!Array.isArray(deployments)) return;
  return deployments.find(item => item.target === 'next' && item.status === 'READY');
}

export function DeployForm({slug}: {slug: string}) {
  const [ref, setRef] = useState('');
  const [noTraffic, setNoTraffic] = useState(false);
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (ref.trim() === '') { setMessage('Enter a commit or branch.'); return; }
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request<Deployment>('/api/projects/' + encodeURIComponent(slug) + '/deployments', {method: 'POST', body: {ref: ref.trim(), no_traffic: noTraffic}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <form aria-label="Deploy a commit" className="card card-body form" onSubmit={event => { void submit(event); }}>
    <h2>Deploy</h2>
    <p>Deploy a commit that this installation can resolve. The server queues the deployment.</p>
    {message ? <p role="alert">{message}</p> : null}
    <label htmlFor="deploy-ref">Commit</label>
    <input id="deploy-ref" value={ref} autoComplete="off" required onChange={event => setRef(event.target.value)}/>
    <label className="check"><input type="checkbox" checked={noTraffic} onChange={event => setNoTraffic(event.target.checked)}/> No traffic</label>
    <div className="form-actions"><button type="submit" className="button primary" disabled={lock.pending}>{lock.pending ? 'Deploying…' : 'Deploy'}</button></div>
  </form>;
}

export function ReleaseActions({slug, deployments}: {slug: string; deployments?: Deployment[]}) {
  const [dialog, setDialog] = useState<'promote' | 'rollback' | null>(null);
  const [deploymentID, setDeploymentID] = useState('');
  const [message, setMessage] = useState('');
  const lock = useLock();
  const next = waitingRelease(deployments);
  function close() { if (!lock.pending) { setDialog(null); setMessage(''); } }
  async function confirm() {
    if (!dialog || !lock.begin()) return;
    setMessage('');
    try {
      if (dialog === 'promote') await request('/api/projects/' + encodeURIComponent(slug) + '/promote', {method: 'POST', body: {}});
      else await request('/api/projects/' + encodeURIComponent(slug) + '/rollback', {method: 'POST', body: deploymentID.trim() ? {deployment_id: deploymentID.trim()} : {}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <>
    <div className="form-actions">
      <button type="button" onClick={() => { setDialog('promote'); setMessage(''); }}>Promote</button>
      <button type="button" onClick={() => { setDialog('rollback'); setMessage(''); }}>Roll back</button>
    </div>
    {dialog === 'promote' ? <ConfirmDialog title={'Promote ' + slug} confirmLabel={'Promote ' + slug} pending={lock.pending} message={message} onConfirm={() => { void confirm(); }} onCancel={close}>
      <p>{next ? 'Promote ' + shortCommit(next.commit_sha) + ' of ' + slug + ' from no traffic to live.' : 'Promote the no-traffic release of ' + slug + '.'}</p>
    </ConfirmDialog> : null}
    {dialog === 'rollback' ? <ConfirmDialog title={'Roll back ' + slug} confirmLabel={'Roll back ' + slug} pending={lock.pending} message={message} onConfirm={() => { void confirm(); }} onCancel={close}>
      <p>Roll back {slug} to an earlier live release. This pauses automatic deploys.</p>
      <label htmlFor="rollback-deployment">Deployment to restore</label>
      <input id="rollback-deployment" value={deploymentID} autoComplete="off" onChange={event => setDeploymentID(event.target.value)} aria-describedby="rollback-hint"/>
      <p id="rollback-hint">Leave blank to restore the previous live release.</p>
    </ConfirmDialog> : null}
  </>;
}

export function EnvironmentSection({slug, role}: {slug: string; role?: string}) {
  const {data, error} = useResource<EnvVar[]>('/api/projects/' + encodeURIComponent(slug) + '/env');
  const canEdit = roleAtLeast(role, 'developer');
  if (error) return <Problem error={error}/>;
  if (!data) return <Loading/>;
  return <section className="card">
    <div className="card-head"><h2>Environment</h2></div>
    {data.length === 0 ? <div className="card-body"><h2>No environment variables</h2><p>Variables added here or with the CLI are injected on the next deployment.</p></div> : <div className="table-wrap"><table><caption className="sr-only">Environment variables</caption><thead><tr><th scope="col">Key</th><th scope="col">Value</th></tr></thead><tbody>{data.map(variable => <tr key={variable.key}><td><code>{variable.key}</code></td><td>{variable.secret ? 'Hidden' : variable.value}</td></tr>)}</tbody></table></div>}
    <p className="card-body">Secret values stay on the server. Changes apply on the next deployment.</p>
    {canEdit ? <EnvEditor slug={slug}/> : null}
  </section>;
}

function EnvEditor({slug}: {slug: string}) {
  const [key, setKey] = useState('');
  const [value, setValue] = useState('');
  const [secret, setSecret] = useState(false);
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(slug) + '/env', {method: 'POST', body: [{key: key.trim(), value, secret}]});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <form aria-label="Environment variable" className="card-body form" onSubmit={event => { void submit(event); }}>
    {message ? <p role="alert">{message}</p> : null}
    <label htmlFor="env-key">Key</label>
    <input id="env-key" value={key} autoComplete="off" required onChange={event => setKey(event.target.value)}/>
    <label htmlFor="env-value">Value</label>
    <input id="env-value" type={secret ? 'password' : 'text'} value={value} autoComplete="off" onChange={event => setValue(event.target.value)}/>
    <label className="check"><input type="checkbox" checked={secret} onChange={event => setSecret(event.target.checked)}/> Secret</label>
    <div className="form-actions"><button type="submit" className="button primary" disabled={lock.pending}>{lock.pending ? 'Saving…' : 'Save variable'}</button></div>
  </form>;
}

export function SettingsForm({project}: {project: Project}) {
  const [manual, setManual] = useState(!!project.manual_deploy);
  const [verify, setVerify] = useState(!!project.verify_first);
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(project.slug), {method: 'PATCH', body: {manual_deploy: manual, verify_first: verify}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <form aria-label="Project settings" className="card card-body form" onSubmit={event => { void submit(event); }}>
    <h2>Settings</h2>
    {message ? <p role="alert">{message}</p> : null}
    <label className="check"><input type="checkbox" checked={manual} onChange={event => setManual(event.target.checked)}/> Pause automatic deploys</label>
    <label className="check"><input type="checkbox" checked={verify} onChange={event => setVerify(event.target.checked)}/> Verify first</label>
    <div className="form-actions"><button type="submit" disabled={lock.pending}>{lock.pending ? 'Saving…' : 'Save settings'}</button></div>
  </form>;
}

export function AccessGrants({slug, orgID}: {slug: string; orgID: string}) {
  const orgs = useResource<Organization[]>('/api/orgs');
  const access = useResource<AccessEntry[]>('/api/projects/' + encodeURIComponent(slug) + '/access');
  const org = Array.isArray(orgs.data) ? orgs.data.find(item => item.id === orgID) : undefined;
  return <section className="card card-body">
    <h2>Access</h2>
    {access.error ? <Problem error={access.error}/> : !Array.isArray(access.data) ? <Loading/> : access.data.length === 0 ? <p>No team grants yet.</p> : <ul>{access.data.map(entry => <li key={entry.team}>{entry.team} · {entry.role}</li>)}</ul>}
    {org ? <GrantForm slug={slug} orgSlug={org.slug}/> : null}
  </section>;
}

function GrantForm({slug, orgSlug}: {slug: string; orgSlug: string}) {
  const teams = useResource<TeamInfo[]>('/api/orgs/' + encodeURIComponent(orgSlug) + '/teams');
  const [team, setTeam] = useState('');
  const [role, setRole] = useState('viewer');
  const [message, setMessage] = useState('');
  const lock = useLock();
  const list = Array.isArray(teams.data) ? teams.data : [];
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (team === '' || !lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(slug) + '/access/' + encodeURIComponent(team), {method: 'PUT', body: {role}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  if (teams.error) return <Problem error={teams.error}/>;
  if (!Array.isArray(teams.data)) return <Loading/>;
  return <form aria-label="Grant project access" className="form" onSubmit={event => { void submit(event); }}>
    {message ? <p role="alert">{message}</p> : null}
    <label htmlFor="grant-team">Team</label>
    <select id="grant-team" required value={team} onChange={event => setTeam(event.target.value)}>
      <option value="">Choose a team</option>
      {list.map(item => <option key={item.id} value={item.slug}>{item.name}</option>)}
    </select>
    <label htmlFor="grant-role">Role</label>
    <select id="grant-role" value={role} onChange={event => setRole(event.target.value)}>
      <option value="viewer">viewer</option>
      <option value="developer">developer</option>
      <option value="maintainer">maintainer</option>
    </select>
    <div className="form-actions"><button type="submit" disabled={lock.pending}>{lock.pending ? 'Granting…' : 'Grant access'}</button></div>
  </form>;
}

export function InstallationSections({project, capabilities}: {project: Project; capabilities?: Capabilities}) {
  if (!capabilities) return null;
  return <>
    <Previews slug={project.slug} canLink={capabilities.preview_links && roleAtLeast(project.role, 'viewer')}/>
    <DatabasePanel slug={project.slug} role={project.role} enabled={capabilities.databases}/>
    <GitHubPanel project={project} enabled={capabilities.github}/>
    <JobsPanel slug={project.slug} role={project.role} canRun={capabilities.jobs}/>
  </>;
}

function Previews({slug, canLink}: {slug: string; canLink: boolean}) {
  const {data, error} = useResource<unknown>('/api/projects/' + encodeURIComponent(slug) + '/previews');
  const [branch, setBranch] = useState('');
  const [message, setMessage] = useState('');
  const [link, setLink] = useState('');
  const lock = useLock();
  if (error) return <Problem error={error}/>;
  if (!Array.isArray(data)) return null;
  const previews = data.filter((item): item is Preview => !!item && typeof item === 'object' && typeof (item as Preview).branch === 'string');
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      const created = await request<{url: string}>('/api/projects/' + encodeURIComponent(slug) + '/previews/link', {method: 'POST', body: {branch: branch.trim()}});
      setLink(created.url);
      lock.end();
    } catch (caught) {
      setMessage(failure(caught));
      lock.end();
    }
  }
  return <section className="card card-body">
    <h2>Previews</h2>
    {previews.length === 0 ? <p>No previews.</p> : <ul>{previews.map(preview => <li key={preview.branch}>{preview.branch}</li>)}</ul>}
    {canLink ? <form aria-label="Create a preview link" className="form" onSubmit={event => { void create(event); }}>
      {message ? <p role="alert">{message}</p> : null}
      <label htmlFor="preview-branch">Preview branch</label>
      <input id="preview-branch" value={branch} autoComplete="off" required onChange={event => setBranch(event.target.value)}/>
      <div className="form-actions"><button type="submit" disabled={lock.pending}>{lock.pending ? 'Creating link…' : 'Create preview link'}</button></div>
      {link ? <p>Signed link: {link}</p> : null}
    </form> : <p>Private links are not available on this installation.</p>}
  </section>;
}

function DatabasePanel({slug, role, enabled}: {slug: string; role?: string; enabled: boolean}) {
  if (!enabled) return <section className="card card-body"><h2>Database</h2><p>This installation does not provision databases.</p></section>;
  return <ConfiguredDatabase slug={slug} role={role}/>;
}

function ConfiguredDatabase({slug, role}: {slug: string; role?: string}) {
  const result = useResource<DatabaseInfo>('/api/projects/' + encodeURIComponent(slug) + '/database');
  const [revealed, setRevealed] = useState('');
  const [message, setMessage] = useState('');
  const [confirming, setConfirming] = useState(false);
  const [typed, setTyped] = useState('');
  const lock = useLock();
  const missing = result.error instanceof APIError && result.error.status === 404;
  const canManage = roleAtLeast(role, 'maintainer');
  async function create() {
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(slug) + '/database', {method: 'POST', body: {}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  async function reveal() {
    if (!lock.begin()) return;
    setMessage('');
    try {
      const info = await request<DatabaseInfo>('/api/projects/' + encodeURIComponent(slug) + '/database?include=connection_url');
      setRevealed(info.connection_url ?? '');
      lock.end();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  async function destroy() {
    if (typed !== slug || !lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(slug) + '/database?confirm=' + encodeURIComponent(typed), {method: 'DELETE'});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  if (result.error && !missing) return <Problem error={result.error}/>;
  if (!result.data && !missing) return <Loading/>;
  return <section className="card card-body">
    <h2>Database</h2>
    {message ? <p role="alert">{message}</p> : null}
    {missing ? <p>{slug} has no database.</p> : result.data ? <dl className="details"><div><dt>Engine</dt><dd>{result.data.engine}</dd></div><div><dt>Host</dt><dd>{result.data.host}</dd></div><div><dt>Database</dt><dd>{result.data.db_name}</dd></div><div><dt>User</dt><dd>{result.data.db_user}</dd></div></dl> : null}
    {revealed ? <section aria-label="Database connection URL"><p>The connection URL was returned by an audited reveal.</p><pre className="codebox">{revealed}</pre></section> : null}
    {canManage && missing ? <button type="button" disabled={lock.pending} onClick={() => { void create(); }}>Create database</button> : null}
    {canManage && result.data ? <div className="form-actions"><button type="button" disabled={lock.pending} onClick={() => { void reveal(); }}>Show connection URL</button><button type="button" onClick={() => setConfirming(true)}>Destroy database</button></div> : null}
    {confirming ? <ConfirmDialog title={'Destroy the database for ' + slug} confirmLabel={'Destroy database'} pending={lock.pending} disabled={typed !== slug} message={message} onConfirm={() => { void destroy(); }} onCancel={() => { if (!lock.pending) setConfirming(false); }}>
      <p>Type {slug} to destroy its database.</p>
      <label htmlFor="destroy-database">Project slug</label>
      <input id="destroy-database" value={typed} autoComplete="off" onChange={event => setTyped(event.target.value)}/>
    </ConfirmDialog> : null}
  </section>;
}

function GitHubPanel({project, enabled}: {project: Project; enabled: boolean}) {
  const [repo, setRepo] = useState('');
  const [message, setMessage] = useState('');
  const [confirming, setConfirming] = useState(false);
  const lock = useLock();
  const canManage = roleAtLeast(project.role, 'maintainer');
  async function connect(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(project.slug) + '/github', {method: 'PUT', body: {repo: repo.trim()}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  async function disconnect() {
    if (!lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(project.slug) + '/github', {method: 'DELETE'});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  if (!enabled) return <section className="card card-body"><h2>GitHub</h2><p>This installation has no GitHub App configured.</p></section>;
  return <section className="card card-body">
    <h2>GitHub</h2>
    {message ? <p role="alert">{message}</p> : null}
    {project.github_repo ? <p>Connected repository: {project.github_repo}</p> : <p>This project has no GitHub repository connected.</p>}
    {canManage && !project.github_repo ? <form aria-label="Connect GitHub" className="form" onSubmit={event => { void connect(event); }}>
      <label htmlFor="github-repo">Repository</label>
      <input id="github-repo" value={repo} autoComplete="off" required placeholder="owner/name" onChange={event => setRepo(event.target.value)}/>
      <div className="form-actions"><button type="submit" disabled={lock.pending}>{lock.pending ? 'Connecting…' : 'Connect GitHub'}</button></div>
    </form> : null}
    {canManage && project.github_repo ? <button type="button" onClick={() => setConfirming(true)}>Disconnect GitHub</button> : null}
    {confirming ? <ConfirmDialog title={'Disconnect ' + project.github_repo + ' from ' + project.slug} confirmLabel="Disconnect GitHub" pending={lock.pending} message={message} onConfirm={() => { void disconnect(); }} onCancel={() => { if (!lock.pending) setConfirming(false); }}>
      <p>Disconnect {project.github_repo} from {project.slug}.</p>
    </ConfirmDialog> : null}
  </section>;
}

function JobsPanel({slug, role, canRun}: {slug: string; role?: string; canRun: boolean}) {
  const result = useResource<JobsInfo>('/api/projects/' + encodeURIComponent(slug) + '/jobs');
  const [pending, setPending] = useState('');
  const [message, setMessage] = useState('');
  const held = useRef(false);
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || !Array.isArray(result.data.jobs)) return null;
  const jobs = result.data.jobs;
  async function run(name: string) {
    if (held.current) return;
    held.current = true;
    setPending(name); setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(slug) + '/jobs/' + encodeURIComponent(name) + '/run', {method: 'POST', body: {}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      held.current = false;
      setPending('');
    }
  }
  return <section className="card card-body">
    <h2>Jobs</h2>
    {message ? <p role="alert">{message}</p> : null}
    {jobs.length === 0 ? <p>No jobs.</p> : <ul>{jobs.map(job => <li key={job.name}>{job.name}{canRun && roleAtLeast(role, 'developer') ? <button type="button" disabled={pending !== ''} onClick={() => { void run(job.name); }}>Run job {job.name}</button> : null}</li>)}</ul>}
    {canRun ? null : <p>This installation does not run jobs.</p>}
  </section>;
}
