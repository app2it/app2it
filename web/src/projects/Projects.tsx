import {useEffect, useRef, useState, type FormEvent, type ReactNode} from 'react';
import type {AdminProject, Allowance, Deployment, LogHistory, Organization, Project, ProjectActivity} from '../api/types';
import {APIError, request} from '../api/client';
import {navigation} from '../shared/navigation';
import {Loading, Problem, useResource} from '../shared/Resource';
import {Icon} from '../shared/Icon';
import {AppSignIn} from './AppSignIn';
import {ProtectionBadge} from './ProtectionBadge';
import {TransferDialog} from '../admin/Admin';
import {localTimes, runtimeLine} from '../shared/logtime';
import {activitySubject, activityTitle, ago, createdLabel, deploymentTarget, duration, loadedCapabilities, roleAtLeast, shortCommit, statusLabel, statusTone} from './format';
import {AccessGrants, DatabasePanel, DeployForm, EnvironmentSection, GitHubPanel, Previews, ReleaseActions, SettingsForm} from './Operations';
import {JobsPanel} from './Jobs';
import {RoutedUsage} from './Usage';
import {DeploymentChecks} from './Checks';
import {LiveCheckNotice, LiveCheckSummary, useLiveCheck} from './LiveCheck';
import {useSession} from '../auth/session';
import {projectHref, projectTabs, type ProjectTab} from './tabs';

export {navigation};
export {deploymentTarget, loadedCapabilities, roleAtLeast, shortCommit};

function CreateProject({organizations, organization, onClose}: {organizations: Organization[]; organization: string; onClose: () => void}) {
  const [name, setName] = useState('');
  const [slug, setSlug] = useState('');
  const [rootDir, setRootDir] = useState('');
  const [orgSlug, setOrgSlug] = useState('');
  const [pending, setPending] = useState(false);
  const [message, setMessage] = useState('');
  const nameField = useRef<HTMLInputElement>(null);
  const selected = organizations.find(item => item.id === organization);
  useEffect(() => { nameField.current?.focus(); }, []);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const org = selected?.slug ?? orgSlug;
    if (name.trim() === '') { setMessage('Project name is required.'); return; }
    if (!org) { setMessage('Choose an organization.'); return; }
    setPending(true); setMessage('');
    const body: Record<string, string> = {name: name.trim(), org};
    if (slug.trim()) body.slug = slug.trim();
    if (rootDir.trim()) body.root_dir = rootDir.trim();
    try {
      const created = await request<Project>('/api/projects', {method: 'POST', body});
      navigation.assign(projectHref(created.slug));
    } catch (error) {
      setMessage(error instanceof APIError ? error.message : 'The request did not finish. Check the project list before trying again.');
      setPending(false);
    }
  }
  return <form aria-labelledby="create-project-title" onSubmit={event => { void submit(event); }} className="card card-body form">
    <h2 id="create-project-title">Create a project</h2>
    <p>Source stays in Git. After the project exists, push it with the CLI. This page does not upload your files.</p>
    {message ? <p role="alert">{message}</p> : null}
    <label htmlFor="project-name">Project name</label>
    <input id="project-name" ref={nameField} value={name} required autoComplete="off" onChange={event => setName(event.target.value)}/>
    <label htmlFor="project-slug">Project slug</label>
    <input id="project-slug" value={slug} autoComplete="off" spellCheck={false} aria-describedby="project-slug-hint" onChange={event => setSlug(event.target.value)}/>
    <p id="project-slug-hint">Leave blank to derive a slug from the name. Use lowercase letters, digits, and dashes.</p>
    {selected ? <p>Organization: {selected.name}</p> : <><label htmlFor="project-org">Project organization</label><select id="project-org" required value={orgSlug} onChange={event => setOrgSlug(event.target.value)}><option value="">Choose an organization</option>{organizations.map(item => <option key={item.id} value={item.slug}>{item.name}</option>)}</select></>}
    <label htmlFor="project-root">Root directory</label>
    <input id="project-root" value={rootDir} autoComplete="off" spellCheck={false} aria-describedby="project-root-hint" onChange={event => setRootDir(event.target.value)}/>
    <p id="project-root-hint">Leave blank to build the repository root.</p>
    <div className="form-actions"><button type="submit" className="button primary" disabled={pending}>{pending ? 'Creating project…' : 'Create project'}</button><button type="button" onClick={onClose} disabled={pending}>Cancel</button></div>
  </form>;
}

