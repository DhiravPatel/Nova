import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { defineMock } from '@/mock';
import { wish } from '@/sdk';
import { mock, onlyPermissions, problems, renderApp, setDesktop } from '@/testing';
import texts from './en.json';
import { example, languages } from './examples.ts';
import app from './index.ts';
import apiMock from './mock.ts';
import { rows } from './schema.ts';

const user = userEvent.setup();
const services = defineMock(({ handle }) => {
  handle('services.list', () => [{ id: 'nginx.service', state: 'running' }]);
  handle('services.restart', ({ id }, c) => { c.confirm('Disrupt', String(id)); return { state: 'running' }; });
  handle('secrets.save', () => ({}));
});
afterEach(() => vi.unstubAllGlobals());

it.each([{}, { function: 'services.restart' }, { function: 'logs.search' }, { tab: 'recent' }, { tab: 'uses' }])('has no problems for aids with %o', async (params) => {
  await mock(apiMock);
  await renderApp(app, { texts, params });
  await screen.findAllByRole('tab');
  if ('function' in params) await screen.findByRole('button', { name: 'Send' });
  expect(await problems()).toEqual([]);
});

it('API-01-T01: search by purpose, choose a real object, send, and see the narrowest token', async () => {
  const server = await mock(apiMock, services);
  const open = vi.fn(() => true);
  setDesktop({ open, app: () => undefined, apps: () => [], pin() {} });
  await renderApp(app, { texts });
  await user.type(await screen.findByLabelText(texts.search), 'restart service');
  await waitFor(() => expect(screen.queryByText('logs.search')).toBeNull());
  await user.click(await screen.findByRole('button', { name: /^services\.restart/ }));
  await user.type(await screen.findByLabelText(/^id/), 'ngi');
  await user.click(await screen.findByRole('option', { name: /nginx/ }));
  await user.click(screen.getByRole('button', { name: 'Send' }));
  // The usual question appears here as well.
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Send it' }));
  expect((await screen.findByRole('region', { name: 'Answer' })).textContent).toContain('"running"');
  expect(server.log.filter((l) => l.action === 'services.restart').at(-1)!.input).toEqual({ id: 'nginx.service' });
  expect(await screen.findByText('This needs the right to start, stop and restart services.')).toBeTruthy(); // API-01-E1
  await user.click(screen.getByRole('button', { name: 'Create such a token' }));
  expect(open).toHaveBeenCalledWith('account', { tab: 'tokens', open: 'token', rights: [{ permission: 'services.control', scope: { kind: 'service', id: 'nginx.service', name: 'nginx' } }] }, undefined);
});

it('API-01-T02: names the missing right before and after', async () => {
  const server = await mock(apiMock);
  onlyPermissions(server, []);
  await renderApp(app, { texts, params: { function: 'containers.remove' } });
  expect(await screen.findByText('You do not have the right for this.')).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: 'Send' }));
  expect(await screen.findByText('This needs the right to remove containers.')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Create such a token' })).toBeNull();
});

it('API-01-T03, API-07: marks trials and endings with the successor, and says who uses them', async () => {
  await mock(apiMock);
  const a = await renderApp(app, { texts, params: { function: 'logs.search' } });
  expect(await screen.findByText('This function is on trial.')).toBeTruthy();
  a.unmount();
  await renderApp(app, { texts, params: { tab: 'uses' } });
  expect((await screen.findAllByText('Build system')).length).toBeGreaterThan(0);
  expect(screen.getAllByText(/Use services\.restart instead\./).length).toBeGreaterThan(0);
  expect(screen.getAllByText('Night check').length).toBeGreaterThan(0);
  expect(screen.getByText('services.kick')).toBeTruthy();
});

it('API-01-T04: what was done on the screen is open and filled in, without its secrets', async () => {
  await mock(apiMock, services);
  await wish('services.restart', { id: 'ssh.service', seconds: 5, token: 'very-secret' }, { confirm: { object: 'ssh.service' } });
  await wish('services.list', {});
  const a = await renderApp(app, { texts, params: { tab: 'recent' } });
  const list = await screen.findByRole('list', { name: 'What you just did' });
  expect(within(list).queryByText('services.list')).toBeNull(); // a mere look is no example
  await user.click(within(list).getAllByRole('button')[0]!);
  expect((await screen.findByLabelText<HTMLInputElement>(/^id/)).value).toBe('ssh.service');
  expect(screen.getByText(/Secrets and long texts are not filled in/)).toBeTruthy();
  expect(document.body.textContent).not.toContain('very-secret');
  expect(JSON.stringify(a.params())).not.toContain('very-secret');
});

it('API-01-T05: with a token it goes as a program, never with the sign-in of this browser', async () => {
  const server = await mock(apiMock, services);
  await renderApp(app, { texts, params: { function: 'services.list' } });
  const answers = [{ status: 403, body: { error: { code: 'NO-PERMISSION', message: 'You cannot do this.', status: 403 } } }, { status: 200, body: { data: [] } }];
  const sent = vi.fn<(url: string, init: RequestInit) => Promise<Response>>(() => { const a = answers.shift()!; return Promise.resolve(new Response(JSON.stringify(a.body), { status: a.status })); });
  vi.stubGlobal('fetch', sent);
  await user.click(await screen.findByRole('radio', { name: 'An access token' }));
  expect(screen.getByRole('button', { name: 'Send' }).getAttribute('aria-disabled') ?? String(screen.getByRole<HTMLButtonElement>('button', { name: 'Send' }).disabled)).toBe('true');
  await user.type(screen.getByLabelText(/^Access token/), 'nova_abc');
  await user.click(screen.getByRole('button', { name: 'Send' }));
  expect(await screen.findByText('You cannot do this.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Send' }));
  expect((await screen.findByRole('region', { name: 'Answer' })).textContent).toContain('[]');
  const [url, init] = sent.mock.calls[0]!;
  expect(url).toBe('/api/v1/wish/services.list');
  expect(init.credentials).toBe('omit');
  expect((init.headers as Record<string, string>)['Authorization']).toBe('Bearer nova_abc');
  expect(server.log.some((l) => l.action === 'services.list')).toBe(false);
  expect(screen.getByRole('region', { name: 'As a program' }).textContent).not.toContain('nova_abc');
});

it('examples keep hostile values inside of their quotes', () => {
  const nasty = `'; rm -rf / #"$(id)\`x\`\\ \n$HOME`;
  for (const l of languages) {
    for (const kind of ['wish', 'down', 'up'] as const) {
      const e = example(l, { name: 'a.b', words: 'b a', kind, confirm: true }, { x: nasty }, 'https://nova.example', nasty);
      expect(e).toContain(l === 'nova' ? 'nova b a' : 'NOVA_TOKEN');
      expect(e).not.toMatch(/nova_[a-z0-9]{24}/);
      if (l === 'php') expect(e.replace(/\\[\\']/g, '').split("'").length % 2).toBe(1);
      if (l === 'javascript' || l === 'python' || l === 'go') for (const s of e.match(/"(?:[^"\\\n]|\\.)*"/g)!) expect(() => JSON.parse(s) as unknown).not.toThrow();
    }
  }
});

it('a type inside of itself ends', () => {
  const s = { type: 'object', properties: { id: { type: 'string' }, needs: { type: 'array', items: { $ref: '#/x/S' } } }, required: ['id'] };
  expect(rows({ $ref: '#/x/S' }, { S: s }).map((r) => r.path)).toEqual(['id', 'needs']);
});
