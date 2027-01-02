import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import previews from './mock.ts';

const user = userEvent.setup();
const GATE = 'http://127.0.0.1:8444';
const ways = ['cookie', 'storage', 'answer', 'wish', 'live', 'parent', 'leave', 'channel', 'worker'];
afterEach(() => { document.querySelectorAll('iframe').forEach((f) => f.remove()); location.hash = ''; });

async function start(params = {}, permissions?: string[]) {
  const s = await mock(previews);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}
const say = (frame: HTMLIFrameElement, data: unknown, origin = GATE) => act(async () => { window.dispatchEvent(new MessageEvent('message', { data, origin, source: frame.contentWindow })); });
const hidden = () => waitFor(() => {
  const f = document.querySelector<HTMLIFrameElement>('body > iframe[aria-hidden]');
  expect(f).toBeTruthy();
  return f!;
});
const page = () => screen.findByTitle<HTMLIFrameElement>('Preview of port 3000');
async function pass() {
  await say(await hidden(), { novaBorder: 'test', results: ways.map((way) => ({ way, crossed: false, detail: 'SecurityError' })) });
}

it('PRV01 T01: shows own ports first, with reach, project and words for the program', async () => {
  await start();
  expect(await screen.findByText('Node.js application')).toBeTruthy();
  expect(screen.getByText('shop')).toBeTruthy();
  expect(screen.getByText('Everybody')).toBeTruthy();
  expect(screen.queryByText('Web server')).toBeNull();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('switch', { name: 'Show 4 more of others' }));
  expect(await screen.findByText('Web server')).toBeTruthy();
  expect(screen.getByText('Program of another person')).toBeTruthy();
});

it('PRV02 T01 PRV04: tests the border once, then shows the page with limits that keep it inside', async () => {
  const { server } = await start({ port: 3000 });
  await pass();
  const f = await page();
  expect(f.getAttribute('src')).toMatch(/^http:\/\/127\.0\.0\.1:8444\/\.nova-gate\/open\//);
  const limits = f.getAttribute('sandbox')!.split(' ');
  expect(limits).toContain('allow-scripts');
  expect(limits.filter((x) => x.includes('top-navigation') || x.includes('escape'))).toEqual([]);
  expect(localStorage.getItem('nova-border')).toBeNull();
  expect(server.log.filter((l) => l.action === 'previews.border.start')).toHaveLength(1);
  expect(await problems(screen.getByRole('textbox', { name: 'Start address' }).parentElement!)).toEqual([]);
});

it('PRV04 T02: believes only the test page, and a crossing switches previews off', async () => {
  const { server } = await start({ tab: 'separation' });
  await user.click(await screen.findByRole('button', { name: 'Test the border now' }));
  const f = await hidden();
  await say(f, { novaBorder: 'test', results: [] }, 'http://127.0.0.1:3000');
  await act(async () => { window.dispatchEvent(new MessageEvent('message', { data: { novaBorder: 'test', results: [] }, origin: GATE, source: window })); });
  expect(server.log.some((l) => l.action === 'previews.border.report')).toBe(false);
  location.hash = '#nova-border-canary-1'; // the page has moved NOVA
  await pass();
  expect(await screen.findByText('A preview could reach NOVA in this setup, so previews are switched off.')).toBeTruthy();
  expect(screen.getByText('Got through')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Switch previews on' })).toBeNull();
});

it('PRV02: a second port asks before it takes the place of the first', async () => {
  const { server } = await start({ port: 3000 });
  await pass();
  await page();
  await server.answer('previews.open', { port: 8000, replace: true }, undefined, undefined, 'http'); // another window took its place
  await user.click(screen.getByRole('button', { name: 'Load again from the start address' }));
  const d = await screen.findByRole('alertdialog', { name: 'Close the preview of port 8000?' });
  await user.click(within(d).getByRole('button', { name: 'Keep the open one' }));
  expect(await screen.findByText('This preview is not open.')).toBeTruthy();
});

it('PRV02: a blocked cookie offers the tab, and foreign messages do nothing', async () => {
  await start({ port: 3000 });
  await pass();
  const f = await page();
  await say(f, { novaPreview: 'blocked' }, 'http://evil.example');
  expect(screen.queryByText('The browser blocks this preview inside NOVA.')).toBeNull();
  await say(f, { novaPreview: 'blocked', port: 3000 });
  expect(await screen.findByText('The browser blocks this preview inside NOVA.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Open in a browser tab' })).toBeTruthy();
});

it('PRV02 T06: closes the preview on the server with the window, and names the tunnel if nothing arrives', async () => {
  const { server, unmount } = await start({ port: 3000 });
  await pass();
  await page();
  server.handle('previews.list', () => []);
  server.handle('ins.connection.get', () => ({ port: 8443, sshPort: 2222, account: 'robin', address: '203.0.113.20' }));
  expect(await screen.findByText('Previews do not reach this browser.', undefined, { timeout: 8000 })).toBeTruthy();
  // This page came through port 3000 of this computer; on the server NOVA has its own.
  expect(await screen.findByText('ssh -L 3000:127.0.0.1:8443 -L 8444:127.0.0.1:8444 -p 2222 robin@203.0.113.20')).toBeTruthy();
  unmount();
  await waitFor(() => expect(server.log.some((l) => l.action === 'previews.close')).toBe(true));
}, 12_000);

it('PRV06 T01 T02: names the holder of a port, stops an own program and never a service', async () => {
  const { server } = await start({ conflict: 3000, project: 'shop' });
  const d = await screen.findByRole('dialog', { name: 'Who has port 3000?' });
  expect(await within(d).findByText('This looks like an earlier start of the same project.')).toBeTruthy();
  expect(within(d).getByRole('button', { name: 'Use port 3001 for this project' })).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Stop node' }));
  await user.click(within(await screen.findByRole('alertdialog', { name: 'Stop node?' })).getByRole('button', { name: 'Stop node' }));
  expect((await screen.findAllByText(/Port 3000 is free/)).length).toBeGreaterThan(0);
  expect(server.log.find((l) => l.action === 'ports.release' && l.confirm)).toMatchObject({ input: { port: 3000, id: 4000, start: 3000, name: 'node' }, confirm: { object: 'node' } });
});

it('PRV06 T02: a port of the system only leads to another port', async () => {
  await start({ conflict: 80 });
  expect(await screen.findByText('Port 80 belongs to the web server.')).toBeTruthy();
  expect(screen.queryByRole('button', { name: /^Stop/ })).toBeNull();
});

it('PRV01 T06: without the right for ports the list does not exist', async () => {
  await start({}, ['previews.open']);
  expect(await screen.findByText('Choose a port or start a project.')).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Ports' })).toBeNull();
});
