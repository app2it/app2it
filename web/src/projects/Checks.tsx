import {useState} from 'react';
import type {CheckFinding, CheckResult, Deployment} from '../api/types';
import {request} from '../api/client';
import {navigation} from '../shared/navigation';
import {failure, useLock} from '../shared/operations';
import {ConfirmDialog} from './Operations';

const checkNames: Record<string, string> = {
  'secrets': 'Secrets in the code',
  'dependencies': 'Packages',
  'sign-in': 'App sign-in',
  'owner': 'Project owner',
};

const resultLabels: Record<string, [string, string]> = {
  passed: ['Passed', 'good'],
  failed: ['Failed (reported)', 'warn'],
  blocked: ['Blocked', 'bad'],
  not_run: ['Not run', ''],
};

export function checkName(check: string) {
  return checkNames[check] ?? check;
}

// DeploymentChecks shows each deploy check's result on one deployment, and lets
// a platform admin run a deployment that checks stopped past them.
export function DeploymentChecks({slug, deployment, isAdmin, page = false}: {slug: string; deployment: Deployment; isAdmin: boolean; page?: boolean}) {
  const checks = deployment.checks ?? [];
  const stopped = deployment.status === 'CHECKS_FAILED';
  if (checks.length === 0 && !deployment.checks_override) return null;
  return <section className="card" aria-labelledby="checks-title">
    <div className="card-head"><h2 id="checks-title">{page ? 'Checks' : 'Deploy checks'}</h2>{stopped && isAdmin && !page ? <OverrideChecks slug={slug} deployment={deployment}/> : null}</div>
    <div className="card-body">
      {deployment.checks_override ? <p>An admin ran this deployment past failed checks: <q>{deployment.checks_override}</q></p> : null}
      {stopped && page ? <p>Nothing was published. Fix what the checks found and publish the file again.</p> : stopped ? <p>Checks stopped this deployment. Fix what they found and push again{isAdmin ? ', or override them for this deployment' : ', or ask a platform admin to override them'}.</p> : null}
      {checks.length > 0 ? <div className="table-wrap"><table><caption className="sr-only">Deploy check results</caption>
        <thead><tr><th scope="col">Check</th><th scope="col">Result</th><th scope="col">Details</th></tr></thead>
        <tbody>{checks.map(item => <CheckRow key={item.check} item={item}/>)}</tbody>
      </table></div> : null}
    </div>
  </section>;
}

function CheckRow({item}: {item: CheckResult}) {
  const [label, tone] = resultLabels[item.result] ?? [item.result, ''];
  return <tr>
    <td>{checkName(item.check)}</td>
    <td><span className={'badge ' + tone}>{label}</span></td>
    <td>
      {item.message ? <p>{item.message}</p> : item.result === 'passed' ? '—' : null}
      {item.findings && item.findings.length > 0 ? <ul className="findings" aria-label={'Findings for ' + checkName(item.check)}>
        {item.findings.map((f, i) => <li key={i}>{f.package ? <PackageFinding finding={f}/> : <><code>{f.file}:{f.line}</code> <small>rule {f.rule}</small></>}</li>)}
      </ul> : null}
    </td>
  </tr>;
}

function PackageFinding({finding: f}: {finding: CheckFinding}) {
  return <><code>{f.package} {f.version}</code> <small>{f.severity}{f.dev ? ', development only' : ''}, <a href={'https://osv.dev/vulnerability/' + encodeURIComponent(f.rule)} target="_blank" rel="noreferrer">{f.rule}</a>{f.fixed ? ', fixed in ' + f.fixed : ''}</small></>;
}

function OverrideChecks({slug, deployment}: {slug: string; deployment: Deployment}) {
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState('');
  const [message, setMessage] = useState('');
  const lock = useLock();
  async function confirm() {
    if (reason.trim() === '') { setMessage('Give a reason. It is recorded in the audit log.'); return; }
    if (!lock.begin()) return;
    setMessage('');
    try {
      const next = await request<Deployment>('/api/projects/' + encodeURIComponent(slug) + '/deployments/' + encodeURIComponent(deployment.id) + '/override-checks', {method: 'POST', body: {reason: reason.trim()}});
      navigation.assign('/console/projects/' + encodeURIComponent(slug) + '/deployments/' + encodeURIComponent(next.id));
    } catch (error) {
      setMessage(failure(error));
      lock.end();
    }
  }
  return <>
    <button type="button" onClick={() => { setMessage(''); setOpen(true); }}>Override checks</button>
    {open ? <ConfirmDialog title="Override checks for this deployment?" confirmLabel="Override and deploy" pending={lock.pending} message={message}
      onConfirm={() => { void confirm(); }} onCancel={() => { setOpen(false); setReason(''); }}>
      <p>This queues commit <code>{deployment.commit_sha.slice(0, 12)}</code> again, past its checks. It covers only this deployment, and the reason is recorded in the audit log.</p>
      <label htmlFor="override-reason">Reason</label>
      <textarea id="override-reason" value={reason} required onChange={event => setReason(event.target.value)}/>
    </ConfirmDialog> : null}
  </>;
}
