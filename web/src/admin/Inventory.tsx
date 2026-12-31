import {useState} from 'react';
import type {AppInventory, AppInventoryItem} from '../api/types';
import {Loading, Problem, useResource} from '../shared/Resource';
import {ago, createdLabel, shortCommit, statusLabel, statusTone} from '../projects/format';
import {checkName} from '../projects/Checks';
import {ServiceBadge} from '../projects/Service';

// AdminInventory is Administration → App inventory: every app on the
// installation in one table, with what needs attention first.
export function AdminInventory() {
  const result = useResource<AppInventory>('/api/admin/apps');
  const [filter, setFilter] = useState<'all' | 'attention'>('all');
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data || !Array.isArray(result.data.apps)) return <Loading/>;
  const all = result.data.apps;
  const attention = all.filter(item => item.attention.length > 0);
  const rows = filter === 'attention' ? attention : all;
  const live = all.filter(item => item.live_url).length;
  const unprotected = all.filter(item => item.live_url && !item.protected && !item.public_allowed && !item.disabled).length;
  return <>
    <div className="pagehead"><div><div className="eyebrow">Platform administration</div><h1>App inventory</h1>
      <p>Every app on this installation: who owns it, whether it needs sign-in, who used it, when it last deployed and what its checks found. app2it doesn't know what data an app touches.</p></div></div>
    <div className="stats" role="group" aria-label="Summary">
      <div className="stat"><div className="stat-label">Apps</div><div className="stat-value">{all.length}</div></div>
      <div className="stat"><div className="stat-label">Live</div><div className="stat-value">{live}</div></div>
      <div className="stat"><div className="stat-label">Live without sign-in</div><div className="stat-value">{unprotected}</div><small>not allowed to be public</small></div>
      <div className="stat"><div className="stat-label">Need attention</div><div className="stat-value">{attention.length}</div></div>
    </div>
    <section className="card">
      <div className="card-head"><h2>Apps</h2>
        <div role="group" aria-label="Show">
          <label className="check"><input type="radio" name="inventory-filter" checked={filter === 'all'} onChange={() => setFilter('all')}/> All</label>{' '}
          <label className="check"><input type="radio" name="inventory-filter" checked={filter === 'attention'} onChange={() => setFilter('attention')}/> Needs attention</label>
        </div>
      </div>
      {rows.length === 0 ? <div className="card-body"><p>{filter === 'attention' ? 'Nothing needs attention.' : 'No apps yet.'}</p></div> :
      <div className="table-wrap"><table><caption className="sr-only">App inventory</caption>
        <thead><tr><th scope="col">App</th><th scope="col">Owner</th><th scope="col">Sign-in</th><th scope="col">People ({result.data.people_days} days)</th><th scope="col">Last deployment</th><th scope="col">Checks</th><th scope="col">Needs attention</th></tr></thead>
        <tbody>{rows.map(item => <InventoryRow key={item.slug} item={item}/>)}</tbody>
      </table></div>}
    </section>
  </>;
}

function InventoryRow({item}: {item: AppInventoryItem}) {
  const project = '/console/projects/' + encodeURIComponent(item.slug);
  return <tr>
    <th scope="row"><a className="table-link" href={project}>{item.name || item.slug}</a> <ServiceBadge maintenance={item.maintenance} disabled={item.disabled}/>
      <small>{item.org_name ? item.org_name + ' · ' : ''}{item.live_url ? <a href={item.live_url} rel="noreferrer">{item.live_url.replace(/^https:\/\//, '')}</a> : 'not live'}</small></th>
    <td>{item.owner_email || '—'}{item.needs_owner ? <small>needs an owner</small> : item.owner_status && item.owner_status !== 'active' ? <small>{item.owner_status}</small> : null}</td>
    <td>{item.protected ? <span className="badge good">Protected</span> : item.public_allowed ? <span className="badge">Public, allowed</span> : <span className="badge warn">Public</span>}</td>
    <td>{item.people === null || item.people === undefined ? <span title="Could not be counted">—</span> : item.protected ? item.people : <span title="People are counted only for apps with app2it sign-in">n/a</span>}</td>
    <td>{item.latest ? <><a href={project + '/deployments/' + encodeURIComponent(item.latest.id)}><span className={'badge ' + statusTone(item.latest.status)}>{statusLabel(item.latest.status)}</span></a>
      <small>{shortCommit(item.latest.commit_sha)} · <time dateTime={item.latest.created_at} title={createdLabel(item.latest.created_at)}>{ago(item.latest.created_at)}</time></small></> : 'Never deployed'}</td>
    <td><Checks item={item}/></td>
    <td>{item.attention.length === 0 ? '—' : <ul className="findings">{item.attention.map(text => <li key={text}>{text}</li>)}</ul>}</td>
  </tr>;
}

function Checks({item}: {item: AppInventoryItem}) {
  const checks = item.checks ?? [];
  if (checks.length === 0) return <>—</>;
  const bad = checks.filter(c => c.result !== 'passed');
  const link = '/console/projects/' + encodeURIComponent(item.slug) + '/deployments/' + encodeURIComponent(item.checks_deployment ?? '');
  if (bad.length === 0) return <a href={link}><span className="badge good">All {checks.length} passed</span></a>;
  return <a href={link}><span className="badge bad">{bad.length} of {checks.length} not passed</span><small>{bad.map(c => checkName(c.check)).join(', ')}</small></a>;
}
