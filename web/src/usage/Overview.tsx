import {useId, useState} from 'react';
import type {UsageOverview, UsageProjectRow, UsageRange} from '../api/types';
import {Loading, Problem, useResource} from '../shared/Resource';
import {useRoute} from '../shared/navigation';
import {Bars, Card, RangeNav, count, parseRange, percent, stepLabel, trafficMessage, usd} from '../shared/usage';
import {projectHref} from '../projects/tabs';

type SortKey = 'name' | 'org' | 'requests' | 'error_rate' | 'people' | 'deployments' | 'cost';
const columns: {key: SortKey; label: string; numeric: boolean}[] = [
  {key: 'name', label: 'Project', numeric: false},
  {key: 'org', label: 'Organization', numeric: false},
  {key: 'requests', label: 'Requests', numeric: true},
  {key: 'error_rate', label: 'Error rate', numeric: true},
  {key: 'people', label: 'People', numeric: true},
  {key: 'deployments', label: 'Deployments', numeric: true},
  {key: 'cost', label: 'Est. cost', numeric: true},
];

function value(r: UsageProjectRow, key: SortKey): number | string {
  switch (key) {
    case 'name': return r.name.toLowerCase();
    case 'org': return r.org_name.toLowerCase();
    case 'requests': return r.requests;
    case 'error_rate': return r.error_rate ?? -1;
    case 'people': return r.people ?? -1;
    case 'deployments': return r.deployments;
    case 'cost': return r.cost_usd;
  }
}

// OverviewSections renders a usage overview from path (D92).
export function OverviewSections({path, range, basePath, level = 2, emptyText = 'No projects in this scope.'}: {path: string; range: UsageRange; basePath: string; level?: 2 | 3; emptyText?: string}) {
  const result = useResource<UsageOverview>(path + '?range=' + range);
  const [sort, setSort] = useState<{key: SortKey; dir: 'ascending' | 'descending'}>({key: 'requests', dir: 'descending'});
  const uid = useId();
  const attentionId = `${uid}-attention`, projectsId = `${uid}-projects`, byOrgId = `${uid}-by-org`;
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data) return <Loading/>;
  const H = `h${level}` as 'h2' | 'h3';
  const ov = result.data;
  const t = ov.totals;
  const per = stepLabel[ov.step];
  const rows = [...ov.projects].sort((a, b) => {
    const x = value(a, sort.key), y = value(b, sort.key);
    const c = x < y ? -1 : x > y ? 1 : 0;
    return sort.dir === 'ascending' ? c : -c;
  });
  const toggle = (key: SortKey, numeric: boolean) => setSort(s => s.key === key
    ? {key, dir: s.dir === 'ascending' ? 'descending' : 'ascending'}
    : {key, dir: numeric ? 'descending' : 'ascending'});
  const usageLink = (slug: string) => projectHref(slug, 'usage') + '?range=' + ov.range;
  return <>
    <RangeNav current={ov.range} hrefFor={r => basePath + '?range=' + r}/>
    {t.projects_total === 0 ? <p className="notice">{emptyText}</p> : <>
      <section className="usage-cards" aria-label="Totals">
        <Card label="Requests" value={count(t.requests)} note={t.projects_counted < t.projects_total ? `Traffic from ${t.projects_counted} of ${t.projects_total} projects` : undefined}/>
        <Card label="Error rate (5xx)" value={percent(t.error_rate)} note={`${count(t.errors_5xx)} server errors`}/>
        <Card label="People" value={t.people === null ? '—' : count(t.people)} note="Distinct, signed in with app2it"/>
        <Card label="Finished deployments" value={count(t.deployments)} note={t.failed ? `${count(t.failed)} failed` : undefined}/>
        <Card label="Estimated cost" value={usd(t.cost_usd)}/>
      </section>
      <section className="card card-body"><H>Traffic</H>
        <Bars title={`Requests per ${per}`} points={ov.requests} step={ov.step} unit="requests"/>
      </section>
      <section className="card card-body" aria-labelledby={attentionId}>
        <H id={attentionId}>Needs attention</H>
        {ov.attention.length === 0 ? <p>Nothing needs attention.</p> : <ul>{ov.attention.map(a =>
          <li key={a.slug + a.reason}><a href={usageLink(a.slug)}>{a.name}</a> · <span>{a.detail}</span></li>)}</ul>}
      </section>
      <section className="card" aria-labelledby={projectsId}>
        <div className="card-head"><H id={projectsId}>Projects</H></div>
        <div className="table-wrap"><table aria-labelledby={projectsId}>
          <thead><tr>{columns.map(c => <th key={c.key} scope="col" aria-sort={sort.key === c.key ? sort.dir : undefined}>
            <button type="button" className="link-button" onClick={() => toggle(c.key, c.numeric)}>{c.label}{sort.key === c.key ? <span aria-hidden="true"> {sort.dir === 'ascending' ? '▲' : '▼'}</span> : null}</button></th>)}</tr></thead>
          <tbody>{rows.map(r => <tr key={r.slug}>
            <th scope="row"><a href={usageLink(r.slug)}>{r.name}</a>{r.traffic_error ? <small>{trafficMessage[r.traffic_error] ?? r.traffic_error}</small> : null}</th>
            <td>{r.org_name}</td><td>{count(r.requests)}</td><td>{percent(r.error_rate)}</td>
            <td>{r.people === null ? '—' : count(r.people)}</td>
            <td>{count(r.deployments)}{r.failed ? ` (${count(r.failed)} failed)` : ''}</td><td>{usd(r.cost_usd)}</td>
          </tr>)}</tbody>
        </table></div>
      </section>
      {ov.by_org ? <section className="card" aria-labelledby={byOrgId}>
        <div className="card-head"><H id={byOrgId}>By organization</H></div>
        <div className="table-wrap"><table aria-labelledby={byOrgId}>
          <thead><tr><th scope="col">Organization</th><th scope="col">Projects</th><th scope="col">Requests</th><th scope="col">Est. cost</th></tr></thead>
          <tbody>{ov.by_org.map(o => <tr key={o.org_id}><th scope="row">{o.org_name}</th><td>{count(o.projects)}</td><td>{count(o.requests)}</td><td>{usd(o.cost_usd)}</td></tr>)}</tbody>
        </table></div>
      </section> : null}
    </>}
  </>;
}

// AdminUsage is Administration → Usage.
export function AdminUsage() {
  const {search} = useRoute();
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>Usage</h1><p>Usage across every project on this installation.</p></div></div>
    <OverviewSections path="/api/admin/usage" range={parseRange(new URLSearchParams(search).get('range'))} basePath="/console/admin/usage"/>
  </>;
}

// OrgUsageSection is the organization's usage, above its limits.
export function OrgUsageSection({slug}: {slug: string}) {
  const {search} = useRoute();
  const base = '/console/organizations/' + encodeURIComponent(slug) + '/usage';
  return <section aria-labelledby="org-usage-title"><h2 id="org-usage-title">Usage</h2>
    <OverviewSections path={'/api/orgs/' + encodeURIComponent(slug) + '/usage'} range={parseRange(new URLSearchParams(search).get('range'))} basePath={base} level={3} emptyText="No projects in this organization."/>
  </section>;
}
