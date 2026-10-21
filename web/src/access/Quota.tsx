import {useRef, useState, type FormEvent} from 'react';
import type {AdminQuotas, MemberQuota, OrgQuota, QuotaKind, QuotaOverrides, QuotaValues} from '../api/types';
import {APIError, request} from '../api/client';
import {reloadPage} from '../shared/navigation';
import {Loading, Problem, useResource} from '../shared/Resource';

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

function overridesText(o: QuotaOverrides | undefined): Record<QuotaKind, string> {
  return {org_projects: asText(o?.org_projects), user_projects: asText(o?.user_projects), org_builds: asText(o?.org_builds), project_builds: asText(o?.project_builds)};
}

export function QuotaCard({slug}: {slug: string}) {
  const result = useResource<OrgQuota>('/api/orgs/' + encodeURIComponent(slug) + '/quota');
  if (result.error instanceof APIError && result.error.status === 403) return null; // members do not see quotas
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || !result.data.effective) return <Loading/>;
  return <QuotaEditor quota={result.data}/>;
}

function QuotaEditor({quota}: {quota: OrgQuota}) {
  const slug = quota.org.slug;
  const [limits, setLimits] = useState(overridesText(quota.limits));
  const [ceilings, setCeilings] = useState(overridesText(quota.ceiling_overrides));
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!lock.begin()) return;
    setMessage('');
    try {
      const body: {limits: QuotaOverrides; ceilings?: QuotaOverrides} = {limits: {} as QuotaOverrides};
      for (const {kind, label} of quotaKinds) body.limits[kind] = parseQuota(limits[kind], kind, label, true);
      if (quota.can_set_ceilings) {
        body.ceilings = {} as QuotaOverrides;
        for (const {kind, label} of quotaKinds) body.ceilings[kind] = parseQuota(ceilings[kind], kind, label + ' ceiling', true);
      }
      await request('/api/orgs/' + encodeURIComponent(slug) + '/quota', {method: 'PUT', body});
      reloadPage();
    } catch (error) {
      setMessage(error instanceof Error && !(error instanceof APIError) ? error.message : failure(error));
      lock.end();
    }
  }
  const used: Record<QuotaKind, string> = {org_projects: String(quota.usage.projects), user_projects: 'Per member', org_builds: String(quota.usage.active_builds), project_builds: 'Per project'};
  return <section className="card" aria-labelledby="quota-title">
    <div className="card-head"><h2 id="quota-title">Usage &amp; limits</h2></div>
    <div className="table-wrap"><table><caption className="sr-only">Quota usage and limits</caption>
      <thead><tr><th scope="col">Quota</th><th scope="col">In use</th><th scope="col">Limit</th><th scope="col">Ceiling</th></tr></thead>
      <tbody>{quotaKinds.map(({kind, label}) => <tr key={kind}>
        <th scope="row">{label}</th><td>{used[kind]}</td><td>{quotaText(quota.effective[kind])}</td><td>{quotaText(quota.ceilings[kind])}</td>
      </tr>)}</tbody>
    </table></div>
    <form className="card-body form" aria-label="Change limits" onSubmit={event => { void save(event); }}>
      <h3>Organization limits</h3>
      <p>Lower limits apply within the ceilings. Leave a field blank to use the ceiling. Lowering a limit keeps existing projects and running builds; it only holds back new ones.</p>
      {message ? <p role="alert">{message}</p> : null}
      <QuotaFields prefix="limit" values={limits} inheritFrom={quota.ceilings} onChange={(kind, value) => setLimits({...limits, [kind]: value})}/>
      {quota.can_set_ceilings ? <>
        <h3>Ceilings (platform admins)</h3>
        <p>Blank uses the installation default. Owners cannot raise a limit above its ceiling.</p>
        <QuotaFields prefix="ceiling" values={ceilings} onChange={(kind, value) => setCeilings({...ceilings, [kind]: value})}/>
      </> : null}
      <div className="form-actions"><button type="submit" className="button primary" disabled={lock.pending}>{lock.pending ? 'Saving limits…' : 'Save limits'}</button></div>
    </form>
    <MemberLimits slug={slug} members={quota.members} ceiling={quota.ceilings.user_projects}/>
  </section>;
}

function MemberLimits({slug, members, ceiling}: {slug: string; members: MemberQuota[]; ceiling: number}) {
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function change(email: string, projects: number | null) {
    if (!lock.begin()) return;
    setMessage('');
    try {
      const path = '/api/orgs/' + encodeURIComponent(slug) + '/quota/members/' + encodeURIComponent(email);
      await request(path, projects === null ? {method: 'DELETE'} : {method: 'PUT', body: {projects}});
      reloadPage();
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <div className="card-body">
    <h3>Member limits</h3>
    <p>A member's own limit replaces the per-member limit, up to the ceiling of {quotaText(ceiling)}.</p>
    {message ? <p role="alert">{message}</p> : null}
    <div className="table-wrap"><table><caption className="sr-only">Projects each member owns</caption>
      <thead><tr><th scope="col">Member</th><th scope="col">Owns</th><th scope="col">Limit</th><th scope="col">Own limit</th></tr></thead>
      <tbody>{members.map(member => <MemberRow key={member.email} member={member} pending={lock.pending} onChange={change}/>)}</tbody>
    </table></div>
  </div>;
}

function MemberRow({member, pending, onChange}: {member: MemberQuota; pending: boolean; onChange: (email: string, projects: number | null) => void}) {
  const [value, setValue] = useState(member.member_limit === null ? '' : String(member.member_limit));
  const [error, setError] = useState('');
  const id = 'member-limit-' + member.email;
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!/^\d+$/.test(value.trim())) { setError('Enter a whole number.'); return; }
    setError('');
    onChange(member.email, Number(value.trim()));
  }
  return <tr>
    <th scope="row">{member.email}</th><td>{member.owned}</td><td>{member.limit}</td>
    <td><form className="inline-form" aria-label={'Own limit for ' + member.email} onSubmit={submit}>
      <label className="sr-only" htmlFor={id}>Own limit for {member.email}</label>
      <input id={id} value={value} inputMode="numeric" autoComplete="off" size={4} aria-invalid={error ? true : undefined} onChange={event => setValue(event.target.value)}/>
      <button type="submit" disabled={pending}>Set</button>
      {member.member_limit !== null ? <button type="button" disabled={pending} onClick={() => onChange(member.email, null)}>Clear</button> : null}
      {error ? <span role="alert">{error}</span> : null}
    </form></td>
  </tr>;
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
