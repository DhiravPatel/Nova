import { render, type RenderResult } from '@testing-library/react';
import axe from 'axe-core';
import { act, Suspense, useState, type ReactElement, type ReactNode } from 'react';
import { loadTexts, registerTexts } from '@/i18n';
import { desktopMock, MockServer, type MockApi } from '@/mock';
import type { AppDef } from '@/sdk';
import { accessDialog } from '@/sdk/access.ts';
import { clearCache } from '@/sdk/cache.ts';
import { live } from '@/sdk/live.ts';
import { me } from '@/sdk/me.ts';
import { notices } from '@/sdk/notices.ts';
import { questions } from '@/sdk/questions.ts';
import { session } from '@/sdk/session.ts';
import { setTransport } from '@/sdk/transport.ts';
import { shortcuts, WindowContext, type Params, type WindowHandle } from '@/sdk/window.ts';
import { Notices, Questions } from '@/shell/Hosts.tsx';
export { around } from '@/sdk/here.ts';

/** A fresh invented server with a signed-in Owner and a connected live channel. Call it at the start of a test. */
export async function mock(...parts: ((api: MockApi) => void)[]): Promise<MockServer> {
  live.stop();
  clearCache();
  questions.set([]);
  accessDialog.set(null);
  notices.set([]);
  const server = new MockServer();
  server.delayMs = 0;
  desktopMock(server);
  parts.forEach((p) => p(server));
  setTransport(server.transport);
  me.set(structuredClone(server.me));
  session.set({ state: 'in', hello: server.hello });
  await act(async () => {
    live.start();
    for (let i = 0; i < 50 && live.state.get().phase !== 'live'; i++) await new Promise((r) => setTimeout(r, 2));
  });
  return server;
}

/** Takes rights away for a test: only these permissions remain. */
export function onlyPermissions(server: MockServer, permissions: string[]): void {
  server.me.permissions = permissions;
  me.set(structuredClone(server.me));
}

/** Draws something inside a window, together with questions and notices. */
export function renderIn(ui: ReactNode, o: { params?: Params; handle?: Partial<WindowHandle> } = {}): RenderResult & { params(): Params } {
  let now = o.params ?? {};
  function Frame() {
    const [params, set] = useState(now);
    now = params;
    const [fixed] = useState(() => ({
      setParams: (p: Params) => set((old) => Object.fromEntries(Object.entries({ ...old, ...p }).filter(([, v]) => v !== undefined && v !== ''))),
      setTitle() {}, setUnsaved() {}, close() {},
    }));
    const h: WindowHandle = { id: 'test', app: 'test', visible: true, active: true, phone: false, ...fixed, ...o.handle, params };
    return <WindowContext value={h}><Suspense fallback={null}>{ui}</Suspense><Questions /><Notices /></WindowContext>;
  }
  return Object.assign(render(<Frame />), { params: () => now });
}

/** Draws a whole application: renderApp(app, { params: { path: '/srv' } }). Call mock(appMock) before. */
export async function renderApp(app: AppDef, o: { params?: Params; handle?: Partial<WindowHandle>; texts?: unknown } = {}): Promise<ReturnType<typeof renderIn>> {
  if (o.texts) registerTexts(app.id, app.module, o.texts, () => Promise.resolve(o.texts));
  const [m] = await Promise.all([app.component.load(), loadTexts(app.id)]);
  let r!: ReturnType<typeof renderIn>;
  await act(async () => {
    r = renderIn(<m.default />, o);
  });
  return r;
}

/** Runs a shortcut of the application in the test, for example pressShortcut('mod+s'). The desktop, which listens to the keys, is not there. */
export function pressShortcut(keys: string): void {
  const s = shortcuts.get().find((x) => x.keys === keys);
  if (!s) throw new Error(`There is no shortcut ${keys}.`);
  act(() => s.run());
}

/** Problems for people who use aids; expect(await problems()).toEqual([]). Contrast needs a real browser and is checked by Playwright. */
export async function problems(el: Element = document.body): Promise<string[]> {
  const r = await axe.run(el, { rules: { 'color-contrast': { enabled: false }, region: { enabled: false }, 'page-has-heading-one': { enabled: false }, 'landmark-one-main': { enabled: false } } });
  return r.violations.map((v) => `${v.id}: ${v.help} – ${v.nodes.map((n) => n.html.slice(0, 160)).join(' | ')}`);
}
/** Jobs and notifications as the desktop follows them, for applications that show the progress of jobs. Returns the end. */
export { startFeeds } from '@/shell/feeds.ts';
/** For what an application does with the desktop and with notices. */
export { setDesktop } from '@/sdk/apps.ts';
export { notices } from '@/sdk/notices.ts';
export type { ReactElement };
