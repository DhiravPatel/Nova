import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { mock as served, onlyPermissions, problems, renderApp, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import storeMock from './mock.ts';
import { decide } from './Update.tsx';

const user = userEvent.setup();
let end = () => {};
afterEach(() => end());
/** The server, with its jobs as the desktop follows them. */
async function mock(m: typeof storeMock) {
  const s = await served(m);
  end = startFeeds();
  return s;
}
const button = (name: string | RegExp) => screen.findByRole('button', { name });
/** Answers the question of the server: the verb, the name if it is asked for, and the code. */
async function agree(verb: string | RegExp, name?: string, code?: boolean) {
  const d = await screen.findByRole('alertdialog');
  if (name) await user.type(within(d).getByRole('textbox'), name);
  await user.click(within(d).getByRole('button', { name: verb }));
  if (code) await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
}

it('APP-01-T01: finds something for passwords, shows what fits, and says why something does not', async () => {
  await mock(storeMock);
  const w = await renderApp(app, { texts });
  expect(await screen.findByText('Choose what you want to achieve, not what it is called.')).toBeTruthy();
  expect(screen.getByText('The list is 22 days old.')).toBeTruthy();
  expect(screen.queryByText('Grafana')).toBeNull();
  expect(await problems()).toEqual([]);
  await user.click(await button('Show them with the reasons'));
  expect(await screen.findByText('Grafana')).toBeTruthy();
  expect(screen.getByText(/and .* are free\./)).toBeTruthy();
  expect(screen.getAllByText('No longer maintained').length).toBe(1);
  await user.type(screen.getByRole('textbox', { name: 'Search by what you need' }), 'something for passwords');
  await waitFor(() => expect(screen.queryByText('Miniflux')).toBeNull());
  expect(screen.getByText('Vaultwarden')).toBeTruthy();
  await user.clear(screen.getByRole('textbox', { name: 'Search by what you need' }));
  await user.type(screen.getByRole('textbox', { name: 'Search by what you need' }), 'submarine');
  await waitFor(() => expect(screen.queryByText('Vaultwarden')).toBeNull());
  expect(w.params().text).toBe('submarine');
});

it('APP-01-T03: compares two beside each other', async () => {
  await mock(storeMock);
  await renderApp(app, { texts });
  const boxes = await screen.findAllByRole('checkbox', { name: 'Compare' });
  await user.click(boxes[0]!);
  await user.click(boxes[1]!);
  await user.click(await button('Compare 2'));
  const table = await screen.findByRole('table', { name: 'Compare' });
  expect(within(table).getByText('The first visitor makes the account.')).toBeTruthy();
  expect(within(table).getByText('NOVA makes the password.')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('APP-02-T01: installs with a generated password and offers what comes next', async () => {
  const s = await mock(storeMock);
  await renderApp(app, { texts, params: { entry: 'miniflux' } });
  expect(await screen.findByText(/It answered after 6 seconds\./)).toBeTruthy();
  await user.click(await button('Install Miniflux'));
  const d = await screen.findByRole('dialog');
  expect(within(d).getByText('NOVA makes the passwords and keeps them in Secrets.')).toBeTruthy();
  const name = within(d).getByRole('textbox', { name: /^Name/ });
  await user.clear(name);
  await user.type(name, 'Team Feeds');
  await user.click(within(d).getByRole('button', { name: 'Install Miniflux' }));
  expect((await within(d).findAllByText(/Use small letters/)).length).toBeGreaterThan(0);
  await user.clear(name);
  await user.type(name, 'team-feeds');
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Install Miniflux' }));
  await agree('Install Miniflux', 'team-feeds', true);
  expect(await screen.findByText('It is installed and has answered.')).toBeTruthy();
  expect(await screen.findByText('admin')).toBeTruthy();
  expect(screen.getByText('No backup holds these data')).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'store.install').at(-1)!.input).toEqual({ entry: 'miniflux', version: '2.3.7', name: 'team-feeds' });
});

it('APP-02-E2: names the rights that something wants, and does not install it', async () => {
  await mock(storeMock);
  await renderApp(app, { texts, params: { entry: 'panel' } });
  expect(await screen.findByText('This application wants full access to the container engine')).toBeTruthy();
  const b = await button('Install Panel');
  expect(b.getAttribute('aria-disabled')).toBe('true');
  await user.click(b);
  expect(screen.queryByRole('dialog')).toBeNull();
});

it('APP-02-E1: shows what the parts said, and both ways on', async () => {
  const s = await mock(storeMock);
  await renderApp(app, { texts, params: { tab: 'installed', app: 'a3' } });
  expect(await screen.findByText('The application did not become ready.')).toBeTruthy();
  expect(screen.getByText('cannot reach the database')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(await button('Remove everything of it'));
  await agree('Remove everything of it', 'broken', true);
  await waitFor(() => expect(s.log.some((l) => l.action === 'store.discard')).toBe(true));
  expect(await screen.findByText('passwords')).toBeTruthy();
  await waitFor(() => expect(screen.queryByText('broken')).toBeNull());
});

it('APP-02: keeps an application private until the first account is made', async () => {
  await mock(storeMock);
  await renderApp(app, { texts, params: { tab: 'installed', app: 'a2' } });
  expect(await screen.findByText('The first account is missing')).toBeTruthy();
  expect((await button('Connect an address')).getAttribute('aria-disabled')).toBe('true');
  await user.click(await button('My account is made'));
  await waitFor(async () => expect((await button('Connect an address')).getAttribute('aria-disabled')).not.toBe('true'));
  await user.click(await button('Connect an address'));
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByRole('textbox'), 'safe.example.org');
  await user.click(within(d).getByRole('button', { name: 'Connect an address' }));
  await agree('Connect an address');
  expect(await screen.findByText('Everybody can reach it at safe.example.org.')).toBeTruthy();
});

it('APP-03-T01: shows what is new, lets the person decide about conflicts, and has a way back', async () => {
  const s = await mock(storeMock);
  await renderApp(app, { texts, params: { tab: 'installed', app: 'a1' } });
  await user.click(await button('Update to 2.3.7'));
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('If you use Gotify, turn it on for each new feed.')).toBeTruthy();
  expect(within(d).getByText(/A copy of the data .* is made before, and is kept for 7 days/)).toBeTruthy();
  const go = within(d).getByRole('button', { name: 'Update to 2.3.7' });
  expect(go.getAttribute('aria-disabled')).toBe('true');
  await user.click(within(d).getByRole('radio', { name: 'Take mine' }));
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Update to 2.3.7' }));
  await agree('Update to 2.3.7');
  expect(await screen.findByText('Updated from 2.3.6 to 2.3.7.')).toBeTruthy();
  const sent = s.log.filter((l) => l.action === 'store.update').at(-1)!.input as { file: string };
  expect(sent.file).toContain('LOG_LEVEL: debug');
  expect(sent.file).toContain('miniflux:2.3.7');
  await user.click((await screen.findAllByRole('button', { name: 'Close' })).at(-1)!);
  await user.click((await screen.findAllByRole('button', { name: 'Bring it back' }))[0]!);
  await agree('Bring it back');
  expect((await screen.findAllByText('Version 2.3.6 runs again.')).length).toBeGreaterThan(0);
});

it('APP-03: puts own lines into the merged file, from the last place to the first', () => {
  const c = (line: number, mine: string[], theirs: string[]) => ({ line, base: [], mine, theirs });
  expect(decide('a\nb\nc\nd', [c(2, ['x', 'y'], ['b']), c(4, [], ['d'])], ['mine', 'mine'])).toBe('a\nx\ny\nc');
  expect(decide('a\nb', [c(2, ['x'], ['b'])], ['theirs'])).toBe('a\nb');
});

it('APP-03: refuses a dangerous change of the file', async () => {
  await mock(storeMock);
  await renderApp(app, { texts, params: { tab: 'installed', app: 'a1' } });
  await user.click(await button('Change the file'));
  const d = await screen.findByRole('dialog');
  const area = await within(d).findByRole('textbox');
  await user.type(area, 'privileged');
  await user.click(within(d).getByRole('button', { name: 'Apply the file' }));
  await agree('Apply the file');
  expect(await screen.findByText('“web”: It wants rights over the server.')).toBeTruthy();
});

it('APP-04-T01: names everything, asks about the data, and says what stayed', async () => {
  const s = await mock(storeMock);
  await renderApp(app, { texts, params: { tab: 'installed', app: 'a1' } });
  await user.click(await button('Remove feeds'));
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('“stats” uses the database of this application.')).toBeTruthy();
  expect(within(d).getByText('feeds-db-1 and feeds-web-1')).toBeTruthy();
  const go = within(d).getByRole('button', { name: 'Remove feeds' });
  expect(go.getAttribute('aria-disabled')).toBe('true');
  await user.click(within(d).getByRole('checkbox', { name: /all the same/ }));
  expect(within(d).getByRole('radio', { name: /Keep the data for 30 days/ }).getAttribute('aria-checked') ?? 'true').toBe('true');
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Remove feeds' }));
  await agree('Remove feeds', 'feeds', true);
  expect(await screen.findByText('This stayed:')).toBeTruthy();
  expect(screen.getByText(/you wanted this\./)).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'store.remove').at(-1)!.input).toEqual({ app: 'a1', name: 'feeds', data: 'keep', anyway: true });
});

