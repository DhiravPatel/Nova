import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp, setDesktop } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import logs from './mock.ts';

const user = userEvent.setup();
type S = Awaited<ReturnType<typeof mock>>;
const sent = (s: S, action: string) => s.log.filter((l) => l.action === action).map((l) => l.input as Record<string, unknown>);

it('LOG01: shows several sources together, names one that cannot be read, and the details of an entry', async () => {
  const s = await mock(logs);
  const r = await renderApp(app, { texts, params: { sources: ['service:nginx.service'] } });
  await user.click(await screen.findByRole('checkbox', { name: 'Show ssh as well' }));
  expect(r.params()).toMatchObject({ sources: ['service:nginx.service', 'service:ssh.service'] });
  expect(await screen.findByText('One of 2 sources cannot be read: missing right, or it is gone.')).toBeTruthy();
  await user.click((await screen.findAllByRole('button', { name: 'Details of this entry' })).at(-1)!);
  expect(await screen.findByRole('heading', { name: 'Around it' })).toBeTruthy();
  expect(sent(s, 'logs.entry')[0]).toMatchObject({ source: 'service:nginx.service', pos: 'e', before: 5, after: 5 });
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Search only entries with status 502' }));
  expect(r.params()).toMatchObject({ find: true, text: 'status:502' });
});

it('LOG01-E2: a program without a zone gets one', async () => {
  const s = await mock(logs);
  await renderApp(app, { texts, params: { sources: ['added:x1'] } });
  await user.click(await screen.findByRole('button', { name: 'Choose the zone' }));
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText(/^Time zone/), 'UTC');
  await user.click(within(d).getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(sent(s, 'logs.source.set')[0]).toMatchObject({ key: 'added:x1', zone: 'UTC' }));
});

