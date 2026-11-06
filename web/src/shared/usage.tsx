import type {UsagePoint, UsageRange} from '../api/types';

export const ranges: {id: UsageRange; label: string}[] = [
  {id: '24h', label: 'Last 24 hours'}, {id: '7d', label: 'Last 7 days'}, {id: '30d', label: 'Last 30 days'},
];
export const stepLabel = {'1h': 'hour', '6h': '6 hours', '1d': 'day'} as const;
export function parseRange(value: string | null): UsageRange {
  return value === '24h' || value === '30d' ? value : '7d';
}

export const count = (n: number) => Math.round(n).toLocaleString('en-US');
export const percent = (n: number | null) => n === null ? '—' : n > 0 && n < 0.001 ? '< 0.1%' : `${(n * 100).toFixed(n < 0.1 ? 1 : 0)}%`;
export const usd = (n: number) => n < 0.01 && n > 0 ? '< $0.01' : `$${n.toFixed(2)}`;
export function bytes(n: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1000 && i < units.length - 1) { n /= 1000; i++; }
  return `${n.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}
export function when(iso: string, step: string) {
  const d = new Date(iso);
  return step === '1d'
    ? d.toLocaleDateString('en-US', {month: 'short', day: 'numeric', timeZone: 'UTC'})
    : d.toLocaleString('en-US', {month: 'short', day: 'numeric', hour: 'numeric', timeZone: 'UTC'}) + ' UTC';
}

// Bars is a small inline SVG bar chart with a visually hidden data table.
export function Bars({title, points, step, unit}: {title: string; points: UsagePoint[]; step: string; unit: string}) {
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

export function Card({label, value, note}: {label: string; value: string; note?: string}) {
  return <div className="card card-body usage-card"><div className="eyebrow">{label}</div><div className="usage-value">{value}</div>{note ? <small>{note}</small> : null}</div>;
}

export function RangeNav({current, hrefFor}: {current: UsageRange; hrefFor: (range: UsageRange) => string}) {
  return <nav className="usage-range" aria-label="Usage range">{ranges.map(item =>
    <a key={item.id} href={hrefFor(item.id)} aria-current={item.id === current ? 'page' : undefined}>{item.label}</a>)}</nav>;
}

export const trafficMessage: Record<string, string> = {
  'no deployments yet': 'No live deployment yet.',
  'not configured': 'This installation does not read app metrics.',
  'unavailable': 'Traffic unavailable.',
  'report unavailable': 'Usage report unavailable.',
};
