import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it } from 'vitest';
import { startFeeds, mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import disksMock from './mock.ts';

const user = userEvent.setup();
const soon = { timeout: 15_000 }; // after a job
let end = () => {};
afterEach(() => end());
type Server = Awaited<ReturnType<typeof mock>>;
const sent = (s: Server, action: string) => s.log.filter((l) => l.action === action).at(-1)?.input;
/** Types the name, and shows once that it is really this person. */
async function agree(name: string, verb: string, first = true) {
  const d = await screen.findByRole('alertdialog');
  await user.type(within(d).getByRole('textbox'), name);
  await user.click(within(d).getByRole('button', { name: verb }));
  if (first) await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
}

it('STO-05-T01: prepares a new disk and says what comes next', async () => {
  const s = await mock(disksMock);
  end = startFeeds();
  await renderApp(app, { texts });
  expect(await screen.findByText('No partitions, no file system and no other content were found.')).toBeTruthy();
  expect(screen.getByText(/Several servers may use this disk/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: /sde/ })).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Prepare sdc' }));
  const d = await screen.findByRole('dialog');
  expect(within(d).getByText('S5Y1NX0R')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('combobox', { name: /^Use it for/ }));
  await user.click(await screen.findByRole('option', { name: 'Copies' }));
  const place = within(d).getByRole('textbox', { name: /Place/ });
  expect((place as HTMLInputElement).value).toBe('/srv/copies');
  await user.click(within(d).getByRole('button', { name: 'Prepare sdc' }));
  expect(within(await screen.findByRole('alertdialog')).getByText(/everything on it would be lost/)).toBeTruthy();
  await agree('sdc', 'Prepare sdc');
  expect(await screen.findByRole('dialog', { name: 'The disk is at /srv/copies' }, soon)).toBeTruthy();
  expect(sent(s, 'disks.add')).toEqual({ device: 'sdc', size: 500e9, mark: 'm-sdc', place: '/srv/copies', kind: 'ext4', use: 'copies' });
  await user.click(screen.getAllByRole('button', { name: 'Close' })[0]!);
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Prepare sdc' })).toBeNull());
}, 60_000);

it('STO-05-T02 and T05: mounts a disk with files, and offers another folder if one has content', async () => {
  const s = await mock(disksMock);
  end = startFeeds();
  await renderApp(app, { texts });
  expect(await screen.findByText('It holds files (xfs) “photos”.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Mount sdd' }));
  const d = await screen.findByRole('dialog');
  expect(within(d).queryByText('File system')).toBeNull();
  const place = within(d).getByRole('textbox', { name: /Place/ });
  await user.clear(place);
  await user.type(place, '/etc/x');
  await user.click(within(d).getByRole('button', { name: 'Mount sdd' }));
  expect(await within(d).findByText('Choose a folder below /srv, /mnt, /media, /opt or /data.')).toBeTruthy();
  expect(sent(s, 'disks.mount')).toBeUndefined();
  await user.clear(place);
  await user.type(place, '/srv/full');
  await user.click(within(d).getByRole('button', { name: 'Mount sdd' }));
  await agree('sdd', 'Mount sdd');
  await user.click(await screen.findByRole('button', { name: 'Use a new folder' }));
  expect((place as HTMLInputElement).value).toBe('/srv/full-new');
}, 60_000);

it('STO-06: enlarges after naming the way back, and explains what is in the way', async () => {
  const s = await mock(disksMock);
  end = startFeeds();
  await renderApp(app, { texts });
  expect(await screen.findByText('A swap partition lies behind this one.')).toBeTruthy();
  expect(screen.getByText(/sdb2 is in the way/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Enlarge' }));
  const d = await screen.findByRole('dialog');
  expect(within(d).getByText('Make a snapshot first')).toBeTruthy();
  await user.click(within(d).getByRole('radio', { name: 'Only a part' }));
  const many = within(d).getByRole('spinbutton');
  await user.clear(many);
  await user.type(many, '99');
  expect(within(d).getByRole('button', { name: /^Enlarge/ }).getAttribute('aria-disabled') ?? 'true').toBe('true');
  await user.clear(many);
  await user.type(many, '20');
  await user.click(within(d).getByRole('button', { name: /^Enlarge/ }));
  await agree('/', 'Enlarge');
  expect(await screen.findByText('It had 64 GB and has 84 GB.', {}, soon)).toBeTruthy();
  expect(sent(s, 'disks.grow')).toEqual({ device: 'vda1', mark: 'm-vda1', place: '/', more: 20e9 });
}, 60_000);

it('STO-08: suggests a size, and the change can be undone', async () => {
  const s = await mock(disksMock);
  end = startFeeds();
  await renderApp(app, { texts, params: { tab: 'swap' } });
  expect(await screen.findByText('This server has no swap space.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Create 2 GB' }));
  expect(await screen.findByText('The swap space is 2 GB now.', {}, soon)).toBeTruthy();
  expect(sent(s, 'disks.swap')).toEqual({ size: 2 ** 31, rare: true });
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  expect(await screen.findByText('The swap space is removed.', {}, soon)).toBeTruthy();
  expect(sent(s, 'disks.swap')).toEqual({ size: 0, rare: false });
}, 60_000);

it('STO-03: names everything, chooses nothing risky, and says when it is not enough', async () => {
  const s = await mock(disksMock);
  end = startFeeds();
  const w = await renderApp(app, { texts, params: { tab: 'clean' } });
  expect(await screen.findByText(/Harmless things free 800 MB, but .* are needed/)).toBeTruthy();
  expect(screen.getByText('sudo apt-get clean')).toBeTruthy();
  await user.click(screen.getByRole('radio', { name: 'Thorough' }));
  const old = await screen.findByRole('checkbox', { name: /holiday\.mov/ });
  expect(w.params().level).toBe('thorough');
  expect(old.getAttribute('aria-checked')).toBe('false');
  expect(screen.getByRole('checkbox', { name: /\.cache/ }).getAttribute('aria-checked')).toBe('true');
  expect(screen.queryByRole('checkbox', { name: /import\.sql/ })).toBeNull();
  expect(screen.getAllByText(/Belongs to robin/).length).toBe(2);
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Free 3.2 GB' }));
  await agree('/', 'Free 3.2 GB');
  expect(await screen.findByText(/3\.2 GB were freed/, {}, soon)).toBeTruthy();
  expect(sent(s, 'disks.cleanup.run')).toEqual({ mount: '/', level: 'thorough', ids: ['c3', 'c1'].sort((a) => (a === 'c1' ? -1 : 1)) });
}, 60_000);

it('STO-03, 05, 06, 08: without the rights nothing is offered', async () => {
  const s = await mock(disksMock);
  end = startFeeds();
  onlyPermissions(s, ['storage.read']);
  await renderApp(app, { texts });
  expect((await screen.findByRole('button', { name: 'Prepare sdc' })).getAttribute('aria-disabled')).toBe('true');
  expect(screen.queryByRole('tab', { name: 'Clean up' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Enlarge' })).toBeNull();
  await user.click(screen.getByRole('tab', { name: 'Swap space' }));
  expect(await screen.findByText('Only people who manage disks can change this.')).toBeTruthy();
});
