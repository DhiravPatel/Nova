import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { registerTexts } from '@/i18n';
import { desktopMock, MockServer } from '@/mock';
import demo from '@/mock/apps/demo/index.ts';
import texts from '@/mock/apps/demo/en.json';
import demoMock from '@/mock/apps/demo/mock.ts';
import { defineApp, lazy } from '@/sdk';
import { clearCache } from '@/sdk/cache.ts';
import { NovaFault } from '@/sdk/fault.ts';
import { live } from '@/sdk/live.ts';
import { defaultLook, look } from '@/sdk/look.ts';
import { me } from '@/sdk/me.ts';
import { notices } from '@/sdk/notices.ts';
import { session } from '@/sdk/session.ts';
import { setTransport } from '@/sdk/transport.ts';
import { problems } from '@/testing';
import { fromHash, toHash } from './address.ts';
import { closeWin, desk, emptyDesk, openWindow, pack, place, setPins, snap, unpack, unsaved, type Win } from './desk.ts';
import { interrupts, isQuiet, marksOf, sharing, silentFor, type Notification } from './feeds.ts';
import { distance, near, score } from './match.ts';
import { panel, searchOpen } from './panels.ts';
import { registerApp } from './registry.ts';
import { Root } from './Root.tsx';

registerTexts('demo', 'DEM', texts, () => Promise.resolve(texts));
registerApp(demo);
let fails = true;
const broken = defineApp({ ...demo, id: 'broken', module: 'BRK', many: false, permission: 'files.read', commands: [], opens: {}, component: lazy(() => (fails ? Promise.reject(new Error('gone')) : Promise.resolve({ default: () => <p>it works</p> }))) });
registerTexts('broken', 'BRK', { app: { title: 'Broken' } }, () => Promise.resolve({ app: { title: 'Broken' } }));
registerApp(broken);
const crash = defineApp({ ...broken, id: 'crash', module: 'CRS', component: lazy(() => Promise.resolve({ default: () => { throw new Error('bang'); } })) });
registerTexts('crash', 'CRS', { app: { title: 'Crash' } }, () => Promise.resolve({ app: { title: 'Crash' } }));
registerApp(crash);

const user = userEvent.setup();
let server: MockServer;
let desktop: ReturnType<typeof desktopMock>;
const win = (o: Partial<Win> = {}): Win => ({ id: 'a', app: 'demo', params: {}, title: '', rect: { x: 100, y: 50, w: 800, h: 500, aw: 1400, ah: 800 }, mode: 'free', min: false, ...o });

beforeEach(() => {
  live.stop();
  clearCache();
  me.set(null);
  session.set({ state: 'starting', hello: null });
  desk.set(emptyDesk);
  look.set(defaultLook);
  notices.set([]);
  panel.set(null);
  searchOpen.set(false);
  unsaved.clear();
  sharing.set(false);
  history.replaceState(null, '', '/');
  server = new MockServer();
  server.delayMs = 0;
  desktop = desktopMock(server);
  demoMock(server);
  setTransport(server.transport);
  fails = true;
});
afterEach(() => live.stop());
const start = async () => {
  render(<Root />);
  await screen.findByRole('button', { name: 'All applications' });
  await screen.findByText(/Your desktop is empty|Services/);
};

describe('layout', () => {
  it('DSK-01-T05: pulls windows into a smaller area and keeps their old place', () => {
    const w = win();
    expect(place(w, { w: 700, h: 400 })).toEqual({ x: 0, y: 0, w: 700, h: 400 });
    expect(place(w, { w: 1400, h: 800 })).toEqual({ x: 100, y: 50, w: 800, h: 500 });
  });
  it('snaps to halves, then thirds', () => {
    act(() => void openWindow('demo'));
    me.set(server.me);
    openWindow('demo');
    const { id } = desk.get().windows[0]!;
    const modes = [1, 2, 3].map(() => { snap(id, 'left'); return desk.get().windows[0]!.mode; });
    expect(modes).toEqual(['left', 'left6', 'left3']);
  });
  it('reads a damaged layout without breaking', () => {
    me.set(server.me);
    expect(unpack(null)).toBeNull();
    expect(unpack({ v: 2 })).toBeNull();
    const r = unpack({ v: 1, desk: { windows: [win(), { id: 'b', app: 'unknown', rect: {} }, 7], stack: ['zz', 'a', 'a'], pins: [{ app: 'later' }, 'x'] } })!;
    expect(r.desk.windows.map((w) => w.id)).toEqual(['a']);
    expect(r.desk.stack).toEqual(['a']);
    expect(r.desk.pins).toEqual([{ app: 'later' }]);
  });
  it('writes and reads addresses', () => {
    const p = { path: '/srv/a b', hidden: true, sort: { by: 'name' } };
    expect(fromHash(toHash('files', p))).toEqual({ app: 'files', params: p });
    expect(fromHash('#/files?x~=%7Bbad')).toEqual({ app: 'files', params: {} });
    expect(fromHash('')).toBeNull();
  });
});

