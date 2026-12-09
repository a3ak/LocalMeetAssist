import test from 'node:test';
import assert from 'node:assert/strict';
import { setup, fakeApi, handshake, config } from './helpers.mjs';

for (const firefox of [false, true]) {
  test(`${firefox ? 'Firefox' : 'Chrome/Edge'}: direct rebind is available without hold and accepts another configured GLOB`, async () => {
    const ctx = await setup({ api: fakeApi({ firefox, tabs: [{ id: 1, url: 'https://meet.google.com/first' }, { id: 2, url: 'https://zoom.us/second', active: true }] }) });
    await handshake(ctx, config({ patterns: ['*meet.google.com/*', '*zoom.us/*'] }), { state: 'recording', owner: true });
    const source = structuredClone(ctx.app.control.data.origin);
    assert.equal((await ctx.app.uiMessage({ kind: 'active-tab' })).canBind, true);
    const result = await ctx.app.uiMessage({ kind: 'select-controller' });
    assert.equal(result.ok, true, result.error);
    assert.equal(ctx.app.control.data.controller.id, 2);
    assert.equal(ctx.app.control.data.controller.glob, '*zoom.us/*');
    assert.deepEqual(ctx.app.control.data.origin, source);
    assert.equal(ctx.app.control.data.switchAt, undefined);
  });
  test(`${firefox ? 'Firefox' : 'Chrome/Edge'}: queued stop prevents stale hold/rebind actions`, async () => {
    const ctx = await setup({ api: fakeApi({ firefox, tabs: [{ id: 1, url: 'https://meet.google.com/first' }] }) });
    await handshake(ctx, config(), { state: 'recording', owner: true });
    const before = structuredClone(ctx.app.control.data.controller);
    ctx.app.command = { kind: 'stop', id: 'pending-stop' };
    for (const kind of ['wait-switch', 'select-controller']) assert.equal((await ctx.app.uiMessage({ kind })).ok, false);
    assert.deepEqual(ctx.app.control.data.controller, before);
    assert.equal(ctx.app.control.data.switchAt, undefined);
  });
  test(`${firefox ? 'Firefox' : 'Chrome/Edge'}: binding is disabled and rejected for a page outside GLOB`, async () => {
    const ctx = await setup({ api: fakeApi({ firefox, tabs: [{ id: 1, url: 'https://meet.google.com/first' }, { id: 2, url: 'https://example.org/', active: true }] }) });
    await handshake(ctx, config(), { state: 'recording', owner: true });
    assert.equal((await ctx.app.uiMessage({ kind: 'active-tab' })).canBind, false);
    const before = structuredClone(ctx.app.control.data.controller);
    const result = await ctx.app.uiMessage({ kind: 'select-controller' });
    assert.equal(result.ok, false);
    assert.match(result.error, /GLOB/);
    assert.deepEqual(ctx.app.control.data.controller, before);
  });
}
