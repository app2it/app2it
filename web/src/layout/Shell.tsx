import {useCallback, useEffect, useRef, useState, type ReactNode} from 'react';
import type {Session} from '../api/types';
import {useSession} from '../auth/session';
import {AccountPage, OrganizationPage, OrgList} from '../access/Accounts';
import {ConnectCLIPage} from '../access/ConnectCLI';
import {AdminQuotaPage, UsagePage} from '../access/Quota';
import {AccessDenied, AdminActivity, AdminAudit, AdminUsers} from '../admin/Admin';
import {AdminUsage} from '../usage/Overview';
import {AdminStatus} from '../admin/Status';
import {AdminIdentityPage} from '../admin/Identity';
import {AdminInventory} from '../admin/Inventory';
import {DeploymentDetail, ProjectPage, Projects} from '../projects/Projects';
import {projectHref, projectTabs, tabsFor, type ProjectTab} from '../projects/tabs';
import {consoleLink, navigation as router, useRoute} from '../shared/navigation';
import {Icon, type IconName} from '../shared/Icon';

export interface NavItem {label: string; href: string; icon: IconName; section: 'Workspace' | 'Administration'}

export function navigation(admin: boolean): NavItem[] {
  return [
    {label: 'Projects', href: '/console/', icon: 'grid', section: 'Workspace'},
    {label: 'Organizations', href: '/console/organizations', icon: 'users', section: 'Workspace'},
    {label: 'Account', href: '/console/account', icon: 'settings', section: 'Workspace'},
    {label: 'Connect the CLI', href: '/console/cli', icon: 'code', section: 'Workspace'},
    ...(admin ? [
      {label: 'App inventory', href: '/console/admin/apps', icon: 'grid', section: 'Administration'},
      {label: 'All projects', href: '/console/admin/projects', icon: 'box', section: 'Administration'},
      {label: 'Usage', href: '/console/admin/usage', icon: 'activity', section: 'Administration'},
      {label: 'Users', href: '/console/admin/users', icon: 'users', section: 'Administration'},
      {label: 'Build queue', href: '/console/admin/activity', icon: 'activity', section: 'Administration'},
      {label: 'Audit log', href: '/console/admin/audit', icon: 'file', section: 'Administration'},
      {label: 'Platform status', href: '/console/admin/status', icon: 'activity', section: 'Administration'},
      {label: 'Quota ceilings', href: '/console/admin/quotas', icon: 'shield', section: 'Administration'},
      {label: 'Identity & provisioning', href: '/console/admin/identity', icon: 'key', section: 'Administration'},
    ] as NavItem[] : []),
  ];
}

// currentSection is the navigation entry a path belongs to, so nested pages
// (a project, an organization) keep their section highlighted.
export function currentSection(path: string): string | undefined {
  if (path === '/console' || path === '/console/' || path.startsWith('/console/projects')) return '/console/';
  if (path.startsWith('/console/organizations')) return '/console/organizations';
  if (path === '/console/account') return '/console/account';
  if (path === '/console/cli') return '/console/cli';
  return adminPath(path) ? path : undefined;
}

export function projectPath(path: string): {slug: string; tab: ProjectTab; deploymentID?: string} | undefined {
  const project = path.match(/^\/console\/projects\/([^/]+)(?:\/([a-z]+))?$/);
  if (project) {
    const tab = (project[2] ?? 'overview') as ProjectTab;
    if (!projectTabs.some(item => item.id === tab)) return;
    try { return {slug: decodeURIComponent(project[1]), tab}; } catch { return; }
  }
  const deployment = path.match(/^\/console\/projects\/([^/]+)\/deployments\/([^/]+)$/);
  if (!deployment) return;
  try { return {slug: decodeURIComponent(deployment[1]), tab: 'deployments', deploymentID: decodeURIComponent(deployment[2])}; } catch { return; }
}

export function organizationPath(path: string): string | undefined {
  const match = path.match(/^\/console\/organizations\/([^/]+)$/);
  if (!match) return;
  try { return decodeURIComponent(match[1]); } catch { return; }
}

