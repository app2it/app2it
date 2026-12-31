import {useEffect, useRef, useState, type FormEvent} from 'react';
import type {Capabilities, Deployment, Organization, Project, PublishResponse} from '../api/types';
import {request} from '../api/client';
import {navigation, reloadPage} from '../shared/navigation';
import {Loading, Problem} from '../shared/Resource';
import {failure, useLock} from '../shared/operations';
import {ConfirmDialog} from './Operations';
import {ago, createdLabel, roleAtLeast} from './format';
import {projectHref} from './tabs';

// A page is a project of kind "page": one HTML file, published here or with
// "app2it publish". It has versions instead of builds, and nothing that runs.

export const maxPageBytes = 10_000_000;

// pageName is the name a file suggests, as the CLI derives it.
export function pageName(file: string) {
  return file.replace(/\.[^.]*$/, '').toLowerCase().replace(/[^a-z0-9]+/g, '-').slice(0, 60).replace(/^-+|-+$/g, '');
}

function sizeProblem(file: File) {
  return file.size > maxPageBytes ? file.name + ' is ' + (file.size / 1e6).toFixed(2) + ' MB. A page can be up to 10 MB.' : '';
}

function publish(name: string, file: File, query: Record<string, string> = {}) {
  const search = new URLSearchParams(query).toString();
  return request<PublishResponse>('/api/pages/' + encodeURIComponent(name) + (search ? '?' + search : ''), {method: 'PUT', file});
}