describe('small decisions', () => {
  const n = (o: Partial<Notification>): Notification => ({ id: 'x', at: '', severity: 'info', kind: 'news', module: 'FIL', title: '', count: 1, read: false, ...o });
  it('DSK-07: only errors, requests and own jobs interrupt', () => {
    expect([n({}), n({ severity: 'warning' }), n({ severity: 'error' }), n({ kind: 'request' }), n({ kind: 'job' }), n({ severity: 'error', settledAt: 'x' })].map(interrupts)).toEqual([false, false, true, true, true, false]);
    sharing.set(true);
    expect(interrupts(n({ severity: 'critical' }))).toBe(false);
  });
  it('knows quiet hours across midnight', () => {
    const q = { from: '22:00', to: '07:00' };
    const at = (h: number) => isQuiet(q, new Date(2026, 0, 1, h));
    expect([at(23), at(3), at(7), at(12)]).toEqual([true, true, false, false]);
  });
  it('DSK-03: marks come from jobs and notifications', () => {
    const j = server.job({ id: '1', feature: 'FIL-07' });
    expect(marksOf('FIL', [n({ severity: 'error' })], new Map([['1', j]]))).toEqual({ running: true, unread: 1, attention: true });
    expect(marksOf('TRM', [n({})], new Map([['1', j]]))).toEqual({ running: false, unread: 0, attention: false });
    expect(silentFor({ ...j, startedAt: new Date(0).toISOString() }, 0, 100_000)).toBe(100_000);
    expect(silentFor({ ...j, startedAt: new Date(0).toISOString() }, 95_000, 100_000)).toBe(0);
  });
  it('DSK-04: ranks and corrects', () => {
    expect(score('fil', 'Files')).toBeGreaterThan(score('fil', 'My files'));
    expect(score('files my', 'My files')).toBeGreaterThan(0.5);
    expect(score('xyz', 'Files')).toBe(0);
    expect(distance('ngnix', 'nginx')).toBe(1);
    expect(near('trminal', ['Files', 'Terminal'])).toBe('Terminal');
  });
});

