import type {Capabilities} from '../api/types';

const ranks = ['none', 'viewer', 'developer', 'maintainer', 'owner'];

export function roleAtLeast(role: string | undefined, min: string) {
  return ranks.indexOf(role ?? '') >= ranks.indexOf(min);
}

export function loadedCapabilities(value: unknown): Capabilities | undefined {
  if (!value || typeof value !== 'object') return;
  const record = value as Record<string, unknown>;
  if (typeof record.databases !== 'boolean') return;
  return {
    databases: record.databases === true,
    github: record.github === true,
    preview_links: record.preview_links === true,
    jobs: record.jobs === true,
    runtime_history: record.runtime_history === true,
  };
}

export function deploymentTarget(target?: string) {
  if (!target || target === 'live') return 'Live';
  if (target === 'next') return 'No traffic';
  if (target === 'preview') return 'Preview';
  return target;
}

export function shortCommit(sha: string) {
  return /^[0-9a-f]{7,}$/i.test(sha) ? sha.slice(0, 7) : sha;
}

export function createdLabel(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toISOString().slice(0, 16).replace('T', ' ') + ' UTC';
}
