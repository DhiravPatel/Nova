import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { registerTexts } from '@/i18n';
import { desktopMock, MockServer } from '@/mock';
import demo from '@/mock/apps/demo/index.ts';
import texts from '@/mock/apps/demo/en.json';
import demoMock from '@/mock/apps/demo/mock.ts';
import { clearCache } from '@/sdk/cache.ts';
import { NovaFault } from '@/sdk/fault.ts';
import { live } from '@/sdk/live.ts';
import { defaultLook, look, setOwnDevice, sharedLook, takeLook } from '@/sdk/look.ts';
import { defineApp, lazy } from '@/sdk';
import { me } from '@/sdk/me.ts';
import { notices } from '@/sdk/notices.ts';
import { session } from '@/sdk/session.ts';
import { setTransport } from '@/sdk/transport.ts';
import { problems } from '@/testing';
import { place } from './continue.ts';
import { area, desk, emptyDesk, openWindow, pack, unpack } from './desk.ts';
import { commands, ids, keysFrom, keysOf, problemOf } from './keymap.ts';
import { goneThings, linkProblem, serverMark, strip } from './links.ts';
import { damaged } from './persist.ts';
import { registerApp } from './registry.ts';
import { Root } from './Root.tsx';
import { addSpace, emptyBin, everywhere, goSpace, moveToSpace, openProjectSpace, removeSpace, restoreSpace, templateOf, untie, windowsIn } from './spaces.ts';

const user = userEvent.setup();
let server: MockServer;
let desktop: ReturnType<typeof desktopMock>;
registerTexts('demo', 'DEM', texts, () => Promise.resolve(texts));
registerApp(demo);
const Thing = () => <p>A thing</p>;
registerTexts('thing', 'THG', { name: 'Things', go: 'Look at all' }, () => Promise.resolve({ name: 'Things', go: 'Look at all' }));
registerApp(defineApp({ id: 'thing', module: 'THG', title: 'name', icon: demo.icon, group: 'work', phone: 'none', component: lazy(() => Promise.resolve({ default: Thing })), opens: { thing: (o) => ({ id: o.id }) }, commands: [{ id: 'all', title: 'go', params: {} }] }));

beforeEach(() => {
  cleanup();
  clearCache();
  localStorage.clear();
  sessionStorage.clear();
  desk.set(emptyDesk);
  look.set(defaultLook);
  notices.set([]);
  me.set(null);
  place.set({ state: 'mine', device: '', since: '' });
  damaged.set(false);
  linkProblem.set(null);
  goneThings.set({});
  session.set({ state: 'starting', hello: null });
  history.replaceState(null, '', '/');
  server = new MockServer();
  server.delayMs = 0;
  desktop = desktopMock(server);
  demoMock(server);
  setTransport(server.transport);
});
afterEach(() => { setOwnDevice(false); live.stop(); });
const start = async () => {
  render(<Root />);
  await screen.findByRole('button', { name: 'All applications' });
  await screen.findByText(/Your desktop is empty|Services/);
};
const sets = () => server.log.filter((l) => l.action === 'desktop.layout.set').length;

describe('workspaces', () => {
  beforeEach(() => me.set(server.me));
  it('DSK-05-T01 and T03 keep windows apart, unless one is shown everywhere', () => {
    openWindow('demo');
    const a = desk.get().windows[0]!.id;
    const first = desk.get().space;
    const second = addSpace({ name: 'Shop' })!;
    const names = (id: string) => windowsIn(desk.get(), desk.get().spaces.find((s) => s.id === id)!).map((w) => w.id);
    expect([names(first), names(second)]).toEqual([[a], []]);
    goSpace(first);
    everywhere(a);
    expect(names(second)).toEqual([a]);
    everywhere(a);
    moveToSpace(a, second);
    expect([names(first), names(second)]).toEqual([[], [a]]);
  });
  it('removing keeps the windows for seven days', async () => {
    const id = addSpace({ name: 'Shop' })!;
    openWindow('demo');
    await removeSpace(id);
    expect([desk.get().spaces.length, desk.get().windows.length, desk.get().bin.length]).toEqual([1, 0, 1]);
    const stored = JSON.parse(JSON.stringify(pack())) as { desk: { bin: { at: number }[] } };
    expect(unpack(stored)!.desk.bin).toHaveLength(1);
    stored.desk.bin[0]!.at = Date.now() - 8 * 86_400_000;
    expect(unpack(stored)!.desk.bin).toHaveLength(0);
    restoreSpace(id);
    expect([desk.get().space, desk.get().windows.length, desk.get().bin.length]).toEqual([id, 1, 0]);
    await removeSpace(id);
    emptyBin();
    expect(desk.get().bin).toEqual([]);
    await removeSpace(desk.get().space); // the last one stays
    expect(desk.get().spaces).toHaveLength(1);
  });
  it('DSK-05-T02 becomes an ordinary one when its project is gone', () => {
    addSpace({ name: '', project: { id: 'p1', name: 'Shop' } });
    untie('p1');
    expect(desk.get().spaces.at(-1)).toMatchObject({ name: 'Shop' });
    expect(desk.get().spaces.at(-1)!.project).toBeUndefined();
    expect(notices.get().at(-1)!.text).toBe('This workspace belonged to a project that no longer exists.');
  });
  it('DSK-05-T04 gives a copy of the standard workspace, and believes nothing in it', async () => {
    const rect = { x: 40, y: 40, w: 700, h: 460, aw: 1280, ah: 700 };
    server.handle('desktop.workspace.get', () => ({ workspace: { name: 'x', windows: [{ id: 'a', app: 'demo', params: { tab: 'forms' }, rect, mode: 'free' }, { id: 'b', app: 'nothing', params: {}, rect }, 7] } }));
    await openProjectSpace({ id: 'p1', name: 'Shop' });
    const d = desk.get();
    expect(d.windows).toHaveLength(1);
    expect(d.windows[0]).toMatchObject({ app: 'demo', params: { tab: 'forms' }, space: d.space });
    expect(d.windows[0]!.id).not.toBe('a');
    await openProjectSpace({ id: 'p1', name: 'Shop' });
    expect(desk.get().spaces).toHaveLength(2); // the one that is there
    expect(templateOf(desk.get()).windows[0]).not.toHaveProperty('space');
  });
});