export function usagePath(path: string): string | undefined {
  const match = path.match(/^\/console\/organizations\/([^/]+)\/usage$/);
  if (!match) return;
  try { return decodeURIComponent(match[1]); } catch { return; }
}

type AdminKind = 'apps' | 'projects' | 'users' | 'audit' | 'activity' | 'status' | 'quotas' | 'identity' | 'usage';

export function adminPath(path: string): AdminKind | undefined {
  const match = path.match(/^\/console\/admin\/(apps|projects|users|audit|activity|status|quotas|identity|usage)$/);
  if (!match) return;
  return match[1] as AdminKind;
}

function adminScreen(kind: AdminKind) {
  switch (kind) {
    case 'apps': return <AdminInventory/>;
    case 'projects': return <Projects admin organization=""/>;
    case 'users': return <AdminUsers/>;
    case 'audit': return <AdminAudit/>;
    case 'activity': return <AdminActivity/>;
    case 'status': return <AdminStatus/>;
    case 'quotas': return <AdminQuotaPage/>;
    case 'identity': return <AdminIdentityPage/>;
    case 'usage': return <AdminUsage/>;
  }
}

function pageTitle(path: string): string {
  const project = projectPath(path);
  if (project) return project.deploymentID ? 'Deployment' : projectTabs.find(item => item.id === project.tab)?.label ?? 'Project';
  if (organizationPath(path)) return 'Organization';
  if (usagePath(path)) return 'Usage & limits';
  const item = navigation(true).find(entry => entry.href === path || (entry.href === '/console/' && (path === '/console' || path === '/console/projects')));
  return item?.label ?? 'Console';
}

function initials(text: string) {
  const words = text.replace(/@.*/, '').split(/[\s._-]+/).filter(Boolean);
  return ((words[0]?.[0] ?? '') + (words[1]?.[0] ?? words[0]?.[1] ?? '')).toUpperCase() || '?';
}