export function NewPage({organizations, organization, needsReason, onClose}: {organizations: Organization[]; organization: string; needsReason: boolean; onClose: () => void}) {
  const [file, setFile] = useState<File>();
  const [name, setName] = useState('');
  const [named, setNamed] = useState(false);
  const [orgSlug, setOrgSlug] = useState('');
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState('');
  const [message, setMessage] = useState('');
  const lock = useLock();
  const fileField = useRef<HTMLInputElement>(null);
  const selected = organizations.find(item => item.id === organization);
  useEffect(() => { fileField.current?.focus(); }, []);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const org = selected?.slug ?? orgSlug;
    if (!file) { setMessage('Choose an HTML file.'); return; }
    if (sizeProblem(file)) { setMessage(sizeProblem(file)); return; }
    if (name.trim() === '') { setMessage('Enter a name.'); return; }
    if (!org) { setMessage('Choose an organization.'); return; }
    if (open && needsReason && reason.trim() === '') { setMessage('Say why the page should be public.'); return; }
    if (!lock.begin()) return;
    setMessage('');
    try {
      const done = await publish(name.trim(), file, {org, new: '1', ...(open ? {public: '1', ...(needsReason ? {reason: reason.trim()} : {})} : {})});
      navigation.assign(projectHref(done.project.slug));
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <form aria-labelledby="new-page-title" className="card card-body form" onSubmit={event => { void submit(event); }}>
    <h2 id="new-page-title">New page</h2>
    <p>Publish one HTML file of up to 10 MB at its own address. Styles, scripts and images must be inside the file or on the web.</p>
    {message ? <p role="alert">{message}</p> : null}
    <label htmlFor="page-file">HTML file</label>
    <input id="page-file" ref={fileField} type="file" accept=".html,.htm,text/html" required onChange={event => {
      const next = event.target.files?.[0];
      setFile(next);
      setMessage(next ? sizeProblem(next) : '');
      if (next && !named) setName(pageName(next.name));
    }}/>
    <label htmlFor="page-name">Name</label>
    <input id="page-name" value={name} required autoComplete="off" spellCheck={false} aria-describedby="page-name-hint" onChange={event => { setName(event.target.value); setNamed(true); }}/>
    <p id="page-name-hint">Use lowercase letters, digits, and dashes. The page's address starts with {(name.trim() || 'name').replace(/-pg$/, '') + '-pg'}.</p>
    {selected ? <p>Organization: {selected.name}</p> : <><label htmlFor="page-org">Page organization</label><select id="page-org" required value={orgSlug} onChange={event => setOrgSlug(event.target.value)}><option value="">Choose an organization</option>{organizations.map(item => <option key={item.id} value={item.slug}>{item.name}</option>)}</select></>}
    <label className="check"><input type="checkbox" checked={open} onChange={event => setOpen(event.target.checked)}/> Anyone with the link can open it</label>
    <p>{open ? needsReason ? 'A platform admin must approve it. Until then, only you can open the page.' : 'No one needs to sign in to see this page.' : 'Only you can open it at first. Share it from its Access tab.'}</p>
    {open && needsReason ? <><label htmlFor="page-reason">Why should it be public?</label><input id="page-reason" required maxLength={500} autoComplete="off" value={reason} onChange={event => setReason(event.target.value)}/></> : null}
    <div className="form-actions"><button type="submit" className="button primary" disabled={lock.pending}>{lock.pending ? 'Publishing…' : 'Publish page'}</button><button type="button" onClick={onClose} disabled={lock.pending}>Cancel</button></div>
  </form>;
}

// UpdatePage publishes a new version. A refused file is recorded too, so the
// list of versions shows the reason afterwards.
export function UpdatePage({slug}: {slug: string}) {
  const [file, setFile] = useState<File>();
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!file) { setMessage('Choose an HTML file.'); return; }
    if (sizeProblem(file)) { setMessage(sizeProblem(file)); return; }
    if (!lock.begin()) return;
    setMessage('');
    try {
      await publish(slug, file);
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <form aria-label="Publish a new version" className="card card-body form" onSubmit={event => { void submit(event); }}>
    <h2>Update this page</h2>
    <p>The new version replaces the page at the same address. The version before stays in the list.</p>
    {message ? <p role="alert">{message}</p> : null}
    <label htmlFor="page-update">HTML file</label>
    <input id="page-update" type="file" accept=".html,.htm,text/html" required onChange={event => { const next = event.target.files?.[0]; setFile(next); setMessage(next ? sizeProblem(next) : ''); }}/>
    <div className="form-actions"><button type="submit" className="button primary" disabled={lock.pending}>{lock.pending ? 'Publishing…' : 'Publish new version'}</button></div>
  </form>;
}

export function pageStatus(item: Deployment, live?: Deployment): [string, string] {
  if (item.id === live?.id) return ['Live now', 'good'];
  if (item.status === 'READY') return ['Earlier version', ''];
  if (item.status === 'CHECKS_FAILED') return ['Stopped by a check', 'bad'];
  return ['Not published', 'bad'];
}

export function PageVersions({project, data, error, limit}: {project: Project; data?: Deployment[]; error?: Error; limit?: number}) {
  const [target, setTarget] = useState<Deployment | null>(null);
  const [message, setMessage] = useState('');
  const lock = useLock();
  if (error) return <Problem error={error}/>;
  if (!data) return <Loading/>;
  if (data.length === 0) return <section className="card empty"><h2>No versions yet</h2><p>Publish a file, and its versions appear here.</p></section>;
  const live = data.find(item => item.status === 'READY');
  const canRestore = !limit && roleAtLeast(project.role, 'builder');
  const rows = limit ? data.slice(0, limit) : data;
  async function restore() {
    if (!target || !lock.begin()) return;
    setMessage('');
    try {
      await request('/api/projects/' + encodeURIComponent(project.slug) + '/rollback', {method: 'POST', body: {deployment_id: target.id}});
      reloadPage();
    } catch (caught) {
      setMessage(failure(caught));
      lock.end();
    }
  }
  return <section className="card"><div className="card-head"><h2>{limit ? 'Recent versions' : 'Versions'}</h2>{limit && data.length > limit ? <a href={projectHref(project.slug, 'deployments')}>View all</a> : null}</div>
    <div className="table-wrap"><table><caption className="sr-only">Versions</caption><thead><tr><th scope="col">Status</th><th scope="col">Time</th><th scope="col">By</th>{canRestore ? <th scope="col">Restore</th> : null}</tr></thead>
      <tbody>{rows.map(item => {
        const [label, tone] = pageStatus(item, live);
        return <tr key={item.id}>
          <td><span className={'badge ' + tone}>{label}</span>{item.error_message ? <small>{item.error_message}</small> : null}</td>
          <td><a className="table-link" href={projectHref(project.slug, 'deployments') + '/' + encodeURIComponent(item.id)}><time dateTime={item.created_at}>{createdLabel(item.created_at)}</time></a>{item.trigger === 'rollback' ? <small>Restored</small> : null}</td>
          <td>{item.triggered_by_email || item.triggered_by || '—'}</td>
          {canRestore ? <td>{item.status === 'READY' && item.id !== live?.id ? <button type="button" aria-label={'Restore the version from ' + createdLabel(item.created_at)} onClick={() => { setMessage(''); setTarget(item); }}>Restore</button> : '—'}</td> : null}
        </tr>;
      })}</tbody></table></div>
    {target ? <ConfirmDialog title={'Restore an earlier version of ' + project.slug + '?'} confirmLabel="Restore version" pending={lock.pending} message={message} onConfirm={() => { void restore(); }} onCancel={() => { if (!lock.pending) setTarget(null); }}>
      <p>Visitors will see the version from {createdLabel(target.created_at)} right away. The current version stays in the list.</p>
    </ConfirmDialog> : null}
  </section>;
}

export function PageOverview({project, deployments, error}: {project: Project; deployments?: Deployment[]; error?: Error}) {
  const live = deployments?.find(item => item.status === 'READY');
  const url = project.live_url || live?.deployed_url;
  // CloudFront's servers learn a new address one by one.
  const fresh = live && deployments?.length === 1 && Date.now() - Date.parse(live.created_at) < 120_000;
  return <>
    <section className="card"><div className="card-head"><h2>Page</h2></div><dl className="card-body details">
      <div><dt>Address</dt><dd>{url ? <a href={url} target="_blank" rel="noreferrer">{url.replace(/^https?:\/\//, '')}</a> : 'Not published yet'}</dd></div>
      <div><dt>Who can open it</dt><dd>{project.app_protected ? 'People who sign in and have access' : 'Anyone with the link'} · <a href={projectHref(project.slug, 'access')}>Access</a></dd></div>
      <div><dt>Last published</dt><dd>{live ? ago(live.created_at) + (live.triggered_by_email ? ' by ' + live.triggered_by_email : '') : '—'}</dd></div>
    </dl></section>
    {fresh ? <p role="status">This address is new. It can say “Application not found” for up to a minute, so wait before you share it.</p> : null}
    {roleAtLeast(project.role, 'builder') ? <UpdatePage slug={project.slug}/> : null}
    <PageVersions project={project} data={deployments} error={error} limit={5}/>
    <section className="card card-body"><h2>Publish with the CLI</h2><p>You or an AI assistant can update this page from a terminal.</p><pre className="codebox">app2it publish page.html --name {project.slug}</pre></section>
  </>;
}

export function canPublishPages(caps?: Capabilities) { return caps?.pages === true; }
