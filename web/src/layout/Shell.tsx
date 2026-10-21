import {useEffect, useRef, useState, type ReactNode} from 'react';
import type {Session} from '../api/types';
import {useSession} from '../auth/session';
import {AccountPage, OrganizationPage, OrgList} from '../access/Accounts';
import {AdminQuotaPage} from '../access/Quota';
import {AccessDenied, AdminActivity, AdminAudit, AdminStatus, AdminUsers} from '../admin/Admin';
import {DeploymentDetail, ProjectOverview, Projects} from '../projects/Projects';
import {consoleLink, navigation as router, useRoute} from '../shared/navigation';

export function navigation(admin: boolean) {
  return [
    {label: 'Projects', href: '/console/'},
    {label: 'Organizations', href: '/console/organizations'},
    {label: 'Account', href: '/console/account'},
    ...(admin ? [
      {label: 'Admin projects', href: '/console/admin/projects'},
      {label: 'Users', href: '/console/admin/users'},
      {label: 'Audit', href: '/console/admin/audit'},
      {label: 'Activity', href: '/console/admin/activity'},
      {label: 'Status', href: '/console/admin/status'},
      {label: 'Quota ceilings', href: '/console/admin/quotas'},
    ] : []),
  ];
}

export function projectPath(path: string): {slug: string; deploymentID?: string} | undefined {
  const project = path.match(/^\/console\/projects\/([^/]+)$/);
  if (project) { try { return {slug: decodeURIComponent(project[1])}; } catch { return; } }
  const deployment = path.match(/^\/console\/projects\/([^/]+)\/deployments\/([^/]+)$/);
  if (!deployment) return;
  try { return {slug: decodeURIComponent(deployment[1]), deploymentID: decodeURIComponent(deployment[2])}; } catch { return; }
}

export function organizationPath(path: string): string | undefined {
  const match = path.match(/^\/console\/organizations\/([^/]+)$/);
  if (!match) return;
  try { return decodeURIComponent(match[1]); } catch { return; }
}

export function adminPath(path: string): 'projects' | 'users' | 'audit' | 'activity' | 'status' | 'quotas' | undefined {
  const match = path.match(/^\/console\/admin\/(projects|users|audit|activity|status|quotas)$/);
  if (!match) return;
  return match[1] as 'projects' | 'users' | 'audit' | 'activity' | 'status' | 'quotas';
}

function adminScreen(kind: NonNullable<ReturnType<typeof adminPath>>) {
  switch (kind) {
    case 'projects': return <Projects admin organization=""/>;
    case 'users': return <AdminUsers/>;
    case 'audit': return <AdminAudit/>;
    case 'activity': return <AdminActivity/>;
    case 'status': return <AdminStatus/>;
    case 'quotas': return <AdminQuotaPage/>;
  }
}

export function Shell({session}: {session: Session}) {
  const {logout} = useSession();
  const [org, setOrg] = useState(session.organizations.length === 1 ? session.organizations[0].id : '');
  const [open, setOpen] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const {path, revision} = useRoute();
  const main = useRef<HTMLElement>(null);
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
  const nav = <><a className="brand" href="/console/"><span className="brandmark" aria-hidden="true">a</span>appit</a><nav aria-label="Main navigation" className="nav-group">{navigation(session.can_administer_platform).map(item => <a key={item.href} href={item.href} aria-current={path === item.href ? 'page' : undefined} className={path === item.href ? 'active' : ''}>{item.label}</a>)}</nav><div className="nav-tail"><div className="user">{session.user.name || session.user.email}</div><button onClick={() => void logout()}>Sign out</button></div></>;
  let page: ReactNode;
  const route = projectPath(path);
  const orgSlug = organizationPath(path);
  const adminKind = adminPath(path);
  if (path === '/console/' || path === '/console' || path === '/console/projects') page = <Projects organization={org} organizations={session.organizations}/>;
  else if (path === '/console/account') page = <AccountPage session={session}/>;
  else if (path === '/console/organizations') page = <OrgList organizations={session.organizations}/>;
  else if (orgSlug) page = <OrganizationPage slug={orgSlug} canAdminister={session.can_administer_platform}/>;
  else if (adminKind) page = session.can_administer_platform ? adminScreen(adminKind) : <AccessDenied/>;
  else if (route?.deploymentID) page = <DeploymentDetail key={org + route.slug + route.deploymentID} slug={route.slug} id={route.deploymentID} organization={org}/>;
  else if (route) page = <ProjectOverview key={org + route.slug} slug={route.slug} organization={org}/>;
  else page = <><h1>Page not found</h1><a href="/console/">Go to projects</a></>;
  return <><a className="skip" href="#main">Skip to content</a><div className="layout"><aside className="sidebar desktop">{nav}</aside><div className="shell"><header className="topbar"><button className="mobile" ref={trigger} onClick={() => setOpen(true)} aria-label="Open navigation">Menu</button><span>Console</span>{session.organizations.length > 1 ? <label>Organization <select aria-label="Organization" value={org} onChange={event => setOrg(event.target.value)}><option value="">All organizations</option>{session.organizations.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label> : session.organizations.length === 1 ? <span>{session.organizations[0].name}</span> : null}</header><main id="main" ref={main} tabIndex={-1} className="content" key={org + ' ' + path + ' ' + revision}>{page}</main></div></div><dialog aria-labelledby="navigation-title" className="drawer" ref={dialog} onCancel={() => setOpen(false)} onClose={() => { setOpen(false); trigger.current?.focus(); }}><h2 id="navigation-title">Navigation</h2><button onClick={() => setOpen(false)} aria-label="Close navigation">Close</button><div className="sidebar">{nav}</div></dialog></>;
}