export function Stat({label, value, note, text}: {label: string; value: ReactNode; note?: ReactNode; text?: boolean}) {
  return <div className="stat"><div className="stat-label">{label}</div><div className={text ? 'stat-value text' : 'stat-value'}>{value}</div>{note ? <small>{note}</small> : null}</div>;
}

function limitText(n: number) { return n === -1 ? 'unlimited' : String(n); }

function StatusBadge({status}: {status?: string}) {
  return <span className={'badge ' + statusTone(status)}><span className="dot" aria-hidden="true"/>{statusLabel(status)}</span>;
}

function ProjectStats({projects, organization, userID}: {projects: AdminProject[]; organization?: Organization; userID?: string}) {
  const owned = projects.filter(project => project.role === 'owner' && (!userID || project.owner_id === userID)).length;
  const live = projects.filter(project => project.live_url).length;
  return <div className="stats">
    <Stat label="Accessible projects" value={projects.length} note={owned + ' owned by you · ' + (projects.length - owned) + ' shared'}/>
    {organization ? <AllowanceStats organization={organization}/> : <>
      <Stat label="Your ownership allowance" value="—" note="Select an organization"/>
      <Stat label="Organization builds" value="—" note="Select an organization"/>
    </>}
    <Stat label="Projects live" value={live} note={(projects.length - live) + ' not live yet'}/>
  </div>;
}

function AllowanceStats({organization}: {organization: Organization}) {
  const {data} = useResource<Allowance>('/api/orgs/' + encodeURIComponent(organization.slug) + '/allowance');
  const allowed = data && typeof data.owned_limit === 'number' ? data : undefined;
  return <>
    <Stat label="Your ownership allowance" value={allowed ? allowed.owned + ' / ' + limitText(allowed.owned_limit) : '—'} note={'Within ' + organization.name + ' only'}/>
    <Stat label="Organization builds" value={allowed ? allowed.builds + ' / ' + limitText(allowed.builds_limit) : '—'} note="Running now"/>
  </>;
}

export function Projects({organization, organizations = [], admin = false, userID}: {organization: string; organizations?: Organization[]; admin?: boolean; userID?: string}) {
  const [search, setSearch] = useState('');
  const [creating, setCreating] = useState(false);
  const [transfer, setTransfer] = useState<AdminProject | null>(null);
  const createButton = useRef<HTMLButtonElement>(null);
  const wasCreating = useRef(false);
  const {data, error} = useResource<AdminProject[]>(admin ? '/api/admin/projects' : '/api/projects');
  const canCreate = !admin && organizations.length > 0;
  useEffect(() => { if (wasCreating.current && !creating) createButton.current?.focus(); wasCreating.current = creating; }, [creating]);
  if (error) return <Problem error={error}/>;
  if (!data) return <Loading/>;
  const authorized = organization ? data.filter(project => project.org_id === organization) : data;
  const query = search.trim().toLocaleLowerCase();
  const projects = authorized.filter(project => (project.name + ' ' + project.slug).toLocaleLowerCase().includes(query));
  const selected = organizations.find(item => item.id === organization);
  return <>
    <div className="pagehead"><div><div className="eyebrow">{admin ? 'Platform administration' : (selected?.name ?? 'All organizations') + ' / Workspace'}</div><h1>{admin ? 'All projects' : 'Projects'}</h1><p>{admin ? 'Every project on this installation, with its owner.' : 'Your applications and deployment configuration.'}</p></div>{canCreate ? <button type="button" className="button primary" ref={createButton} hidden={creating} onClick={() => setCreating(true)}><Icon name="plus"/>Create project</button> : null}</div>
    {!admin ? <ProjectStats projects={authorized} organization={selected} userID={userID}/> : null}
    {creating ? <CreateProject organizations={organizations} organization={organization} onClose={() => setCreating(false)}/> : null}
    <div className="toolbar"><label htmlFor="project-search">Search projects</label><input id="project-search" type="search" value={search} onChange={event => setSearch(event.target.value)} placeholder="Name or slug"/></div>
    {projects.length === 0 ? <section className="card empty"><h2>{query ? 'No matching projects' : 'No projects yet'}</h2>{query ? <p>Try another name or slug.</p> : <><p>{canCreate ? 'Create a project, then push your code with the CLI.' : 'Create a project from your local application using the app2it CLI.'}</p><pre className="codebox">app2it init<br/>git push app2it main</pre></>}</section> : <section className="card"><div className="card-head"><h2>Projects</h2></div><div className="table-wrap"><table><caption className="sr-only">Projects</caption><thead><tr><th scope="col">Project</th><th scope="col">Source</th><th scope="col">Status</th><th scope="col">Latest deployment</th><th scope="col">{admin ? 'Owner' : 'Your role'}</th>{admin ? <th scope="col">Transfer</th> : null}</tr></thead><tbody>{projects.map(project => <tr key={project.id}>
      <td><a className="table-link" href={projectHref(project.slug)}>{project.name}</a><small>{project.slug} · <ProtectionBadge protected={project.app_protected}/></small></td>
      <td>{project.github_repo ? 'GitHub · ' : 'Git · '}{project.default_branch}</td>
      <td><StatusBadge status={project.latest?.status}/></td>
      <td>{project.latest ? <>{shortCommit(project.latest.commit_sha)} · <time dateTime={project.latest.created_at}>{ago(project.latest.created_at)}</time></> : '—'}</td>
      <td>{admin ? project.owner_email || '—' : project.role || 'Platform admin'}</td>
      {admin ? <td><button type="button" onClick={() => setTransfer(project)}>Transfer {project.name}</button></td> : null}
    </tr>)}</tbody></table></div></section>}
    {transfer ? <TransferDialog slug={transfer.slug} name={transfer.name} onClose={() => setTransfer(null)}/> : null}
  </>;
}