describe('desktop', () => {
  it('starts empty, opens an application from the dock and stores the layout', async () => {
    await start();
    expect(document.title).toContain('web-1 (Production)');
    act(() => setPins(() => [{ app: 'demo' }]));
    await user.click(screen.getByRole('button', { name: /^Demo/ }));
    const w = await screen.findByRole('region', { name: 'Demo: Services' });
    expect(within(w).getByText('Production')).toBeTruthy();
    expect(await within(w).findByText('12,000 services')).toBeTruthy();
    await waitFor(() => expect(server.log.some((l) => l.action === 'desktop.layout.set')).toBe(true), { timeout: 3000 });
    expect(await problems()).toEqual([]);
  });
  it('DSK-01-T02 and T03: a fault stays in its window', async () => {
    const e = vi.spyOn(console, 'error').mockImplementation(() => {});
    await start();
    act(() => { openWindow('broken'); openWindow('crash'); });
    expect(await screen.findByText('This window could not open.')).toBeTruthy();
    expect(await screen.findByText('This window ran into a problem.')).toBeTruthy();
    fails = false;
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByText('it works')).toBeTruthy();
    e.mockRestore();
  });
  it('DSK-01-T06: asks once about unsaved text', async () => {
    await start();
    act(() => void openWindow('demo'));
    const { id } = desk.get().windows[0]!;
    const save = vi.fn(() => Promise.resolve());
    unsaved.set(id, { name: 'index.html', save });
    let p!: Promise<boolean>;
    act(() => void (p = closeWin(id)));
    await user.click(await screen.findByRole('button', { name: 'Keep window open' }));
    expect(await p).toBe(false);
    act(() => void (p = closeWin(id)));
    expect(await screen.findByRole('alertdialog', { name: 'Keep your changes in index.html?' })).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Save and close' }));
    expect(await p).toBe(true);
    expect(save).toHaveBeenCalledTimes(1);
    expect(desk.get().windows).toEqual([]);
  });
  it('DSK-03-T04: a pin without the right disappears and comes back', async () => {
    await start();
    act(() => setPins(() => [{ app: 'broken' }, { app: 'demo' }]));
    expect(screen.getByRole('button', { name: 'Broken' })).toBeTruthy();
    act(() => me.set({ ...server.me, permissions: [] }));
    expect(screen.queryByRole('button', { name: 'Broken' })).toBeNull();
    expect(openWindow('broken')).toBe(false);
    act(() => me.set(server.me));
    expect(screen.getByRole('button', { name: 'Broken' })).toBeTruthy();
    expect(pack().desk.pins).toHaveLength(2);
  });
  it('DSK-04: finds applications, actions and objects, and corrects typing', async () => {
    await start();
    await user.keyboard('{Control>}k{/Control}');
    const box = await screen.findByRole('combobox');
    await user.type(box, 'nginx');
    expect(await screen.findByRole('option', { name: /nginx\.conf/ })).toBeTruthy();
    await user.clear(box);
    await user.type(box, 'ngnix');
    await user.click(await screen.findByRole('button', { name: 'Did you mean “nginx”?' }));
    expect(await screen.findByRole('option', { name: /nginx\.conf/ })).toBeTruthy();
    await user.clear(box);
    await user.type(box, 'form elem{Enter}');
    expect(await screen.findByRole('region', { name: 'Demo: Forms' })).toBeTruthy();
  });
  it('DSK-04: works without the action on the server', async () => {
    server.handle('search.query', () => server.need(undefined));
    await start();
    act(() => searchOpen.set('all'));
    await user.type(await screen.findByRole('combobox'), 'demo');
    expect(await screen.findByRole('option', { name: /^Demo\s*Application/ })).toBeTruthy();
    expect(screen.queryByText(/could not be searched/)).toBeNull();
  });
  it('DSK-07: shows errors at once, keeps the rest for the list, hides contents while sharing', async () => {
    await start();
    act(() => { desktop.notify({ id: 'a', severity: 'error', title: 'Shop is down' }); desktop.notify({ id: 'b', title: 'Quiet news' }); });
    expect(await screen.findByText('Shop is down')).toBeTruthy();
    expect(screen.queryByText('Quiet news')).toBeNull();
    await user.keyboard('{Alt>}n{/Alt}');
    expect(await screen.findByText('Quiet news')).toBeTruthy();
    expect(screen.getByText('This was already handled by Sam.')).toBeTruthy();
    expect(await problems()).toEqual([]);
    act(() => sharing.set(true));
    expect(screen.queryByText('Quiet news')).toBeNull();
    expect(screen.getByText('4 unread notifications')).toBeTruthy();
  });
  it('DSK-08: shows jobs with an honest state', async () => {
    await start();
    act(() => void server.job({ id: 'j', title: 'Copy files', total: 10, done: 4, unit: 'files', state: 'running' }));
    await user.keyboard('{Alt>}j{/Alt}');
    expect((await screen.findByRole('progressbar', { name: 'Copy files' })).getAttribute('aria-valuenow')).toBe('40');
    await user.click(screen.getByRole('button', { name: 'Stop job' }));
    expect(await screen.findByText('What is finished so far stays.')).toBeTruthy();
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Stop job' }));
    expect(await screen.findByText(/It will stop after it/)).toBeTruthy();
  });
  it('DSK-11: marks the server for everybody and offers undo', async () => {
    server.me.server = { ...server.me.server, label: 'test', production: false, colour: 'teal' };
    await start();
    await user.click(screen.getByRole('button', { name: /web-1/ }));
    await user.click(await screen.findByRole('radio', { name: /Production/ }));
    await user.click(screen.getByRole('button', { name: 'Save mark' }));
    expect(await screen.findByText('Before this server goes into production')).toBeTruthy();
    await waitFor(() => expect(me.get()!.server.production).toBe(true));
    await user.click(screen.getByRole('button', { name: 'Close list' }));
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(me.get()!.server.label).toBe('test'));
  });
  it('SVC-13: tells everybody that the server is about to restart, who wants it and why', async () => {
    await start();
    act(() => server.emit('server.restarting', { kind: 'server', id: 'server', name: 'web-1' }, { action: 'restart', person: 'Kim', reason: 'New kernel', seconds: 20 }));
    expect(await screen.findByText('This server restarts in 20 seconds. Save your work.')).toBeTruthy();
    expect(screen.getByText('Kim: New kernel')).toBeTruthy();
  });
  it('STO-04: a full disk stands on every page until there is room, and at the sign-in', async () => {
    await start();
    expect(screen.queryByText('A disk of this server is full.')).toBeNull();
    server.hello = { ...server.hello, diskFull: true };
    act(() => server.emit('disk.emergency', { kind: 'disk', id: '1', name: '/' }));
    expect(await screen.findByText('A disk of this server is full.')).toBeTruthy();
    server.hello = { ...server.hello, diskFull: false };
    act(() => server.emit('disk.cleaned', { kind: 'disk', id: '1', name: '/' }));
    await waitFor(() => expect(screen.queryByText('A disk of this server is full.')).toBeNull());
    cleanup();
    live.stop();
    server.hello = { ...server.hello, diskFull: true, signedIn: false };
    session.set({ state: 'starting', hello: null });
    render(<Root />);
    expect(await screen.findByText(/Signing in still works/)).toBeTruthy();
  });

  it('keeps the desktop behind the sign-in page', async () => {
    await start();
    act(() => void openWindow('demo', { tab: 'forms' }));
    const name = await screen.findByLabelText('Name of the project');
    await user.type(name, 'my-shop');
    act(() => server.endSession());
    expect(await screen.findByText('Your session has ended')).toBeTruthy();
    server.hello = { ...server.hello, signedIn: true };
    const { completeSignIn } = await import('@/sdk');
    await act(completeSignIn);
    expect(screen.queryByText('Your session has ended')).toBeNull();
    expect(screen.getByLabelText<HTMLInputElement>('Name of the project').value).toBe('my-shop');
  });
});