it('LOG03: finds entries, shows how they spread, and widens the period', async () => {
  await mock(logs);
  const r = await renderApp(app, { texts, params: { sources: ['service:nginx.service'], find: true } });
  await user.type(await screen.findByLabelText(/^Words, field:value/), 'refused');
  await user.click(screen.getByRole('button', { name: 'Search' }));
  expect(r.params()).toMatchObject({ text: 'refused' });
  expect(await screen.findByText(/Connection refused/)).toBeTruthy();
  expect(await screen.findByText('1 entry')).toBeTruthy();
  expect(await problems()).toEqual([]);
  r.unmount();
  const r2 = await renderApp(app, { texts, params: { sources: ['service:nginx.service'], find: true, text: 'nowhere' } });
  expect(await screen.findByText('No entry matches.')).toBeTruthy();
  expect(screen.getByText('The period is: Last hour. Widen it?')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Last 6 hours' }));
  expect(r2.params()).toMatchObject({ last: 21_600 });
});

it('LOG03 T08: a search is handed to the alerts', async () => {
  await mock(logs);
  const opened: unknown[] = [];
  setDesktop({ open: (id, params) => !!opened.push([id, params]), app: () => undefined, apps: () => [], pin() {} });
  await renderApp(app, { texts, params: { sources: ['service:nginx.service'], find: true, text: 'refused', level: 'errors' } });
  await user.click(await screen.findByRole('button', { name: 'Make an alert from this search' }));
  setDesktop({ open: () => false, app: () => undefined, apps: () => [], pin() {} });
  expect(opened).toEqual([['alerts', { tab: 'rules', rule: 'new', search: { sources: ['service:nginx.service'], text: 'refused', levels: ['error'] } }]]);
});

it('LOG03-E1: says that a long period takes time and shows the first hits', async () => {
  await mock(logs);
  await renderApp(app, { texts, params: { sources: ['service:nginx.service'], find: true, last: 90 * 86_400 } });
  expect(await screen.findByText('Searching 90 days will take about 4 minutes.')).toBeTruthy();
  expect(screen.getByText(/Connection refused/)).toBeTruthy();
});

it('LOG04-E1: an own pattern is tested with real lines', async () => {
  const s = await mock(logs);
  await renderApp(app, { texts, params: { sources: ['service:nginx.service'] } });
  await user.click(await screen.findByRole('button', { name: 'Format and time zone' }));
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('nginx errors: 100 of 100 lines fit.')).toBeTruthy();
  await user.click(within(d).getByRole('combobox', { name: /^Format/ }));
  await user.click(await screen.findByRole('option', { name: 'Own pattern' }));
  await user.click(within(d).getByLabelText(/^Pattern/));
  await user.paste('(?P<status>x)');
  await user.click(within(d).getByRole('button', { name: 'Test it' }));
  expect(await within(d).findByText('This pattern fits 64 of 100 lines.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(sent(s, 'logs.source.set')[0]).toMatchObject({ format: 'own', own: '(?P<status>x)' }));
});

it('LOG05: groups of errors: details, split, states and what is told', async () => {
  const s = await mock(logs);
  const r = await renderApp(app, { texts, params: { view: 'errors' } });
  expect(await screen.findByText('Returned')).toBeTruthy();
  expect(await problems()).toEqual([]);
  r.unmount();
  await renderApp(app, { texts, params: { view: 'errors', group: 'g2' } });
  expect(await screen.findByText('Two different problems are in this group.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Split the group' }));
  await waitFor(() => expect(sent(s, 'logs.errors.split')).toEqual([{ id: 'g2', split: true }]));
  await user.click(screen.getByRole('button', { name: 'Mark as solved' }));
  await waitFor(() => expect(sent(s, 'logs.errors.set')).toEqual([{ ids: ['g2'], state: 'solved' }]));
  await user.click(screen.getByRole('button', { name: 'Tell me about errors' }));
  await user.click(await screen.findByLabelText(/^Many errors/));
  await user.click(screen.getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(sent(s, 'logs.errors.tell.set')).toEqual([{ new: true, returned: true, many: true }]));
});

it('LOG06: saves a view and opens one whose source is gone', async () => {
  const s = await mock(logs);
  const r = await renderApp(app, { texts, params: { sources: ['service:nginx.service'], find: true, text: 'refused' } });
  await user.click(await screen.findByRole('button', { name: 'Save this view' }));
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText(/^Name/), 'Refused');
  await user.click(within(d).getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(sent(s, 'logs.views.save')[0]).toMatchObject({ name: 'Refused', text: 'refused', last: 3600, live: false, project: '', sources: ['service:nginx.service'] }));
  r.unmount();
  const r2 = await renderApp(app, { texts, params: { view: 'views', open: 'v1' } });
  expect(await screen.findByText('One source of this view is gone.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Open' }));
  expect(r2.params()).toMatchObject({ sources: ['service:nginx.service', 'container:docker/c1'], level: 'errors', columns: ['status'], find: true, last: 86_400 });
});

it('LOG07-E1: adds a file of a service through the helper', async () => {
  const s = await mock(logs);
  await renderApp(app, { texts, params: { view: 'files', add: '/opt/mail/out.log' } });
  const d = await screen.findByRole('dialog');
  await user.click(within(d).getByRole('button', { name: 'Look at it' }));
  await user.click(await within(d).findByRole('button', { name: 'Read only this file through the helper' }));
  expect(await within(d).findByText('This file grows without a limit.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Add a log file' }));
  await waitFor(() => expect(sent(s, 'logs.files.add')[0]).toMatchObject({ path: '/opt/mail/out.log', helper: true, project: '' }));
});

it('LOG08: names a flood with its most frequent messages', async () => {
  await mock(logs);
  await renderApp(app, { texts, params: { view: 'storage' } });
  expect(await screen.findByText('nginx/access.log has written 260 MB in one hour.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Show its most frequent messages' }));
  expect(await screen.findByText('GET /health <number>')).toBeTruthy();
});

it('people without the right see neither sources nor storage', async () => {
  onlyPermissions(await mock(logs), ['logs.read']);
  await renderApp(app, { texts, params: { view: 'storage' } });
  expect(await screen.findByText('Choose a source, or look at the errors of the last hour.')).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Storage' })).toBeNull();
});