export function Deployments({slug, data, error, limit}: {slug: string; data?: Deployment[]; error?: Error; limit?: number}) {
  if (error) return <Problem error={error}/>;
  if (!data) return <Loading/>;
  if (data.length === 0) return <section className="card empty"><h2>No deployments yet</h2><p>A push to the default branch, or a deployment from this page, appears here.</p></section>;
  const rows = limit ? data.slice(0, limit) : data;
  return <section className="card"><div className="card-head"><h2>{limit ? 'Recent deployments' : 'Deployments'}</h2>{limit && data.length > limit ? <a href={projectHref(slug, 'deployments')}>View all <Icon name="arrow"/></a> : null}</div><div className="table-wrap"><table><caption className="sr-only">Deployments</caption><thead><tr><th scope="col">Status</th><th scope="col">Commit</th><th scope="col">Branch</th><th scope="col">Trigger</th><th scope="col">Traffic</th><th scope="col">Created</th></tr></thead><tbody>{rows.map(deployment => <tr key={deployment.id}><td><span className={deployment.status === 'READY' ? 'badge good' : 'badge'}>{deployment.status}</span>{deployment.error_message ? <small>{deployment.error_message}</small> : null}{deployment.wait_reason ? <small>{deployment.wait_reason}</small> : null}</td><td><a className="table-link" href={'/console/projects/' + encodeURIComponent(slug) + '/deployments/' + encodeURIComponent(deployment.id)}>{shortCommit(deployment.commit_sha)}</a></td><td>{deployment.branch || '—'}</td><td>{deployment.trigger}{startedBy(deployment) ? <small>{startedBy(deployment)}</small> : null}</td><td>{deploymentTarget(deployment.target)}</td><td><time dateTime={deployment.created_at}>{createdLabel(deployment.created_at)}</time></td></tr>)}</tbody></table></div></section>;
}

// startedBy names who started a deployment: their email address, or the ID for
// a push from GitHub.
function startedBy(d: Deployment): string { return d.triggered_by_email || d.triggered_by || ''; }

function RuntimeLogs({path}: {path: string}) {
  const {data, error} = useResource<LogHistory>(path);
  return <section className="card"><div className="card-head"><h2>Runtime logs</h2></div><div className="card-body">{error ? <Problem error={error}/> : !data ? <Loading/> : data.events.length === 0 ? <p>No runtime log lines.</p> : <pre className="codebox">{data.events.map(event => runtimeLine(event.time, event.message)).join('\n')}</pre>}{data?.next_token ? <p>More lines are available on the next page.</p> : null}</div></section>;
}