export function Shell({session}: {session: Session}) {
  const {logout} = useSession();
  const [org, setOrg] = useState(session.organizations.length === 1 ? session.organizations[0].id : '');
  const [open, setOpen] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const {path, revision} = useRoute();
  const main = useRef<HTMLElement>(null);
  // The project page reports what it loaded, so the sidebar can show a page's sections.
  const [kinds, setKinds] = useState<Record<string, string>>({});
  const onKind = useCallback((slug: string, kind: string) => setKinds(known => known[slug] === kind ? known : {...known, [slug]: kind}), []);
  const first = useRef(true);
  useEffect(() => { if (open) dialog.current?.showModal(); else dialog.current?.close(); }, [open]);
  useEffect(() => {
    function click(event: MouseEvent) {
      const target = consoleLink(event);
      if (!target) return;
      event.preventDefault();
      router.assign(target);
    }
    document.addEventListener('click', click);
    return () => document.removeEventListener('click', click);
  }, []);
  // After an in-app navigation, start at the top and move focus to the new
  // page, as a document load would, and close the mobile drawer.
  useEffect(() => {
    if (first.current) { first.current = false; return; }
    setOpen(false);
    scrollTo(0, 0);
    main.current?.focus({preventScroll: true});
  }, [path]);

  const admin = session.can_administer_platform;
  const selected = session.organizations.find(item => item.id === org);
  const adminKind = adminPath(path);
  const route = projectPath(path);
  const active = currentSection(path);
  const user = session.user.name || session.user.email;
  const workspace = adminKind
    ? {name: 'Platform', detail: 'Platform administrator'}
    : selected ? {name: selected.name, detail: 'Organization' + (selected.role ? ' · ' + selected.role : '')}
      : {name: session.organizations.length ? 'All organizations' : 'No organization', detail: session.organizations.length + ' organizations'};
  const sections = (['Workspace', 'Administration'] as const).map(section => ({section, items: navigation(admin).filter(item => item.section === section)})).filter(group => group.items.length > 0);

  const nav = <>
    <a className="brand" href="/console/"><span className="brandmark" aria-hidden="true">a</span>app2it</a>
    <div className="workspace"><span className="avatar" aria-hidden="true">{initials(workspace.name)}</span><div><strong>{workspace.name}</strong><small>{workspace.detail}</small></div></div>
    {sections.map(group => <div key={group.section}>
      <p className="nav-title" id={'nav-' + group.section}>{group.section}</p>
      <nav aria-labelledby={'nav-' + group.section} className="nav-group">{group.items.map(item => <a key={item.href} href={item.href} aria-current={active === item.href ? 'page' : undefined} className={active === item.href ? 'active' : ''}><Icon name={item.icon}/>{item.label}</a>)}</nav>
    </div>)}
    {route ? <div>
      <p className="nav-title" id="nav-project">{route.slug}</p>
      <nav aria-labelledby="nav-project" className="nav-group">{tabsFor(kinds[route.slug]).map(tab => <a key={tab.id} href={projectHref(route.slug, tab.id)} aria-current={route.tab === tab.id && !route.deploymentID ? 'page' : undefined} className={route.tab === tab.id ? 'active' : ''}><Icon name={tab.icon}/>{tab.label}</a>)}</nav>
    </div> : null}
    <div className="nav-tail"><div className="user"><span className="avatar" aria-hidden="true">{initials(user)}</span><div>{user}<small>{admin ? 'Platform admin' : session.user.email}</small></div></div><button type="button" onClick={() => void logout()}>Sign out</button></div>
  </>;

  let page: ReactNode;
  const orgSlug = organizationPath(path);
  const usageSlug = usagePath(path);
  if (path === '/console/' || path === '/console' || path === '/console/projects') page = <Projects organization={org} organizations={session.organizations} userID={session.user.id}/>;
  else if (path === '/console/account') page = <AccountPage session={session}/>;
  else if (path === '/console/cli') page = <ConnectCLIPage/>;
  else if (path === '/console/organizations') page = <OrgList organizations={session.organizations}/>;
  else if (orgSlug) page = <OrganizationPage slug={orgSlug} canAdminister={admin}/>;
  else if (usageSlug) page = <UsagePage slug={usageSlug}/>;
  else if (adminKind) page = admin ? adminScreen(adminKind) : <AccessDenied/>;
  else if (route?.deploymentID) page = <DeploymentDetail key={org + route.slug + route.deploymentID} slug={route.slug} id={route.deploymentID} organization={org} onKind={onKind}/>;
  else if (route) page = <ProjectPage key={org + route.slug} slug={route.slug} tab={route.tab} organization={org} onKind={onKind}/>;
  else page = <><h1>Page not found</h1><a href="/console/">Go to projects</a></>;

  return <><a className="skip" href="#main">Skip to content</a><div className="layout"><aside className="sidebar desktop">{nav}</aside><div className="shell">
    <header className="topbar">
      <div className="breadcrumbs">
        <button type="button" className="mobile" ref={trigger} onClick={() => setOpen(true)} aria-label="Open navigation"><Icon name="menu"/>Menu</button>
        <nav aria-label="Breadcrumb"><ol><li>{workspace.name}</li><li aria-current="page"><strong>{pageTitle(path)}</strong></li></ol></nav>
      </div>
      <div className="top-actions">
        {session.organizations.length > 1 ? <label>Organization <select aria-label="Organization" value={org} onChange={event => setOrg(event.target.value)}><option value="">All organizations</option>{session.organizations.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label> : null}
        <span className="top-identity">{admin ? 'Platform admin' : selected?.role === 'owner' ? 'Organization owner' : 'Member'}</span>
        <span className="avatar" aria-hidden="true">{initials(user)}</span>
      </div>
    </header>
    <main id="main" ref={main} tabIndex={-1} className="content" key={org + ' ' + path + ' ' + revision}>{page}</main>
  </div></div>
  <dialog aria-labelledby="navigation-title" className="drawer" ref={dialog} onCancel={() => setOpen(false)} onClose={() => { setOpen(false); trigger.current?.focus(); }}><h2 id="navigation-title">Navigation</h2><button type="button" onClick={() => setOpen(false)} aria-label="Close navigation">Close</button><div className="sidebar">{nav}</div></dialog></>;
}

