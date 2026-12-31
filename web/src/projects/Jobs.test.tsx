import {act, cleanup, fireEvent, render, screen, waitFor, within} from '@testing-library/react';
import {afterEach, beforeEach, expect, it, vi} from 'vitest';
import {JobsPanel} from './Jobs';
import {setCSRF} from '../api/client';

const now = new Date('2026-12-28T12:00:00Z');
const nightly = {name: 'nightly', schedule: '0 3 * * *', path: '/jobs/report', timeout_seconds: 300, next_run: '2026-12-29T03:00:00Z'};
const sync = {name: 'sync', schedule: '*/5 * * * *', path: '/jobs/sync', timeout_seconds: 45, next_run: '2026-12-28T12:05:00Z'};
const ok = {id: 'run_1', job: 'sync', trigger: 'schedule', started_at: '2026-12-28T11:55:00Z', finished_at: '2026-12-28T11:55:00.240Z', http_status: 204};
const failed = {id: 'run_0', job: 'nightly', trigger: 'schedule', started_at: '2026-12-28T03:00:00Z', finished_at: '2026-12-28T03:01:15Z', http_status: 500, error: '<h1>\n  no database\n</h1>'};
const cut = {id: 'run_2', job: 'sync', trigger: 'manual', started_at: '2026-12-28T11:50:00Z', finished_at: '2026-12-28T11:50:45Z', error: "no answer within the job's timeout of 45s"};
const running = {id: 'run_3', job: 'sync', trigger: 'manual', started_at: '2026-12-28T11:59:50Z'};

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), {status, headers: {'Content-Type': 'application/json'}});
// serve answers each GET with the next of answers, repeating the last.
function serve(answers: unknown[], post: () => Response = () => json({id: 'run_3'}, 202)) {
  const calls: {method: string; url: string}[] = [];
  let i = 0;
  vi.stubGlobal('fetch', vi.fn(async (path: string, init?: RequestInit) => {
    calls.push({method: init?.method ?? 'GET', url: String(path)});
    return init?.method === 'POST' ? post() : json(answers[Math.min(i++, answers.length - 1)]);
  }));
  return calls;
}
beforeEach(() => { vi.useFakeTimers({shouldAdvanceTime: true, now}); setCSRF('token'); });
afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks(); });

it('shows schedules, last results and why a run failed', async () => {
  // The nightly run is no longer among the recent runs.
  serve([{jobs: [nightly, sync], runs: [ok, cut], latest: [failed, ok]}]);
  render(<JobsPanel slug="shop" role="viewer" canRun/>);
  const jobs = within(await screen.findByRole('table', {name: 'Scheduled jobs'}));
  const row = jobs.getByRole('row', {name: /nightly/});
  for (const text of ['/jobs/report', '0 3 * * *', 'Up to 5 minutes', '2026-12-29 03:00 UTC', 'Failed (HTTP 500)', '9 hours ago']) expect(row.textContent).toContain(text);
  expect(jobs.getByRole('row', {name: /sync/}).textContent).toContain('Up to 45 seconds');
  const runs = within(screen.getByRole('table', {name: 'Recent runs'})).getAllByRole('row');
  expect(runs[1]?.textContent).toContain('On schedule');
  expect(runs[1]?.textContent).toContain('240ms');
  expect(runs[1]?.textContent).toContain('Succeeded (HTTP 204)');
  expect(runs[2]?.textContent).toContain('Run by hand');
  expect(runs[2]?.textContent).toContain("45sFailedno answer within the job's timeout of 45s");
  expect(screen.queryByRole('button', {name: /Run job/})).toBeNull(); // viewers can't
});

it('shows an app answer as text, on one line', async () => {
  serve([{jobs: [nightly], runs: [failed], latest: [failed]}]);
  render(<JobsPanel slug="shop" role="viewer" canRun/>);
  expect(await screen.findByText('<h1> no database </h1>')).toBeTruthy();
});

