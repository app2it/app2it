import { test } from 'node:test';
import assert from 'node:assert/strict';
import { app2itFetch } from '../dist/browser.js';

// An edge from before the rename still answers with the earlier error code.
for (const code of ['app2it_auth_required', 'appit_auth_required']) {
  test(`app2itFetch reloads the page once on ${code}`, async (t) => {
    let reloads = 0;
    const stored = new Map();
    const set = (name, value) => {
      const had = Object.getOwnPropertyDescriptor(globalThis, name);
      Object.defineProperty(globalThis, name, { value, configurable: true, writable: true });
      t.after(() => {
        if (had) Object.defineProperty(globalThis, name, had);
        else delete globalThis[name];
      });
    };
    set('fetch', async () => new Response(JSON.stringify({ error: code }), { status: 401 }));
    set('location', { reload: () => { reloads += 1; } });
    set('sessionStorage', {
      getItem: (k) => stored.get(k) ?? null,
      setItem: (k, v) => stored.set(k, v),
    });

    const first = await app2itFetch('/data');
    assert.equal(first.status, 401);
    assert.equal(reloads, 1);

    await app2itFetch('/data');
    assert.equal(reloads, 1, 'never reloads in a loop');
  });
}
