// Browser helpers for pages served behind app2it sign-in. When a background
// request's sign-in has lapsed, the edge answers 401
// {"error":"app2it_auth_required"}. Reloading the page signs in again,
// silently while the app2it session lasts.
const reloadMarker = 'appit-auth-reload';
const reloadEvery = 30_000; // milliseconds; never reload in a loop

// app2itFetch is fetch that reloads the page once when sign-in has lapsed.
export async function app2itFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const response = await fetch(input, { credentials: 'same-origin', ...init });
  if (response.status === 401 && (await authRequired(response.clone()))) reloadOnce();
  return response;
}

// logout signs out of this app. The page that follows offers signing out of
// app2it everywhere.
export function logout(): void {
  const form = document.createElement('form');
  form.method = 'POST';
  form.action = '/_app2it/logout';
  document.body.appendChild(form);
  form.submit();
}

async function authRequired(response: Response): Promise<boolean> {
  try {
    const { error } = (await response.json()) as { error?: unknown };
    // An edge from before the rename still sends the earlier code.
    return error === 'app2it_auth_required' || error === 'appit_auth_required';
  } catch {
    return false;
  }
}

function reloadOnce(): void {
  let last = 0;
  try {
    last = Number(sessionStorage.getItem(reloadMarker) ?? 0);
  } catch {
    // Storage may be blocked; reload anyway.
  }
  if (Date.now() - last < reloadEvery) return;
  try {
    sessionStorage.setItem(reloadMarker, String(Date.now()));
  } catch {
    // As above.
  }
  location.reload();
}

/** The name before the rename to app2it. */
export const appitFetch = app2itFetch;