it('runs a job and follows it until it finishes', async () => {
  const done = {...running, finished_at: '2026-12-28T12:00:04Z', http_status: 204};
  const calls = serve([{jobs: [sync], runs: [], latest: []}, {jobs: [sync], runs: [running], latest: [running]}, {jobs: [sync], runs: [done], latest: [done]}]);
  render(<JobsPanel slug="shop" role="builder" canRun/>);
  expect(await screen.findByText('Never')).toBeTruthy();
  expect(screen.getByText('No runs yet.')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', {name: 'Run job sync'}));
  expect(await screen.findAllByText('Running')).toHaveLength(2);
  expect(screen.getByText('Started sync')).toBeTruthy();
  expect(calls.filter(c => c.method === 'POST').map(c => c.url)).toEqual(['/api/projects/shop/jobs/sync/run']);
  // Within a few seconds, not the idle 30: the page refreshes faster while a run is open.
  for (let i = 0; i < 12 && screen.queryAllByText('Succeeded (HTTP 204)').length === 0; i++) await act(async () => { vi.advanceTimersByTime(1_000); });
  expect(screen.getAllByText('Succeeded (HTTP 204)')).toHaveLength(2);
  // Finished: back to the slower refresh. One faster one may already be due.
  const count = calls.length;
  for (let i = 0; i < 16; i++) await act(async () => { vi.advanceTimersByTime(1_000); });
  expect(calls.length).toBeLessThanOrEqual(count + 1);
});

it('keeps the page when a run is refused or a refresh fails', async () => {
  serve([{jobs: [sync], runs: [ok], latest: [ok]}], () => json({error: 'the previous run of this job is still going'}, 409));
  render(<JobsPanel slug="shop" role="builder" canRun/>);
  fireEvent.click(await screen.findByRole('button', {name: 'Run job sync'}));
  expect((await screen.findByRole('alert')).textContent).toBe('the previous run of this job is still going');
  await waitFor(() => expect((screen.getByRole('button', {name: 'Run job sync'}) as HTMLButtonElement).disabled).toBe(false));
  vi.stubGlobal('fetch', vi.fn(async () => json({error: 'down'}, 503)));
  await act(async () => { vi.advanceTimersByTime(30_000); });
  expect(await screen.findByText(/Could not refresh/)).toBeTruthy();
  expect(screen.getByRole('table', {name: 'Recent runs'})).toBeTruthy();
});

it('filters the runs by job', async () => {
  const calls = serve([{jobs: [nightly, sync], runs: [ok], latest: [failed, ok]}, {jobs: [nightly, sync], runs: [failed], latest: [failed, ok]}]);
  render(<JobsPanel slug="shop" role="viewer" canRun/>);
  fireEvent.change(await screen.findByLabelText('Job'), {target: {value: 'nightly'}});
  await waitFor(() => expect(calls.at(-1)?.url).toBe('/api/projects/shop/jobs?job=nightly'));
  await waitFor(() => expect(within(screen.getByRole('table', {name: 'Recent runs'})).queryByRole('row', {name: /sync/})).toBeNull());
});

it('does not refresh a hidden page, and explains an empty one', async () => {
  const calls = serve([{jobs: [], runs: [], latest: []}]);
  render(<JobsPanel slug="shop" role="owner" canRun={false}/>);
  expect(await screen.findByText(/No jobs in the live release/)).toBeTruthy();
  expect(screen.getByText('This installation does not run jobs.')).toBeTruthy();
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden');
  await act(async () => { vi.advanceTimersByTime(60_000); });
  expect(calls).toHaveLength(1);
});

it('says that a job was skipped, not that it failed', async () => {
  serve([{jobs: [sync], runs: [{...ok, http_status: undefined, error: 'skipped: the app is disabled'}]}]);
  render(<JobsPanel slug="shop" role="viewer" canRun/>);
  const run = within(await screen.findByRole('table', {name: 'Recent runs'})).getAllByRole('row')[1];
  expect(run?.textContent).toContain('Skipped');
  expect(run?.textContent).not.toContain('Failed');
});
