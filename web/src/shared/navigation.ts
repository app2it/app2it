import {useSyncExternalStore} from 'react';

// In-app navigation: console pages change without reloading the document, so
// the session bootstrap ("Checking your session…") runs once per tab, not on
// every click. Assigning the current path is a refresh: the page remounts and
// reloads its data.

const event = 'app2it:navigate';
let revision = 0;
let snapshot = {path: location.pathname, search: location.search, revision};

function read() {
  if (snapshot.path !== location.pathname || snapshot.search !== location.search || snapshot.revision !== revision) snapshot = {path: location.pathname, search: location.search, revision};
  return snapshot;
}

function subscribe(onChange: () => void) {
  addEventListener('popstate', onChange);
  addEventListener(event, onChange);
  return () => { removeEventListener('popstate', onChange); removeEventListener(event, onChange); };
}

export function useRoute() {
  return useSyncExternalStore(subscribe, read);
}

export const navigation = {assign(path: string) {
  const target = new URL(path, location.origin);
  if (target.origin !== location.origin || !target.pathname.startsWith('/console')) { location.assign(path); return; }
  if (target.pathname + target.search === location.pathname + location.search) revision++;
  else history.pushState(null, '', target.pathname + target.search + target.hash);
  dispatchEvent(new Event(event));
}};

export function reloadPage() {
  navigation.assign(location.pathname);
}

// consoleLink returns the in-app path for a plain left click on a same-origin
// console link, or undefined when the browser should handle the click (new
// tab or window, download, another site, or anything outside /console).
export function consoleLink(click: MouseEvent): string | undefined {
  if (click.defaultPrevented || click.button !== 0 || click.metaKey || click.ctrlKey || click.shiftKey || click.altKey) return;
  const anchor = (click.target as Element | null)?.closest?.('a[href]');
  if (!(anchor instanceof HTMLAnchorElement) || (anchor.target && anchor.target !== '_self') || anchor.hasAttribute('download')) return;
  const url = new URL(anchor.href, location.origin);
  if (url.origin !== location.origin || !url.pathname.startsWith('/console') || url.pathname.startsWith('/console/assets/')) return;
  return url.pathname + url.search + url.hash;
}
