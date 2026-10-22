import {useEffect, useId, useRef, useState, type FormEvent, type ReactNode} from 'react';
import type {AdminQuotas, MemberQuota, OrgQuota, QuotaKind, QuotaOverrides, QuotaValues} from '../api/types';
import {APIError, request} from '../api/client';
import {reloadPage} from '../shared/navigation';
import {Loading, Problem, useResource} from '../shared/Resource';
import {Icon} from '../shared/Icon';

// Quotas (DECISIONS.md D78-D81): owners lower limits within the ceilings a
// platform admin sets; blank inherits.

export const quotaKinds: {kind: QuotaKind; label: string; unlimited: boolean}[] = [
  {kind: 'org_projects', label: 'Projects in the organization', unlimited: true},
  {kind: 'user_projects', label: 'Projects each member may own', unlimited: false},
  {kind: 'org_builds', label: 'Builds running at once', unlimited: true},
  {kind: 'project_builds', label: 'Builds at once per project', unlimited: false},
];

export function quotaText(n: number) {
  return n === -1 ? 'Unlimited' : String(n);
}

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

// parseQuota reads a form value: blank inherits (null), "unlimited" is -1.
function parseQuota(raw: string, kind: QuotaKind, label: string, allowBlank: boolean): number | null {
  const value = raw.trim().toLowerCase();
  if (value === '') {
    if (allowBlank) return null;
    throw new Error(label + ' is required.');
  }
  if (value === 'unlimited') {
    if (!quotaKinds.find(item => item.kind === kind)?.unlimited) throw new Error(label + ' cannot be unlimited.');
    return -1;
  }
  if (!/^\d+$/.test(value)) throw new Error(label + ' must be a whole number' + (allowBlank ? ', unlimited, or blank to inherit.' : ' or unlimited.'));
  return Number(value);
}

function asText(value: number | null | undefined) {
  return value === null || value === undefined ? '' : value === -1 ? 'unlimited' : String(value);
}

function QuotaFields({prefix, values, onChange, inheritFrom}: {prefix: string; values: Record<QuotaKind, string>; onChange: (kind: QuotaKind, value: string) => void; inheritFrom?: QuotaValues}) {
  return <>{quotaKinds.map(({kind, label, unlimited}) => {
    const id = prefix + '-' + kind;
    const hint = (inheritFrom ? 'Blank uses ' + quotaText(inheritFrom[kind]) + '. ' : '') + (unlimited ? 'A number or unlimited.' : 'A number.');
    return <div key={kind} className="quota-field">
      <label htmlFor={id}>{label}</label>
      <input id={id} name={id} value={values[kind]} inputMode="numeric" autoComplete="off" spellCheck={false} aria-describedby={id + '-hint'} onChange={event => onChange(kind, event.target.value)}/>
      <small id={id + '-hint'}>{hint}</small>
    </div>;
  })}</>;
}

const quotaPath = (slug: string) => '/api/orgs/' + encodeURIComponent(slug) + '/quota';

export function usageHref(slug: string) {
  return '/console/organizations/' + encodeURIComponent(slug) + '/usage';
}

// QuotaSummary is the organization page's usage card; editing happens on
// the Usage & limits page.
export function QuotaSummary({slug}: {slug: string}) {
  const result = useResource<OrgQuota>(quotaPath(slug));
  if (result.error instanceof APIError && result.error.status === 403) return null; // members do not see quotas
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || !result.data.effective) return <Loading/>;
  const quota = result.data;
  return <section className="card" aria-labelledby="quota-title">
    <div className="card-head"><h2 id="quota-title">Usage &amp; limits</h2><a href={usageHref(slug)}>View limits <Icon name="arrow"/></a></div>
    <dl className="card-body details">
      <div><dt>Projects</dt><dd>{quota.usage.projects} of {quotaText(quota.effective.org_projects)}</dd></div>
      <div><dt>Builds running</dt><dd>{quota.usage.active_builds} of {quotaText(quota.effective.org_builds)}</dd></div>
    </dl>
  </section>;
}