describe('stored arrangements', () => {
  beforeEach(() => me.set(server.me));
  it('DSK-06 reads whatever comes without falling over', () => {
    const odd = [undefined, null, 1, 'x', [], {}, { id: 1 }, NaN, -5, { x: 'a' }];
    for (const a of odd) for (const b of odd) {
      for (const k of ['windows', 'stack', 'pins', 'spaces', 'space', 'bin', 'sizes', 'used', 'recent']) {
        const l = unpack({ v: 1, desk: { windows: [], [k]: Array.isArray(a) ? [b] : a }, look: { [k]: b, theme: a, grid: b } });
        if (l) expect(l.desk.spaces.some((s) => s.id === l.desk.space)).toBe(true);
      }
    }
    expect(unpack({ v: 2, desk: { windows: [] } })).toBeNull();
    expect(unpack({ v: 1, desk: { windows: 'broken' } })).toBeNull();
    expect(unpack({ v: 1, desk: { windows: [3, {}] } })).toBeNull();
  });
  it('DSK-06 another device takes over: this page stops writing, and goes on when asked', async () => {
    await start();
    act(() => desktop.elsewhere('Firefox on Linux'));
    await screen.findByText(/Your desktop continues on Firefox on Linux/);
    const n = sets();
    act(() => void openWindow('demo'));
    await new Promise((r) => setTimeout(r, 1000));
    expect(sets()).toBe(n);
    expect(await problems()).toEqual([]);
    await user.click(screen.getByRole('button', { name: 'Continue here' }));
    await waitFor(() => expect(screen.queryByText(/Your desktop continues on/)).toBeNull());
    expect(server.log.some((l) => l.action === 'desktop.take')).toBe(true);
    expect(place.get().state).toBe('mine');
  });
  it('DSK-06 a new start of Core does not forget which page is open', async () => {
    let n = 0;
    let last: { end(): void } | undefined;
    server.stream('desktop.continue', (_, c) => { n++; last = c; c.send({ mine: true }); });
    await start();
    await waitFor(() => expect(n).toBe(1));
    act(() => last!.end());
    await waitFor(() => expect(n).toBe(2), { timeout: 5000 });
  });
  it('DSK-06 keeps both: this tab has its own windows and never writes over the others', async () => {
    desktop.elsewhere('Safari on iPhone');
    await start();
    const d = await screen.findByRole('dialog', { name: 'Continue on this device?' });
    await user.click(within(d).getByRole('button', { name: 'Keep both' }));
    act(() => void openWindow('demo'));
    await new Promise((r) => setTimeout(r, 1000));
    expect(sets()).toBe(0);
    expect(sessionStorage.getItem('nova.desk')).toContain('"demo"');
  });
  it('DSK-06 a refused save tells that the desktop is elsewhere', async () => {
    await start();
    server.handle('desktop.layout.set', () => { throw new NovaFault({ code: 'DSK-ELSEWHERE', message: 'Your desktop continues on another device.', status: 409 }); });
    act(() => void openWindow('demo'));
    await waitFor(() => expect(place.get().state).toBe('left'), { timeout: 3000 });
  });
  it('DSK-10 a difference of this device is not sent to the others', () => {
    takeLook({ theme: 'light', gap: 4 });
    setOwnDevice(true);
    look.set((l) => ({ ...l, theme: 'dark', gap: 12 }));
    expect(sharedLook()).toMatchObject({ theme: 'light', gap: 12 });
    setOwnDevice(false);
    expect(look.get().theme).toBe('light');
  });
});

