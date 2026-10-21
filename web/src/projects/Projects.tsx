import {useEffect, useRef, useState, type FormEvent} from 'react';
import type {AdminProject, Deployment, LogHistory, Organization, Project} from '../api/types';
import {APIError, request} from '../api/client';
import {navigation} from '../shared/navigation';
import {Loading, Problem, useResource} from '../shared/Resource';
import {TransferDialog} from '../admin/Admin';
import {createdLabel, deploymentTarget, loadedCapabilities, roleAtLeast, shortCommit} from './format';
import {AccessGrants, DeployForm, EnvironmentSection, InstallationSections, ReleaseActions, SettingsForm} from './Operations';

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
      navigation.assign('/console/projects/' + encodeURIComponent(created.slug));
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
    <input id="project-slug" value={slug} autoComplete="off" aria-describedby="project-slug-hint" onChange={event => setSlug(event.target.value)}/>
    <p id="project-slug-hint">Leave blank to derive a slug from the name. Use lowercase letters, digits, and dashes.</p>
    {selected ? <p>Organization: {selected.name}</p> : <><label htmlFor="project-org">Project organization</label><select id="project-org" required value={orgSlug} onChange={event => setOrgSlug(event.target.value)}><option value="">Choose an organization</option>{organizations.map(item => <option key={item.id} value={item.slug}>{item.name}</option>)}</select></>}
    <label htmlFor="project-root">Root directory</label>
    <input id="project-root" value={rootDir} autoComplete="off" aria-describedby="project-root-hint" onChange={event => setRootDir(event.target.value)}/>
    <p id="project-root-hint">Leave blank to build the repository root.</p>
    <div className="form-actions"><button type="submit" className="button primary" disabled={pending}>{pending ? 'Creating project…' : 'Create project'}</button><button type="button" onClick={onClose} disabled={pending}>Cancel</button></div>
  </form>;
}

export function Projects({organization, organizations = [], admin = false}: {organization: string; organizations?: Organization[]; admin?: boolean}) {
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
  return <>
    <div className="pagehead"><div><h1>{admin ? 'All projects' : 'Projects'}</h1><p>{admin ? 'Platform project inventory.' : 'Your applications and deployment configuration.'}</p></div>{canCreate ? <button type="button" className="button primary" ref={createButton} hidden={creating} onClick={() => setCreating(true)}>Create project</button> : null}</div>
    {creating ? <CreateProject organizations={organizations} organization={organization} onClose={() => setCreating(false)}/> : null}
    <div className="toolbar"><label htmlFor="project-search">Search projects</label><input id="project-search" type="search" value={search} onChange={event => setSearch(event.target.value)} placeholder="Name or slug"/></div>
    {projects.length === 0 ? <section className="card empty"><h2>{query ? 'No matching projects' : 'No projects yet'}</h2>{query ? <p>Try another name or slug.</p> : <><p>{canCreate ? 'Create a project, then push your code with the CLI.' : 'Create a project from your local application using the appit CLI.'}</p><pre className="codebox">appit init<br/>git push appit main</pre></>}</section> : <section className="card"><div className="table-wrap"><table><caption className="sr-only">Projects</caption><thead><tr><th scope="col">Project</th><th scope="col">Branch</th><th scope="col">Your role</th><th scope="col">Database</th>{admin ? <th scope="col">Owner</th> : null}{admin ? <th scope="col">Transfer</th> : null}</tr></thead><tbody>{projects.map(project => <tr key={project.id}><td><a className="table-link" href={'/console/projects/' + encodeURIComponent(project.slug)}>{project.name}</a><small>{project.slug}</small></td><td>{project.default_branch}</td><td>{project.role || 'Platform admin'}</td><td>{project.database_enabled ? 'Enabled' : 'Not enabled'}</td>{admin ? <td>{project.owner_email || '—'}</td> : null}{admin ? <td><button type="button" onClick={() => setTransfer(project)}>Transfer {project.name}</button></td> : null}</tr>)}</tbody></table></div></section>}
    {transfer ? <TransferDialog slug={transfer.slug} name={transfer.name} onClose={() => setTransfer(null)}/> : null}
  </>;
}

export function Deployments({slug, data, error}: {slug: string; data?: Deployment[]; error?: Error}) {
  if (error) return <Problem error={error}/>;
  if (!data) return <Loading/>;
  if (data.length === 0) return <section className="card empty"><h2>No deployments yet</h2><p>A push to the default branch, or a deployment from this page, appears here.</p></section>;
  return <section className="card"><div className="card-head"><h2>Deployments</h2></div><div className="table-wrap"><table><caption className="sr-only">Deployments</caption><thead><tr><th scope="col">Status</th><th scope="col">Commit</th><th scope="col">Branch</th><th scope="col">Trigger</th><th scope="col">Traffic</th><th scope="col">Created</th></tr></thead><tbody>{data.map(deployment => <tr key={deployment.id}><td><span className={deployment.status === 'READY' ? 'badge good' : 'badge'}>{deployment.status}</span>{deployment.error_message ? <small>{deployment.error_message}</small> : null}{deployment.wait_reason ? <small>{deployment.wait_reason}</small> : null}</td><td><a className="table-link" href={'/console/projects/' + encodeURIComponent(slug) + '/deployments/' + encodeURIComponent(deployment.id)}>{shortCommit(deployment.commit_sha)}</a></td><td>{deployment.branch || '—'}</td><td>{deployment.trigger}</td><td>{deploymentTarget(deployment.target)}</td><td><time dateTime={deployment.created_at}>{createdLabel(deployment.created_at)}</time></td></tr>)}</tbody></table></div></section>;
}