export function UsagePage({slug}: {slug: string}) {
  const result = useResource<OrgQuota>(quotaPath(slug));
  const back = <a href={'/console/organizations/' + encodeURIComponent(slug)}>Organization</a>;
  if (result.error instanceof APIError && result.error.status === 403) return <>{back}<h1>Usage &amp; limits</h1><p>Only organization owners and platform administrators see usage and limits.</p></>;
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || !result.data.effective) return <Loading/>;
  const quota = result.data;
  const used: Record<QuotaKind, string> = {org_projects: String(quota.usage.projects), user_projects: 'Per member', org_builds: String(quota.usage.active_builds), project_builds: 'Per project'};
  return <>
    {back}
    <div className="pagehead"><div><div className="eyebrow">{quota.org.slug} / Organization</div><h1>Usage &amp; limits</h1><p>Stay within the platform ceilings for {quota.org.name}.</p></div></div>
    <section className="card" aria-labelledby="org-limits-title">
      <div className="card-head"><h2 id="org-limits-title">Organization limits</h2></div>
      <div className="table-wrap"><table><caption className="sr-only">Organization usage and limits</caption>
        <thead><tr><th scope="col">Quota</th><th scope="col">In use</th><th scope="col">Ceiling</th><th scope="col">Organization limit</th><th scope="col">Change</th></tr></thead>
        <tbody>{quotaKinds.map(({kind, label}) => <tr key={kind}>
          <th scope="row">{label}</th><td>{used[kind]}</td><td>{quotaText(quota.ceilings[kind])}</td>
          <td>{quotaText(quota.effective[kind])}{quota.limits[kind] === null ? <small>Uses the ceiling</small> : null}</td>
          <td><EditButton label={'Edit ' + label}>{close => <LimitDialog quota={quota} kind={kind} onClose={close}/>}</EditButton></td>
        </tr>)}</tbody>
      </table></div>
    </section>
    <p className="notice warn">Lowering a limit keeps existing projects and running builds. New projects are refused at the limit, and new builds wait.</p>
    <MemberLimits quota={quota}/>
  </>;
}

// EditButton opens one edit dialog and returns focus to itself afterwards.
function EditButton({label, children}: {label: string; children: (close: () => void) => ReactNode}) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return <>
    <button type="button" ref={trigger} aria-label={label} onClick={() => setOpen(true)}>Edit</button>
    {open ? children(() => { setOpen(false); trigger.current?.focus(); }) : null}
  </>;
}