// ProjectHeader is the shared head of every project page: name, live state,
// actions and the section tabs (approved mockup).
function ProjectHeader({project, tab}: {project: Project; tab: ProjectTab}) {
  const builder = roleAtLeast(project.role, 'builder');
  return <>
    <header className="pagehead">
      <div><div className="eyebrow">{project.slug} / {project.role || 'Platform admin'}</div><h1>{project.name}</h1><p>{project.slug}</p></div>
      <div className="actions">
        <ProtectionBadge protected={project.app_protected}/>
        {project.live_url ? <span className="badge good"><span className="dot" aria-hidden="true"/>Live</span> : <span className="badge"><span className="dot" aria-hidden="true"/>Not live</span>}
        {project.live_url ? <a className="button" href={project.live_url} target="_blank" rel="noreferrer">Visit app <span aria-hidden="true">↗</span><span className="sr-only"> (opens in a new tab)</span></a> : null}
        {builder && tab !== 'deployments' ? <a className="button primary" href={projectHref(project.slug, 'deployments') + '#deploy'}>Deploy</a> : null}
      </div>
    </header>
    <nav className="tabs" aria-label="Project sections">{projectTabs.map(item => <a key={item.id} href={projectHref(project.slug, item.id)} aria-current={item.id === tab ? 'page' : undefined} className={item.id === tab ? 'selected' : ''}>{item.label}</a>)}</nav>
  </>;
}

function OtherOrganization({what}: {what: string}) {
  return <section className="card card-body"><h1>Project belongs to another organization</h1><p>Select its organization to view this {what}.</p></section>;
}

// AccessCards loads the organization list once for both access cards. An
// owner outside the project's organization cannot list its teams, so both
// cards then grant without teams.
function AccessCards({slug, orgID, onChange}: {slug: string; orgID: string; onChange: (protectedNow: boolean) => void}) {
  const orgs = useResource<{id: string; slug: string}[]>('/api/orgs');
  const org = Array.isArray(orgs.data) ? orgs.data.find(item => item.id === orgID) : undefined;
  return <>
    <AccessGrants slug={slug} orgSlug={org?.slug}/>
    {orgs.error ? <Problem error={orgs.error}/> : !Array.isArray(orgs.data) ? <Loading/> : <AppSignIn key={slug} slug={slug} orgSlug={org?.slug} onChange={onChange}/>}
  </>;
}

export function ProjectPage({slug, tab, organization}: {slug: string; tab: ProjectTab; organization: string}) {
  const base = '/api/projects/' + encodeURIComponent(slug);
  const project = useResource<Project>(base);
  const deployments = useResource<Deployment[]>(base + '/deployments');
  const capabilities = useResource<unknown>('/api/capabilities');
  // App sign-in changes protection after the project loaded; keep the header in step.
  const [protection, setProtection] = useState<{slug: string; protected: boolean}>();
  if (project.error) return <Problem error={project.error}/>;
  if (!project.data) return <Loading/>;
  const current = protection?.slug === project.data.slug ? {...project.data, app_protected: protection.protected} : project.data;
  if (organization && current.org_id !== organization) return <OtherOrganization what="project"/>;
  const caps = loadedCapabilities(capabilities.data);
  const role = current.role;
  let body: ReactNode;
  switch (tab) {
    case 'overview': body = <Overview project={current} deployments={deployments.data} error={deployments.error}/>; break;
    case 'deployments': body = <>
      {roleAtLeast(role, 'builder') ? <div id="deploy"><DeployForm slug={current.slug}/></div> : null}
      {roleAtLeast(role, 'builder') ? <section className="card card-body" aria-labelledby="release-title"><h2 id="release-title">Release</h2><p>Promote a no-traffic release to live, or roll back to an earlier live release.</p><ReleaseActions slug={current.slug} deployments={deployments.data}/></section> : null}
      <Deployments slug={slug} data={deployments.data} error={deployments.error}/>
    </>; break;
    case 'logs': body = <LatestLogs slug={slug} deployments={deployments.data} error={deployments.error}/>; break;
    case 'usage': body = <RoutedUsage slug={current.slug}/>; break;
    case 'previews': body = caps ? <Previews slug={current.slug} canLink={caps.preview_links && roleAtLeast(role, 'viewer')}/> : <Loading/>; break;
    case 'environment': body = <EnvironmentSection slug={slug} role={role}/>; break;
    case 'database': body = caps ? <DatabasePanel slug={current.slug} role={role} enabled={caps.databases}/> : <Loading/>; break;
    case 'jobs': body = caps ? <JobsPanel slug={current.slug} role={role} canRun={caps.jobs}/> : <Loading/>; break;
    case 'access': body = roleAtLeast(role, 'owner') ? <>
      <AccessCards slug={current.slug} orgID={current.org_id} onChange={protectedNow => setProtection({slug: current.slug, protected: protectedNow})}/>
    </> : <section className="card card-body"><h2>Access</h2><p>This app is {current.app_protected ? 'protected: visitors must sign in with app2it' : 'public'}. Only project owners, organization owners and platform admins manage access.</p></section>; break;
    case 'settings': body = <>
      {roleAtLeast(role, 'maintainer') ? <SettingsForm project={current}/> : <section className="card card-body"><h2>Settings</h2><p>Maintainers and owners change project settings.</p></section>}
      {caps ? <GitHubPanel project={current} enabled={caps.github}/> : null}
    </>; break;
  }
  return <><ProjectHeader project={current} tab={tab}/>{body}</>;
}