it('APP-04-T02: removes the data only after they are saved', async () => {
  const s = await mock(storeMock);
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined);
  await renderApp(app, { texts, params: { tab: 'installed', app: 'a2', remove: true } });
  const d = await screen.findByRole('dialog');
  await user.click(await within(d).findByRole('radio', { name: /Save the data as a file/ }));
  expect(within(d).getByRole('button', { name: 'Remove passwords' }).getAttribute('aria-disabled')).toBe('true');
  await user.click(within(d).getByRole('button', { name: 'Save the data as a file' }));
  await agree('Save the data as a file', 'passwords', true);
  await waitFor(() => expect(s.log.some((l) => l.action === 'store.data')).toBe(true));
  await user.click(await within(d).findByRole('button', { name: 'Is it saved?' }));
  await waitFor(() => expect(within(d).getByRole('button', { name: 'Remove passwords' }).getAttribute('aria-disabled')).not.toBe('true'));
});

it('APP-04: brings kept data back', async () => {
  await mock(storeMock);
  await renderApp(app, { texts, params: { tab: 'installed' } });
  expect(await screen.findByText('Data of removed applications')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(await button('Install again with these data'));
  expect((await screen.findAllByText('old-notes is back with its data.')).length).toBeGreaterThan(0);
});

it('shows people who may only look no way to change something', async () => {
  const s = await mock(storeMock);
  onlyPermissions(s, ['store.browse']);
  await renderApp(app, { texts, params: { tab: 'installed', app: 'a1' } });
  expect(await screen.findByText('Its parts')).toBeTruthy();
  for (const name of ['Update to 2.3.7', 'Remove feeds', 'Change the file', 'Bring it back']) expect(screen.queryByRole('button', { name })).toBeNull();
});
