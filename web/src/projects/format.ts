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

// ago is a short relative time, such as "12 minutes ago".
export function ago(value: string, now = Date.now()) {
  const then = new Date(value).getTime();
  if (Number.isNaN(then)) return value;
  const minutes = Math.round((now - then) / 60000);
  if (minutes < 1) return 'just now';
  if (minutes < 60) return minutes + (minutes === 1 ? ' minute ago' : ' minutes ago');
  const hours = Math.round(minutes / 60);
  if (hours < 24) return hours + (hours === 1 ? ' hour ago' : ' hours ago');
  const days = Math.round(hours / 24);
  return days === 1 ? 'Yesterday' : days + ' days ago';
}

// duration formats the time between two timestamps, such as "2m 14s".
export function duration(start?: string, end?: string) {
  if (!start || !end) return '';
  const seconds = Math.round((new Date(end).getTime() - new Date(start).getTime()) / 1000);
  if (!Number.isFinite(seconds) || seconds < 0) return '';
  return seconds < 60 ? seconds + 's' : Math.floor(seconds / 60) + 'm ' + (seconds % 60) + 's';
}

// statusTone picks the badge color for a deployment status.
export function statusTone(status?: string) {
  switch (status) {
    case 'READY': return 'good';
    case 'FAILED': return 'bad';
    case 'QUEUED': case 'BUILDING': case 'DEPLOYING': return 'warn';
    default: return '';
  }
}

export function statusLabel(status?: string) {
  if (!status) return 'No deployment';
  return status.charAt(0) + status.slice(1).toLowerCase();
}
