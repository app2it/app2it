import type {LiveCheck, LiveFinding} from '../api/types';
import {useResource} from '../shared/Resource';
import {ago, createdLabel} from './format';

const day = (iso: string) => new Date(iso).toLocaleDateString('en-US', {month: 'long', day: 'numeric', year: 'numeric', timeZone: 'UTC'});

// useLiveCheck loads the daily check of a live app's packages.
export function useLiveCheck(slug: string) {
  return useResource<LiveCheck>('/api/projects/' + encodeURIComponent(slug) + '/checks');
}

// LiveCheckNotice names the serious problems in the packages of a live app.
export function LiveCheckNotice({check}: {check?: LiveCheck}) {
  const findings = check?.status === 'failed' ? check.findings ?? [] : [];
  if (findings.length === 0) return null;
  return <section className="notice warn" aria-labelledby="live-check-title"><div>
    <h2 id="live-check-title">The live app has packages with serious problems</h2>
    <ul className="findings">{findings.map((f, i) => <li key={i}><Finding finding={f}/></li>)}</ul>
    <p>app2it doesn't stop the app. Update your lockfile, commit it and deploy again.</p>
  </div></section>;
}

function Finding({finding: f}: {finding: LiveFinding}) {
  const malicious = f.severity === 'malicious';
  return <><code>{f.package} {f.version}</code> {malicious ? 'is a known malicious package' : 'has a critical vulnerability'} (<a href={'https://osv.dev/vulnerability/' + encodeURIComponent(f.rule)} target="_blank" rel="noreferrer">{f.rule}</a>), found {day(f.found_at)}. {malicious ? 'Remove it, and replace any secrets on computers that installed it.' : f.fixed ? 'Update to ' + f.fixed + ' or later.' : null}</>;
}

// LiveCheckSummary is the check's line in the project's details.
export function LiveCheckSummary({check, error}: {check?: LiveCheck; error?: Error}) {
  if (error) return <>The daily check couldn't be loaded</>;
  if (!check) return <>Loading…</>;
  const checked = check.checked_at ? <time dateTime={check.checked_at} title={createdLabel(check.checked_at)}>{ago(check.checked_at)}</time> : null;
  const late = check.overdue_since ? <small>No result since {day(check.overdue_since)}. Tell your platform team.</small> : null;
  switch (check.status) {
    case 'passed': return <>No serious problems, checked {checked}{late}</>;
    case 'failed': return <><span className="badge warn">Serious problems</span> checked {checked}{late}</>;
    case 'not_run': return <>Can't be checked: {check.message}{late}</>;
    default: return <>Not checked yet{check.message ? <small>{check.message}</small> : null}{late}</>;
  }
}
