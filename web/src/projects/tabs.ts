import type {IconName} from '../shared/Icon';

// Project sections (approved mockup): each is a tab on the project page and
// an entry in the sidebar's project section.
export type ProjectTab = 'overview' | 'deployments' | 'logs' | 'usage' | 'previews' | 'environment' | 'database' | 'jobs' | 'access' | 'settings';

export const projectTabs: {id: ProjectTab; label: string; icon: IconName}[] = [
  {id: 'overview', label: 'Overview', icon: 'box'},
  {id: 'deployments', label: 'Deployments', icon: 'branch'},
  {id: 'logs', label: 'Logs', icon: 'code'},
  {id: 'usage', label: 'Usage', icon: 'activity'},
  {id: 'previews', label: 'Previews', icon: 'globe'},
  {id: 'environment', label: 'Environment', icon: 'file'},
  {id: 'database', label: 'Database', icon: 'database'},
  {id: 'jobs', label: 'Jobs', icon: 'clock'},
  {id: 'access', label: 'Access', icon: 'shield'},
  {id: 'settings', label: 'Settings', icon: 'settings'},
];

// pageTabs are the sections of a single page, which has nothing to build or run.
export const pageTabs: typeof projectTabs = [
  {id: 'overview', label: 'Overview', icon: 'file'},
  {id: 'deployments', label: 'Versions', icon: 'branch'},
  {id: 'access', label: 'Access', icon: 'shield'},
];

export function tabsFor(kind?: string) { return kind === 'page' ? pageTabs : projectTabs; }

export function projectHref(slug: string, tab: ProjectTab = 'overview') {
  return '/console/projects/' + encodeURIComponent(slug) + (tab === 'overview' ? '' : '/' + tab);
}
