import {cleanup, render, screen} from '@testing-library/react';
import {afterEach, expect, it} from 'vitest';
import {LiveCheckNotice, LiveCheckSummary} from './LiveCheck';
import type {LiveCheck} from '../api/types';

afterEach(cleanup);
const finding = {file: 'package-lock.json', line: 0, rule: 'GHSA-1', package: 'lodash', version: '4.17.15', severity: 'critical', fixed: '4.17.21', found_at: '2027-01-14T23:30:00Z'};
const failed: LiveCheck = {status: 'failed', checked_at: '2027-01-15T00:00:00Z', findings: [finding, {...finding, package: 'evil', severity: 'malicious', fixed: undefined, rule: 'MAL-1'}]};

it('names each package, the version to update to and when it was found', () => {
  render(<LiveCheckNotice check={failed}/>);
  const items = screen.getAllByRole('listitem').map(item => item.textContent);
  expect(items[0]).toBe('lodash 4.17.15 has a critical vulnerability (GHSA-1), found January 14, 2027. Update to 4.17.21 or later.');
  expect(items[1]).toContain('is a known malicious package (MAL-1)');
  expect(items[1]).toContain('Remove it');
  expect(screen.getByRole('link', {name: 'GHSA-1'}).getAttribute('href')).toBe('https://osv.dev/vulnerability/GHSA-1');
});

it('shows no notice without a serious finding', () => {
  for (const status of ['off', 'not_live', 'waiting', 'passed', 'not_run']) {
    const {container} = render(<LiveCheckNotice check={{status}}/>);
    expect(container.innerHTML).toBe('');
  }
});

it('never says that an unchecked app has no problems', () => {
  const cases: [LiveCheck, string][] = [
    [{status: 'passed', checked_at: '2027-01-15T00:00:00Z'}, 'No serious problems, checked'],
    [{status: 'waiting', message: 'It is tried again every day.'}, 'Not checked yetIt is tried again every day.'],
    [{status: 'waiting', overdue_since: '2027-01-10T00:00:00Z'}, 'No result since January 10, 2027'],
    [{status: 'not_run', message: 'there is no package-lock.json'}, "Can't be checked: there is no package-lock.json"],
  ];
  for (const [check, text] of cases) {
    const {container} = render(<LiveCheckSummary check={check}/>);
    expect(container.textContent).toContain(text);
    if (check.status !== 'passed') expect(container.textContent).not.toContain('No serious problems');
    cleanup();
  }
});