function Overview({project, deployments, error}: {project: Project; deployments?: Deployment[]; error?: Error}) {
  const latest = deployments?.[0];
  const built = deployments?.find(d => d.started_at && d.completed_at && d.status !== 'FAILED');
  const timed = deployments?.find(d => d.cold_response_ms);
  const live = useLiveCheck(project.slug);
  return <>
    <LiveCheckNotice check={live.data}/>
    <div className="stats">
      <Stat label="Latest deployment" value={latest ? shortCommit(latest.commit_sha) : '—'} note={latest ? (latest.branch || 'manual') + ' · ' + ago(latest.created_at) : 'Nothing deployed yet'}/>
      <Stat label="Build duration" value={duration(built?.started_at, built?.completed_at) || '—'} note="Latest successful deployment"/>
      <Stat label="Cold / warm response" value={timed?.cold_response_ms ? timed.cold_response_ms + (timed.warm_response_ms ? ' / ' + timed.warm_response_ms : '') + ' ms' : '—'} note="First requests to the latest release"/>
      <Stat label="Status" text value={statusLabel(latest?.status)} note={latest ? deploymentTarget(latest.target) : 'No deployments'}/>
    </div>
    <div className="grid"><section className="card"><div className="card-head"><h2>Production</h2><a href={projectHref(project.slug, 'settings')}>Project settings <Icon name="arrow"/></a></div><dl className="card-body details">
      <div><dt>Live URL</dt><dd>{project.live_url ? <a href={project.live_url} target="_blank" rel="noreferrer">{project.live_url.replace(/^https:\/\//, '')}</a> : 'Not live yet'}</dd></div>
      <div><dt>Source</dt><dd>{project.github_repo ? project.github_repo + ' · ' : ''}{project.default_branch}</dd></div>
      <div><dt>Deployment mode</dt><dd>{project.manual_deploy ? 'Automatic deploys are paused.' : 'Automatic'}{project.verify_first ? ' · Verify first' : ''}</dd></div>
      <div><dt>Database</dt><dd>{project.database_enabled ? 'Enabled' : 'Not enabled'}</dd></div>
      {project.live_url && live.data?.status !== 'off' ? <div><dt>Packages</dt><dd><LiveCheckSummary check={live.data} error={live.error}/></dd></div> : null}
    </dl></section><RecentActivity slug={project.slug}/></div>
    <Deployments slug={project.slug} data={deployments} error={error} limit={5}/>
    <section className="card card-body"><h2>Deploy with Git</h2><p>From your local application, authenticate with the CLI and push your default branch.</p><pre className="codebox">app2it login<br/>git remote add app2it {project.git_url}<br/>git push app2it {project.default_branch}</pre></section>
  </>;
}

// RecentActivity lists the project's latest audited actions (deploys,
// settings, access, credentials), newest first.
function RecentActivity({slug}: {slug: string}) {
  const {data, error} = useResource<ProjectActivity[]>('/api/projects/' + encodeURIComponent(slug) + '/activity');
  return <section className="card" aria-labelledby="activity-title"><div className="card-head"><h2 id="activity-title">Recent activity</h2></div><div className="card-body">
    {error ? <Problem error={error}/> : !Array.isArray(data) ? <Loading/> : data.length === 0 ? <p>No activity yet.</p> : <ol className="activity-list">{data.map((item, i) => {
      const subject = activitySubject(item.detail);
      return <li key={i} className="activity"><span className="activity-mark" aria-hidden="true"><Icon name="check"/></span><div><strong>{activityTitle(item.action)}</strong><p>{subject ? subject + ' · ' : ''}{item.actor} · <time dateTime={item.time} title={createdLabel(item.time)}>{ago(item.time)}</time></p></div></li>;
    })}</ol>}
  </div></section>;
}

function LatestLogs({slug, deployments, error}: {slug: string; deployments?: Deployment[]; error?: Error}) {
  if (error) return <Problem error={error}/>;
  if (!deployments) return <Loading/>;
  const latest = deployments[0];
  if (!latest) return <section className="card empty"><h2>No logs yet</h2><p>Build and runtime logs appear after the first deployment.</p></section>;
  return <LogsFor slug={slug} id={latest.id}/>;
}

function LogsFor({slug, id}: {slug: string; id: string}) {
  const base = '/api/projects/' + encodeURIComponent(slug) + '/deployments/' + encodeURIComponent(id);
  const deployment = useResource<Deployment>(base);
  if (deployment.error) return <Problem error={deployment.error}/>;
  if (!deployment.data) return <Loading/>;
  const item = deployment.data;
  return <>
    <p>Latest deployment <a href={base.replace('/api/', '/console/')}>{shortCommit(item.commit_sha)}</a> · <StatusBadge status={item.status}/></p>
    <section className="card"><div className="card-head"><h2>Build log</h2></div><div className="card-body">{item.build_log ? <pre className="codebox">{localTimes(item.build_log)}</pre> : <p>This deployment has no build log.</p>}</div></section>
    <RuntimeLogs path={base + '/logs/history'}/>
  </>;
}

export function DeploymentDetail({slug, id, organization}: {slug: string; id: string; organization: string}) {
  const base = '/api/projects/' + encodeURIComponent(slug);
  const project = useResource<Project>(base);
  const deployment = useResource<Deployment>(base + '/deployments/' + encodeURIComponent(id));
  const {state} = useSession();
  const isAdmin = state.kind === 'ready' && state.session.user.is_admin;
  if (project.error) return <Problem error={project.error}/>;
  if (deployment.error) return <Problem error={deployment.error}/>;
  if (!project.data || !deployment.data) return <Loading/>;
  const current = project.data;
  const item = deployment.data;
  if (organization && current.org_id !== organization) return <OtherOrganization what="deployment"/>;
  return <>
    <ProjectHeader project={current} tab="deployments"/>
    <div className="pagehead"><div><h2>Deployment {shortCommit(item.commit_sha)}</h2><p><span className={item.status === 'READY' ? 'badge good' : 'badge'}>{item.status}</span> {item.trigger}{startedBy(item) ? ' by ' + startedBy(item) : ''} · {deploymentTarget(item.target)}{item.wait_reason ? ' · ' + item.wait_reason : ''}</p></div></div>
    {item.error_message ? <section className="card card-body" role="alert"><h2>Failure</h2><p>{item.error_message}</p></section> : null}
    <DeploymentChecks slug={slug} deployment={item} isAdmin={isAdmin}/>
    <section className="card"><div className="card-head"><h2>Build log</h2></div><div className="card-body">{item.build_log ? <pre className="codebox">{localTimes(item.build_log)}</pre> : <p>This deployment has no build log.</p>}</div></section>
    <RuntimeLogs path={base + '/deployments/' + encodeURIComponent(id) + '/logs/history'}/>
  </>;
}