describe('shortcuts', () => {
  const press = (o: KeyboardEventInit) => keysFrom(new KeyboardEvent('keydown', o));
  it('DSK-14-T02 and T03 refuse what the browser keeps and what is taken, and offer a free one', () => {
    const p = problemOf('mod+w', 'quick');
    expect(p?.kind).toBe('reserved');
    expect(problemOf((p as { free: string }).free, 'quick')).toBeNull();
    expect(problemOf('alt+w', 'quick')).toEqual({ kind: 'taken', by: 'close' });
    expect(problemOf('alt+w', 'close')).toBeNull();
    expect(problemOf('ctrl+shift+Escape', 'quick')).toEqual({ kind: 'fixed' });
    expect(problemOf('x', 'quick')).toEqual({ kind: 'weak' });
  });
  it('DSK-14-T04 follows the printed letter', () => {
    expect(press({ key: 'z', code: 'KeyY', altKey: true })).toBe('alt+z'); // a German keyboard
    expect(press({ key: 'Ω', code: 'KeyZ', altKey: true })).toBe('alt+z'); // Option on a Mac writes signs
    expect(press({ key: 'ц', code: 'KeyW', altKey: true })).toBe('alt+w');
    expect(press({ key: 'Alt', code: 'AltLeft', altKey: true })).toBeNull();
  });
  it('no set gives one combination to two actions, and none uses a reserved one', () => {
    for (const preset of ['nova', 'editor', 'minimal'] as const) for (const id of ids) {
      const k = keysOf(id, { preset, keys: {} });
      if (k && k !== commands[id] ) expect(problemOf(k, id, { preset, keys: {} }), `${preset} ${id}`).toBeNull();
      if (k) expect(problemOf(k, id, { preset, keys: {} })?.kind, `${preset} ${id}`).not.toBe('taken');
    }
  });
});

describe('links', () => {
  it('DSK-16-T05 explains a link to another server', async () => {
    await start();
    await waitFor(() => expect(serverMark.get()).toBe('mock-server'));
    expect(strip('#/demo?tab=forms&~=abc%3Ashop-1')).toEqual({ clean: '#/demo?tab=forms', server: { id: 'abc', name: 'shop-1' } });
    act(() => { history.replaceState(null, '', '/#/demo?~=abc%3Ashop-1'); dispatchEvent(new PopStateEvent('popstate')); dispatchEvent(new HashChangeEvent('hashchange')); });
    const d = await screen.findByRole('dialog', { name: 'This link belongs to another server.' });
    expect(d.textContent).toContain('shop-1');
    expect(await problems()).toEqual([]);
    expect(desk.get().windows).toEqual([]);
  });
  it('DSK-16-T02 says who deleted what a link points at, and leads to its history', async () => {
    history.replaceState(null, '', '/#/thing?id=deleted');
    render(<Root />);
    expect(await screen.findByText(/This item was deleted on .* by Sam\./)).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('SET-06-T04 offers to switch a module on again', async () => {
    server.me = { ...server.me, permissions: [...server.me.permissions, 'server.modules'], server: { ...server.me.server, off: ['THG'] } };
    let on: unknown;
    server.handle('settings.modules.set', (i: unknown) => { on = i; server.me = { ...server.me, server: { ...server.me.server, off: [] } }; return { before: { THG: 'off' } }; });
    history.replaceState(null, '', '/#/thing?id=x');
    render(<Root />);
    await screen.findByRole('dialog', { name: 'Things is switched off on this server.' });
    await user.click(screen.getByRole('button', { name: 'Switch it on' }));
    expect(await screen.findByText('A thing')).toBeTruthy();
    expect(on).toEqual({ states: { THG: 'on' } });
  });
  it('DSK-13-T02 says that a view needs a larger screen, and sends the link', async () => {
    const wide = globalThis.matchMedia;
    globalThis.matchMedia = ((q: string) => ({ matches: /width/.test(q), media: q, addEventListener() {}, removeEventListener() {} })) as unknown as typeof matchMedia;
    const was = area.get();
    const narrow = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(375);
    try {
      history.replaceState(null, '', '/#/thing?id=x');
      render(<Root />);
      await user.click(await screen.findByRole('button', { name: 'Send link to my computer' }));
      await waitFor(() => expect(server.log.find((l) => l.action === 'desktop.link.send')?.input).toMatchObject({ link: '#/thing?id=x' }));
      expect(screen.queryByText('A thing')).toBeNull();
    } finally {
      globalThis.matchMedia = wide;
      narrow.mockRestore();
      area.set(was);
    }
  });
});