function EditDialog({title, description, pending, message, onSave, onClose, children, extra}: {
  title: string; description: string; pending: boolean; message: string; onSave: () => void; onClose: () => void; children: ReactNode; extra?: ReactNode;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleID = useId();
  const descriptionID = useId();
  useEffect(() => { dialog.current?.showModal(); }, []);
  function close() {
    dialog.current?.close();
    onClose();
  }
  return <dialog className="confirm" ref={dialog} aria-labelledby={titleID} aria-describedby={descriptionID}
    onCancel={event => { event.preventDefault(); if (!pending) close(); }}>
    <form className="form" onSubmit={event => { event.preventDefault(); onSave(); }}>
      <h2 id={titleID}>{title}</h2>
      <p id={descriptionID}>{description}</p>
      {children}
      {message ? <p role="alert">{message}</p> : null}
      <div className="form-actions">
        <button type="submit" className="button primary" disabled={pending}>{pending ? 'Saving…' : 'Save'}</button>
        {extra}
        <button type="button" disabled={pending} onClick={close}>Cancel</button>
      </div>
    </form>
  </dialog>;
}

function LimitDialog({quota, kind, onClose}: {quota: OrgQuota; kind: QuotaKind; onClose: () => void}) {
  const item = quotaKinds.find(entry => entry.kind === kind)!;
  const [limit, setLimit] = useState(asText(quota.limits[kind]));
  const [ceiling, setCeiling] = useState(asText(quota.ceiling_overrides?.[kind]));
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function save() {
    if (!lock.begin()) return;
    setMessage('');
    try {
      const body: {limits: QuotaOverrides; ceilings?: QuotaOverrides} = {limits: {...overrides(quota.limits), [kind]: parseQuota(limit, kind, item.label, true)}};
      if (quota.can_set_ceilings) body.ceilings = {...overrides(quota.ceiling_overrides), [kind]: parseQuota(ceiling, kind, item.label + ' ceiling', true)};
      await request(quotaPath(quota.org.slug), {method: 'PUT', body});
      reloadPage();
    } catch (error) {
      setMessage(error instanceof Error && !(error instanceof APIError) ? error.message : failure(error));
      lock.end();
    }
  }
  const unlimited = item.unlimited ? 'A number or unlimited.' : 'A number.';
  return <EditDialog title={item.label} description={'The organization limit applies within the ceiling of ' + quotaText(quota.ceilings[kind]) + '. Leave it blank to use the ceiling.'}
    pending={lock.pending} message={message} onSave={() => { void save(); }} onClose={onClose}>
    <QuotaField id="limit" label="Organization limit" value={limit} hint={'Blank uses ' + quotaText(quota.ceilings[kind]) + '. ' + unlimited} onChange={setLimit}/>
    {quota.can_set_ceilings ? <QuotaField id="ceiling" label="Ceiling (platform admins)" value={ceiling} hint={'Blank uses the installation default. ' + unlimited} onChange={setCeiling}/> : null}
  </EditDialog>;
}

function QuotaField({id, label, value, hint, onChange}: {id: string; label: string; value: string; hint: string; onChange: (value: string) => void}) {
  return <div className="quota-field">
    <label htmlFor={id}>{label}</label>
    <input id={id} name={id} value={value} inputMode="numeric" autoComplete="off" spellCheck={false} aria-describedby={id + '-hint'} onChange={event => onChange(event.target.value)}/>
    <small id={id + '-hint'}>{hint}</small>
  </div>;
}

function overrides(o: QuotaOverrides | undefined): QuotaOverrides {
  return {org_projects: o?.org_projects ?? null, user_projects: o?.user_projects ?? null, org_builds: o?.org_builds ?? null, project_builds: o?.project_builds ?? null};
}

function MemberLimits({quota}: {quota: OrgQuota}) {
  return <section className="card" aria-labelledby="member-limits-title">
    <div className="card-head"><h2 id="member-limits-title">Member limits</h2></div>
    <p className="card-body">A member's own limit replaces the per-member limit, up to the ceiling of {quotaText(quota.ceilings.user_projects)}.</p>
    <div className="table-wrap"><table><caption className="sr-only">Projects each member owns</caption>
      <thead><tr><th scope="col">Member</th><th scope="col">Owns</th><th scope="col">Limit</th><th scope="col">Change</th></tr></thead>
      <tbody>{quota.members.map(member => <tr key={member.email}>
        <th scope="row">{member.email}</th><td>{member.owned}</td>
        <td>{member.limit}{member.member_limit === null ? <small>Per-member limit</small> : <small>Own limit</small>}</td>
        <td><EditButton label={'Edit limit for ' + member.email}>{close => <MemberDialog slug={quota.org.slug} member={member} ceiling={quota.ceilings.user_projects} onClose={close}/>}</EditButton></td>
      </tr>)}</tbody>
    </table></div>
  </section>;
}

function MemberDialog({slug, member, ceiling, onClose}: {slug: string; member: MemberQuota; ceiling: number; onClose: () => void}) {
  const [value, setValue] = useState(member.member_limit === null ? '' : String(member.member_limit));
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function change(projects: number | null) {
    if (!lock.begin()) return;
    setMessage('');
    try {
      const path = quotaPath(slug) + '/members/' + encodeURIComponent(member.email);
      await request(path, projects === null ? {method: 'DELETE'} : {method: 'PUT', body: {projects}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  function save() {
    if (!/^\d+$/.test(value.trim())) { setMessage('Enter a whole number.'); return; }
    void change(Number(value.trim()));
  }
  return <EditDialog title={'Limit for ' + member.email} description={'Projects ' + member.email + ' may own in this organization, up to the ceiling of ' + quotaText(ceiling) + '.'}
    pending={lock.pending} message={message} onSave={save} onClose={onClose}
    extra={member.member_limit !== null ? <button type="button" disabled={lock.pending} onClick={() => { void change(null); }}>Use per-member limit</button> : null}>
    <QuotaField id="member-limit" label="Own limit" value={value} hint="A whole number." onChange={setValue}/>
  </EditDialog>;
}

export function AdminQuotaPage() {
  const result = useResource<AdminQuotas>('/api/admin/quotas');
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || !Array.isArray(result.data.orgs)) return <Loading/>;
  return <AdminQuotaEditor all={result.data}/>;
}

function AdminQuotaEditor({all}: {all: AdminQuotas}) {
  const [values, setValues] = useState<Record<QuotaKind, string>>({org_projects: asText(all.defaults.org_projects), user_projects: asText(all.defaults.user_projects), org_builds: asText(all.defaults.org_builds), project_builds: asText(all.defaults.project_builds)});
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      const body = {} as QuotaValues;
      for (const {kind, label} of quotaKinds) body[kind] = parseQuota(values[kind], kind, label, false) as number;
      await request('/api/admin/quotas/defaults', {method: 'PUT', body});
      reloadPage();
    } catch (error) {
      setMessage(error instanceof Error && !(error instanceof APIError) ? error.message : failure(error));
      lock.end();
    }
  }
  return <>
    <div className="pagehead"><div><h1>Quota ceilings</h1><p>Installation defaults apply to every organization without its own ceiling. Set an organization's ceilings on its page.</p></div></div>
    <form className="card card-body form" aria-label="Installation defaults" onSubmit={event => { void save(event); }}>
      <h2>Installation defaults</h2>
      {message ? <p role="alert">{message}</p> : null}
      <QuotaFields prefix="default" values={values} onChange={(kind, value) => setValues({...values, [kind]: value})}/>
      <div className="form-actions"><button type="submit" className="button primary" disabled={lock.pending}>{lock.pending ? 'Saving defaults…' : 'Save defaults'}</button></div>
    </form>
    <section className="card"><div className="card-head"><h2>Organizations</h2></div><div className="table-wrap"><table><caption className="sr-only">Organization usage and limits</caption>
      <thead><tr><th scope="col">Organization</th><th scope="col">Projects</th><th scope="col">Builds running</th><th scope="col">Per member</th><th scope="col">Per project</th></tr></thead>
      <tbody>{all.orgs.map(org => <tr key={org.org.id}>
        <th scope="row"><a href={'/console/organizations/' + encodeURIComponent(org.org.slug)}>{org.org.name}</a></th>
        <td>{org.usage.projects} of {quotaText(org.effective.org_projects)}</td>
        <td>{org.usage.active_builds} of {quotaText(org.effective.org_builds)}</td>
        <td>{quotaText(org.effective.user_projects)}</td>
        <td>{quotaText(org.effective.project_builds)}</td>
      </tr>)}</tbody>
    </table></div></section>
  </>;
}