describe('IAM-07: the lock screen', () => {
  const lock = async () => {
    await start();
    act(() => void openWindow('demo', { path: '/srv/very-secret-name' }));
    await screen.findAllByText(/Services/);
    await user.keyboard('{Control>}{Shift>}{l}{/Shift}{/Control}');
    await screen.findByText('The screen is locked');
  };
  it('T01: takes everything out of the page and brings it back', async () => {
    await lock();
    expect(document.body.innerHTML).not.toMatch(/Secret|very-secret|Services/);
    expect(screen.queryByRole('button', { name: 'All applications' })).toBeNull();
    expect([me.get(), desk.get().windows.length, notices.get().length, location.hash]).toEqual([null, 0, 0, '']);
    expect(live.state.get().phase).toBe('idle');
    expect(document.title).toBe('Locked');
    expect(await problems()).toEqual([]);
    await user.type(await screen.findByLabelText('Code from your authenticator app'), '123 456');
    await user.click(screen.getByRole('button', { name: 'Unlock' }));
    await screen.findByRole('button', { name: 'All applications' });
    await waitFor(() => expect(desk.get().windows[0]?.params).toMatchObject({ path: '/srv/very-secret-name' }));
  });
  it('E2: three failures lead to the sign-in page', async () => {
    await lock();
    for (let i = 2; i >= 0; i--) {
      await user.type(await screen.findByLabelText('Code from your authenticator app'), '000000');
      await user.click(screen.getByRole('button', { name: 'Unlock' }));
      if (i) await screen.findByText(i === 1 ? 'One attempt is left.' : `${i} attempts are left.`);
    }
    expect(await screen.findByText('Too many attempts. Please sign in again.')).toBeTruthy();
  });
  it('E1: says that the session has ended meanwhile', async () => {
    await lock();
    server.handle('iam.unlock', () => { server.hello = { ...server.hello, signedIn: false }; throw new NovaFault({ code: 'SIGNED-OUT', message: 'You are signed out.', status: 401 }); });
    await user.type(await screen.findByLabelText('Code from your authenticator app'), '123456');
    await user.click(screen.getByRole('button', { name: 'Unlock' }));
    expect(await screen.findByText('Your session has ended. Sign in to get your windows back.')).toBeTruthy();
  });
  it('T02: follows the server and the time without activity', async () => {
    await start();
    act(() => server.lock('idle'));
    await screen.findByText('The screen is locked');
    await user.type(await screen.findByLabelText('Code from your authenticator app'), '123456');
    await user.click(screen.getByRole('button', { name: 'Unlock' }));
    await screen.findByRole('button', { name: 'All applications' });
    const later = Date.now() + 61_000;
    act(() => me.set((m) => m && { ...m, session: { ...m.session, lock: 60 } }));
    vi.spyOn(Date, 'now').mockImplementation(() => later);
    act(() => void document.dispatchEvent(new Event('visibilitychange')));
    await screen.findByText('The screen is locked');
    vi.restoreAllMocks();
    await user.type(await screen.findByLabelText('Code from your authenticator app'), '123456');
    await user.click(screen.getByRole('button', { name: 'Unlock' }));
    await screen.findByRole('button', { name: 'All applications' });
  });
  it('IAM-08: warns two minutes before the end, and one click stays', async () => {
    await start();
    act(() => me.set((m) => m && { ...m, session: { ...m.session, idle: 100 } }));
    act(() => void document.dispatchEvent(new Event('visibilitychange')));
    expect(await screen.findByText('You will be signed out in 2 minutes.')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Stay signed in' }));
    await waitFor(() => expect(server.log.some((l) => l.action === 'iam.active')).toBe(true));
  });
});