function RuntimeLogs({path}: {path: string}) {
  const {data, error} = useResource<LogHistory>(path);
  return <section className="card"><div className="card-head"><h2>Runtime logs</h2></div><div className="card-body">{error ? <Problem error={error}/> : !data ? <Loading/> : data.events.length === 0 ? <p>No runtime log lines.</p> : <pre className="codebox">{data.events.map(event => event.message).join('\n')}</pre>}{data?.next_token ? <p>More lines are available on the next page.</p> : null}</div></section>;
}

export function ProjectOverview({slug, organization}: {slug: string; organization: string}) {
  const base = '/api/projects/' + encodeURIComponent(slug);
  const project = useResource<Project>(base);
  const deployments = useResource<Deployment[]>(base + '/deployments');
  const capabilities = useResource<unknown>('/api/capabilities');
  if (project.error) return <Problem error={project.error}/>;
  if (!project.data) return <Loading/>;
  const current = project.data;
  if (organization && current.org_id !== organization) return <section className="card card-body"><h1>Project belongs to another organization</h1><p>Select its organization to view this project.</p></section>;
  const developer = roleAtLeast(current.role, 'developer');
  const maintainer = roleAtLeast(current.role, 'maintainer');
  const owner = roleAtLeast(current.role, 'owner');
  return <>
    <a href="/console/">Projects</a>
    <div className="pagehead"><div><h1>{current.name}</h1><p>{current.slug} <span className="badge blue">{current.role || 'Platform admin'}</span></p></div></div>
    <section className="card"><div className="card-head"><h2>Overview</h2></div><dl className="card-body details"><div><dt>Default branch</dt><dd>{current.default_branch}</dd></div><div><dt>Database</dt><dd>{current.database_enabled ? 'Enabled' : 'Not enabled'}</dd></div>{current.manual_deploy ? <div><dt>Automatic deploys</dt><dd>Automatic deploys are paused.</dd></div> : null}</dl></section>
    {developer ? <DeployForm slug={current.slug}/> : null}
    {developer ? <ReleaseActions slug={current.slug} deployments={deployments.data}/> : null}
    <Deployments slug={slug} data={deployments.data} error={deployments.error}/>
    <EnvironmentSection slug={slug} role={current.role}/>
    {maintainer ? <SettingsForm project={current}/> : null}
    {owner ? <AccessGrants slug={current.slug} orgID={current.org_id}/> : null}
    <InstallationSections project={current} capabilities={loadedCapabilities(capabilities.data)}/>
    <section className="card card-body"><h2>Deploy with Git</h2><p>From your local application, authenticate with the CLI and push your default branch.</p><pre className="codebox">appit login<br/>git remote add appit {current.git_url}<br/>git push appit {current.default_branch}</pre></section>
  </>;
}

export function DeploymentDetail({slug, id, organization}: {slug: string; id: string; organization: string}) {
  const base = '/api/projects/' + encodeURIComponent(slug);
  const project = useResource<Project>(base);
  const deployment = useResource<Deployment>(base + '/deployments/' + encodeURIComponent(id));
  if (project.error) return <Problem error={project.error}/>;
  if (deployment.error) return <Problem error={deployment.error}/>;
  if (!project.data || !deployment.data) return <Loading/>;
  const current = project.data;
  const item = deployment.data;
  if (organization && current.org_id !== organization) return <section className="card card-body"><h1>Project belongs to another organization</h1><p>Select its organization to view this deployment.</p></section>;
  return <>
    <a href={'/console/projects/' + encodeURIComponent(slug)}>{current.name}</a>
    <div className="pagehead"><div><h1>{shortCommit(item.commit_sha)}</h1><p><span className={item.status === 'READY' ? 'badge good' : 'badge'}>{item.status}</span> {item.trigger} · {deploymentTarget(item.target)}</p></div></div>
    {item.error_message ? <section className="card card-body" role="alert"><h2>Failure</h2><p>{item.error_message}</p></section> : null}
    <section className="card"><div className="card-head"><h2>Build log</h2></div><div className="card-body">{item.build_log ? <pre className="codebox">{item.build_log}</pre> : <p>This deployment has no build log.</p>}</div></section>
    <RuntimeLogs path={base + '/deployments/' + encodeURIComponent(id) + '/logs/history'}/>
  </>;
}
