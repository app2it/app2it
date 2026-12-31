import {act, cleanup, fireEvent, render, screen, waitFor, within} from '@testing-library/react';
import {afterEach, beforeEach, expect, it, vi} from 'vitest';
import {TasksPanel} from './TasksPanel';
import {setCSRF} from '../api/client';

const now = new Date('2026-12-28T12:00:00Z');
const backfill = {name: 'backfill', trigger: 'manual', path: '/tasks/backfill', timeout_seconds: 900, progress: true};
const migrate = {name: 'migrate', trigger: 'deploy', path: '/tasks/migrate', timeout_seconds: 60};
const running = {id: 'trun_1', task: 'backfill', trigger: 'manual', started_by_email: 'ana@example.com', started_at: '2026-12-28T11:59:50Z', output: 'fixed 100\n'};
const failed = {...running, id: 'trun_0', branch: 'fix', finished_at: '2026-12-28T12:00:02Z', error: 'the app answered 500', output: '<b>no table</b>', output_dropped: 2048};

const json = (body: unknown, status = 200) => new Response(status === 204 ? null : JSON.stringify(body), {status, headers: {'Content-Type': 'application/json'}});
function serve(answers: unknown[], post: () => Response = () => json({id: 'trun_1'}, 202)) {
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

it('shows tasks, who ran them and why one failed, without buttons for a viewer', async () => {
  serve([{tasks: [backfill, migrate], runs: [failed], latest: []}]);
  render(<TasksPanel slug="shop" role="viewer"/>);
  const tasks = within(await screen.findByRole('table', {name: 'Tasks'}));
  expect(tasks.getByRole('row', {name: /backfill/}).textContent).toContain('By handUp to 15 minutesNever');
  expect(tasks.getByRole('row', {name: /migrate/}).textContent).toContain('On deploy, or by hand');
  const run = within(screen.getByRole('table', {name: 'Task runs'})).getByRole('row', {name: /backfill/});
  for (const text of ['On the preview of fix', 'ana@example.com', 'Failed', 'the app answered 500', '<b>no table</b>', 'The first 2,048 bytes']) expect(run.textContent).toContain(text);
  expect(screen.queryAllByRole('button')).toHaveLength(0);
});

it('runs a task, shows its answer as it arrives, and cancels it', async () => {
  const more = {...running, output: 'fixed 100\nfixed 200\n'};
  const cancelled = {...more, finished_at: '2026-12-28T12:00:09Z', error: 'cancelled'};
  const state = (run: object) => ({tasks: [backfill], runs: [run], latest: [run]});
  let answer = json({id: 'trun_1'}, 202);
  const calls = serve([{tasks: [backfill], runs: [], latest: []}, state(running), state(more), state(more), state(more), state(cancelled)], () => answer);
  render(<TasksPanel slug="shop" role="builder"/>);
  fireEvent.click(await screen.findByRole('button', {name: 'Run task backfill'}));
  expect(await screen.findByText(/fixed 100/)).toBeTruthy();
  expect((screen.getByRole('button', {name: 'Run task backfill'}) as HTMLButtonElement).disabled).toBe(true);
  for (let i = 0; i < 4 && !screen.queryByText(/fixed 200/); i++) await act(async () => { vi.advanceTimersByTime(1_000); });
  expect(screen.getByText(/fixed 200/)).toBeTruthy();
  answer = json(null, 204);
  fireEvent.click(screen.getByRole('button', {name: 'Cancel backfill'}));
  await waitFor(() => expect(calls.filter(c => c.method === 'POST').map(c => c.url)).toEqual(['/api/projects/shop/tasks/backfill/run', '/api/projects/shop/task-runs/trun_1/cancel']));
  for (let i = 0; i < 12 && screen.queryAllByText('Failed').length === 0; i++) await act(async () => { vi.advanceTimersByTime(1_000); });
  expect(screen.getAllByText('Failed')).toHaveLength(2);
  expect(screen.queryByRole('button', {name: 'Cancel backfill'})).toBeNull();
});

it('says why a run was refused', async () => {
  serve([{tasks: [backfill], runs: [], latest: []}], () => json({error: 'backfill is still running'}, 409));
  render(<TasksPanel slug="shop" role="builder"/>);
  fireEvent.click(await screen.findByRole('button', {name: 'Run task backfill'}));
  expect((await screen.findByRole('alert')).textContent).toBe('backfill is still running');
});

it('explains an empty list', async () => {
  serve([{tasks: [], runs: [], latest: []}]);
  render(<TasksPanel slug="shop" role="owner"/>);
  expect(await screen.findByText(/No tasks in the live release/)).toBeTruthy();
});
