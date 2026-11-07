import {useRoute} from '../shared/navigation';
import type {UsageRange, UsageReport} from '../api/types';
import {Loading, Problem, useResource} from '../shared/Resource';
import {projectHref} from './tabs';
import {Bars, Card, RangeNav, bytes, count, parseRange, percent, stepLabel, trafficMessage, usd} from '../shared/usage';

export {parseRange};

// ProjectUsage is the project's Usage tab (D91).
export function ProjectUsage({slug, range}: {slug: string; range: UsageRange}) {
  const result = useResource<UsageReport>('/api/projects/' + encodeURIComponent(slug) + '/usage?range=' + range);
  if (result.error) return <Problem error={result.error}/>;
  if (!result.data) return <Loading/>;
  const r = result.data;
  const per = stepLabel[r.step];
  const t = r.traffic;
  return <>
    <RangeNav current={r.range} hrefFor={range => projectHref(slug, 'usage') + '?range=' + range}/>
    <section className="usage-cards" aria-label="Totals">
      {t ? <Card label="Requests" value={count(t.totals.requests)} note={t.totals.requests_next ? `${count(t.totals.requests_next)} on the next release` : undefined}/> : null}
      {t ? <Card label="Error rate (5xx)" value={percent(t.totals.error_rate)} note={`${count(t.totals.errors_5xx)} server errors, ${count(t.totals.errors_4xx)} 4xx`}/> : null}
      {r.people ? <Card label="People" value={count(r.people.distinct)} note="Signed in with app2it"/> : null}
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
    </section> : <p className="notice">People are counted for apps with app2it sign-in.</p>}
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
