import {useRoute} from '../shared/navigation';
import type {UsagePoint, UsageRange, UsageReport} from '../api/types';
import {Loading, Problem, useResource} from '../shared/Resource';
import {projectHref} from './tabs';

const ranges: {id: UsageRange; label: string}[] = [
  {id: '24h', label: 'Last 24 hours'}, {id: '7d', label: 'Last 7 days'}, {id: '30d', label: 'Last 30 days'},
];
const stepLabel = {'1h': 'hour', '6h': '6 hours', '1d': 'day'} as const;
const trafficMessage: Record<string, string> = {
  'no deployments yet': 'No live deployment yet.',
  'not configured': 'This installation does not read app metrics.',
  'unavailable': 'Traffic unavailable.',
};

export function parseRange(value: string | null): UsageRange {
  return value === '24h' || value === '30d' ? value : '7d';
}

const count = (n: number) => Math.round(n).toLocaleString('en-US');
const percent = (n: number | null) => n === null ? '—' : n > 0 && n < 0.001 ? '< 0.1%' : `${(n * 100).toFixed(n < 0.1 ? 1 : 0)}%`;
const usd = (n: number) => n < 0.01 && n > 0 ? '< $0.01' : `$${n.toFixed(2)}`;
function bytes(n: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1000 && i < units.length - 1) { n /= 1000; i++; }
  return `${n.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}
function when(iso: string, step: string) {
  const d = new Date(iso);
  return step === '1d'
    ? d.toLocaleDateString('en-US', {month: 'short', day: 'numeric', timeZone: 'UTC'})
    : d.toLocaleString('en-US', {month: 'short', day: 'numeric', hour: 'numeric', timeZone: 'UTC'}) + ' UTC';
}

// Bars is a small inline SVG bar chart with a visually hidden data table.
function Bars({title, points, step, unit}: {title: string; points: UsagePoint[]; step: string; unit: string}) {
  const peak = Math.max(0, ...points.map(p => p.value));
  const total = points.reduce((sum, p) => sum + p.value, 0);
  const max = Math.max(1, peak);
  const w = 100 / Math.max(1, points.length);
  return <figure className="usage-chart">
    <figcaption>{title}</figcaption>
    <svg viewBox="0 0 100 40" preserveAspectRatio="none" aria-hidden="true">
      {points.map((p, i) => <rect key={p.at} x={i * w + w * 0.1} width={w * 0.8} y={40 - (p.value / max) * 38} height={(p.value / max) * 38} className="usage-bar"/>)}
    </svg>
    <p className="usage-summary">Peak {count(peak)}, total {count(total)} {unit}</p>
    <table className="sr-only"><caption>{title}</caption>
      <thead><tr><th scope="col">{step === '1d' ? 'Day' : 'Period'}</th><th scope="col">{unit}</th></tr></thead>
      <tbody>{points.map(p => <tr key={p.at}><th scope="row">{when(p.at, step)}</th><td>{count(p.value)}</td></tr>)}</tbody>
    </table>
  </figure>;
}

function Card({label, value, note}: {label: string; value: string; note?: string}) {
  return <div className="card card-body usage-card"><div className="eyebrow">{label}</div><div className="usage-value">{value}</div>{note ? <small>{note}</small> : null}</div>;
}

// ProjectUsage is the project's Usage tab (D91).
export function ProjectUsage({slug, range}: {slug: string; range: UsageRange}) {
  const result = useResource<UsageReport>('/api/projects/' + encodeURIComponent(slug) + '/usage?range=' + range);
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data) return <Loading/>;
  const r = result.data;
  const per = stepLabel[r.step];
  const t = r.traffic;
  return <>
    <nav className="usage-range" aria-label="Usage range">{ranges.map(item =>
      <a key={item.id} href={projectHref(slug, 'usage') + '?range=' + item.id} aria-current={item.id === r.range ? 'page' : undefined}>{item.label}</a>)}</nav>
    <section className="usage-cards" aria-label="Totals">
      {t ? <Card label="Requests" value={count(t.totals.requests)} note={t.totals.requests_next ? `${count(t.totals.requests_next)} on the next release` : undefined}/> : null}
      {t ? <Card label="Error rate (5xx)" value={percent(t.totals.error_rate)} note={`${count(t.totals.errors_5xx)} server errors, ${count(t.totals.errors_4xx)} 4xx`}/> : null}
      {r.people ? <Card label="People" value={count(r.people.distinct)} note="Signed in with appit"/> : null}
      <Card label="Finished deployments" value={count(r.deploys.count)} note={r.deploys.count ? `${percent(r.deploys.failure_rate)} failed` + (r.deploys.median_build_seconds !== null ? `, median build ${Math.round(r.deploys.median_build_seconds)}s` : '') : undefined}/>
      {r.cost ? <Card label="Estimated cost" value={usd(r.cost.total_usd)} note={`Requests ${usd(r.cost.requests_usd)}, CPU ${usd(r.cost.cpu_usd)}, memory ${usd(r.cost.memory_usd)}`}/> : null}
    </section>
    {t ? <section className="card card-body">
      <h2>Traffic</h2>
      <Bars title={`Requests per ${per}`} points={t.requests} step={r.step} unit="requests"/>
      <Bars title={`Server errors (5xx) per ${per}`} points={t.errors_5xx} step={r.step} unit="errors"/>
      <Bars title={`Client errors (4xx) per ${per}`} points={t.errors_4xx} step={r.step} unit="errors"/>
      <p>CPU per request: {t.totals.cpu_ms_per_request === null ? '—' : `${t.totals.cpu_ms_per_request.toFixed(1)} ms`} · Data served: {bytes(t.totals.bytes_served)}. Response time isn't available: Lambda Web Functions don't publish it.</p>
    </section> : <p className="notice">{trafficMessage[r.traffic_error ?? ''] ?? `Traffic unavailable: ${r.traffic_error ?? 'unknown'}.`}</p>}
    {r.people ? <section className="card card-body">
      <h2>People</h2>
      <Bars title="People per day" points={r.people.daily} step="1d" unit="people"/>
      <p>{r.people.recorded_since ? `Counting started ${new Date(r.people.recorded_since).toLocaleDateString('en-US', {month: 'short', day: 'numeric', year: 'numeric', timeZone: 'UTC'})}.` : 'No one has signed in during this period.'} People are counted per UTC day.</p>
    </section> : <p className="notice">People are counted for apps with appit sign-in.</p>}
    <section className="card card-body">
      <h2>Deployments</h2>
      <Bars title={`Deployments per ${per}`} points={r.deploys.series} step={r.step} unit="deployments"/>
    </section>
    {r.cost ? <section className="card card-body">
      <h2>About the cost estimate</h2>
      <p>{r.cost.estimate_note}</p>
      <p><small>Prices: {r.cost.prices.source}, as of {r.cost.prices.as_of}.</small></p>
    </section> : null}
  </>;
}

// RoutedUsage reads the range from the URL so range links re-render the tab.
export function RoutedUsage({slug}: {slug: string}) {
  const {search} = useRoute();
  return <ProjectUsage slug={slug} range={parseRange(new URLSearchParams(search).get('range'))}/>;
}
