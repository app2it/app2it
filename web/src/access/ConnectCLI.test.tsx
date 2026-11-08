import {render, screen} from '@testing-library/react';
import {expect, it} from 'vitest';
import {ConnectCLIPage, platformDomain} from './ConnectCLI';

it('derives the platform domain people log in with', () => {
  expect(platformDomain('api.apps.example.com')).toBe('apps.example.com');
  expect(platformDomain('API.Apps.Example.com')).toBe('apps.example.com');
  expect(platformDomain('control.example.com:8443')).toBe('control.example.com:8443');
});

it('shows this instance\'s login command and the agent setup', () => {
  render(<ConnectCLIPage host="api.apps.example.com" origin="https://api.apps.example.com"/>);
  expect(screen.getByRole('heading', {level: 1, name: 'Connect the CLI'})).toBeTruthy();
  expect(screen.getByText('app2it login apps.example.com')).toBeTruthy();
  expect(screen.getByText(/export APP2IT_API_URL=https:\/\/api\.apps\.example\.com/)).toBeTruthy();
  expect(screen.getAllByRole('button', {name: /Copy command/})).toHaveLength(2);
});
