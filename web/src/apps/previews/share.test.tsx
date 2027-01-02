import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import previews from './mock.ts';

const user = userEvent.setup();
afterEach(() => vi.restoreAllMocks());
async function start(params = {}, permissions?: string[], more?: (s: Awaited<ReturnType<typeof mock>>) => void) {
  const s = await mock(previews);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  more?.(s);
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}
async function dialog() {
  await user.click(await screen.findByRole('button', { name: 'More for this preview' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Share' }));
  return screen.findByRole('dialog', { name: 'Share port 3000 with others' });
}

it('PRV03 T01: says what visitors could see, and shows the link once', async () => {
  const { server } = await start({ port: 3000 });
  const d = await dialog();
  expect(await within(d).findByText('The page shows its insides')).toBeTruthy();
  expect(within(d).getByText('The program uses a database')).toBeTruthy();
  expect(within(d).getByText('The program has no sign-in of its own')).toBeTruthy();
  expect(within(d).queryByLabelText(/^Password/)).toBeNull();
  await user.click(within(d).getByRole('radio', { name: 'Everybody with the link' }));
  await user.type(within(d).getByLabelText(/^Password/), 'short');
  await user.click(within(d).getByRole('button', { name: 'Share the preview' }));
  expect(await within(d).findByText('Use at least 8 characters.')).toBeTruthy();
  await user.type(within(d).getByLabelText(/^Password/), ' but longer');
  await user.click(within(d).getByRole('radio', { name: 'Only look' }));
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Share the preview' }));
  const q = await screen.findByRole('alertdialog');
  expect(within(q).getByText('Show port 3000 to everybody with the link?')).toBeTruthy();
  await user.type(within(q).getByRole('textbox'), '3000');
  await user.click(within(q).getByRole('button', { name: 'Share the preview' }));
  const done = await screen.findByRole('dialog', { name: 'Port 3000 is shared' });
  expect(within(done).getByText(/^https:\/\/preview\.example\.com\/\.nova-share\/s#k{43}$/)).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'previews.share').at(-1)!.input).toMatchObject({ port: 3000, audience: 'link', minutes: 240, may: 'look', password: 'short but longer' });
  await user.click(within(done).getByRole('button', { name: 'Show shared previews' }));
  expect((await screen.findAllByRole('button', { name: 'End sharing port 3000' })).length).toBe(2);
});

it('PRV03 E1: without a name it says what is missing and leads there', async () => {
  const r = await start({ port: 3000 }, undefined, (s) => s.handle('previews.share.look', () => ({ name: { name: '', ready: false }, peek: { page: true, signIn: true, debug: false }, silent: false, longest: 1440, usual: 240, left: 20, visitors: 25 })));
  const d = await dialog();
  expect(await within(d).findByText('Outside people cannot reach this server yet.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Set up the name' }));
  expect(r.params()['tab']).toBe('separation');
});

it('PRV03: shows who is looking, warns about a link that wandered, and ends it', async () => {
  const { server } = await start({ tab: 'shared' });
  const list = await screen.findByRole('list', { name: 'Shared by you and others' });
  expect(within(list).getByText('Looking now: 2 guests')).toBeTruthy();
  expect(within(list).getByText('2 visitors were turned away')).toBeTruthy();
  expect(within(list).getByText(/The time was over\./)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(list).getByRole('button', { name: 'Extend sharing port 3000' }));
  const d = await screen.findByRole('dialog');
  await user.click(within(d).getByRole('button', { name: 'Extend' }));
  const q = await screen.findByRole('alertdialog');
  await user.click(within(q).getByRole('button', { name: 'Extend' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'previews.share.extend' && l.confirm)).toBe(true));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  await user.click(await screen.findByRole('button', { name: 'End sharing port 3000' }));
  await waitFor(() => expect(screen.queryByRole('button', { name: 'End sharing port 3000' })).toBeNull());
});

it('PRV03 T05: a member opens what was shared with them, and nothing else is offered', async () => {
  const replace = vi.fn();
  vi.spyOn(window, 'open').mockReturnValue({ location: { replace }, close: vi.fn(), opener: window } as unknown as Window);
  await start({ tab: 'shared', share: 'm1' }, ['previews.open']);
  await user.click(await screen.findByRole('button', { name: 'Open port 5173 from Kim Example' }));
  await waitFor(() => expect(replace).toHaveBeenCalledWith('https://preview.example.com/.nova-share/m/once'));
  expect(screen.queryByText('Shared by you and others')).toBeNull();
});

it('PRV03: an address of a preview that is over says so', async () => {
  await start({ tab: 'shared', share: 'old' }, ['previews.open']);
  expect(await screen.findByText('This preview is no longer shared.')).toBeTruthy();
});

it('PRV03: the public name is set by who may change the connection', async () => {
  const { server } = await start({ tab: 'separation' });
  expect(await screen.findByText('preview.example.com')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Change' }));
  const f = await screen.findByRole('textbox', { name: /Name/ });
  await user.clear(f);
  await user.type(f, 'https://x');
  await user.click(screen.getByRole('button', { name: 'Use this name' }));
  expect(await screen.findByText('Enter a name such as preview.example.com.')).toBeTruthy();
  await user.clear(f);
  await user.type(f, 'show.example.com');
  await user.click(screen.getByRole('button', { name: 'Use this name' }));
  const q = await screen.findByRole('alertdialog');
  await user.type(within(q).getByRole('textbox'), 'previews');
  await user.click(within(q).getByRole('button', { name: 'Use this name' }));
  expect(await screen.findByText('Not ready yet')).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'previews.name.set').at(-1)!.input).toEqual({ name: 'show.example.com' });
});
