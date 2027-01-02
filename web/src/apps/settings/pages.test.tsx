import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { defaultLook, look, region, takeRegion } from '@/sdk';
import { fault } from '@/mock';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import settings from './mock.ts';
import { together } from './Modules.tsx';

const user = userEvent.setup();
const open = async (params = {}) => {
  const server = await mock(settings);
  return { server, view: await renderApp(app, { texts, params }) };
};
const sent = (server: Awaited<ReturnType<typeof mock>>, action: string) => server.log.filter((l) => l.action === action);
afterEach(() => { look.set(defaultLook); takeRegion({}); });

it('SET-05 shows changes that were made together as one, and puts them back with a look first', async () => {
  const { server } = await open({ group: 'history' });
  expect(await screen.findByText('2 changes made together')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Put back all 2' }));
  const d = await screen.findByRole('dialog', { name: 'Put back all 2' });
  expect(await within(d).findByText('From 60 days to 30 days')).toBeTruthy();
  expect(within(d).getByText('From 10 seconds to 5 seconds')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Put back 2 settings' }));
  // One of the two concerns everyone, so it is confirmed like a change by hand.
  const ask = await screen.findByRole('alertdialog');
  await user.type(within(ask).getByRole('textbox'), 'settings of this server');
  await user.click(within(ask).getByRole('button', { name: 'Put back 2 settings' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  expect(await screen.findByText('2 settings were put back.')).toBeTruthy();
  expect(sent(server, 'settings.back.important').at(-1)!.input).toMatchObject({ area: 'server', to: 'before', scope: 'group' });
});

it('SET-05-T02 suggests the nearest value if the old one no longer exists', async () => {
  const { server } = await open({ group: 'history' });
  await user.click(await screen.findByRole('button', { name: 'Put back to 200 percent' }));
  const d = await screen.findByRole('dialog', { name: 'Put back “Warn at”' });
  expect(await within(d).findByText('200 percent does not exist any more in this version. This is the nearest one.')).toBeTruthy();
  expect(within(d).getByText('From 75 percent to 95 percent')).toBeTruthy();
  await user.type(within(d).getByLabelText(/Reason/), 'Too noisy');
  await user.click(within(d).getByRole('button', { name: 'Put back 1 setting' }));
  await user.click(await screen.findByRole('button', { name: /undo/i })); // T08
  await waitFor(() => expect(sent(server, 'settings.back.server').at(-1)!.input).toMatchObject({ to: 'copy', copy: 'c1' }));
  expect(sent(server, 'settings.back.server')[0]!.input).toMatchObject({ reason: 'Too noisy', id: 5 });
});

it('SET-05 puts back everything since a moment, and refuses a moment in the future', async () => {
  const { server } = await open({ group: 'history' });
  await user.click(await screen.findByRole('button', { name: 'Put back everything since…' }));
  let d = await screen.findByRole('dialog');
  await user.click(within(d).getByRole('combobox'));
  await user.click(await screen.findByRole('option', { name: 'Another moment' }));
  const day = within(d).getByLabelText(/Day/);
  await user.clear(day);
  await user.type(day, '2099-01-01');
  await user.click(within(d).getByRole('button', { name: 'Show what changes' }));
  expect((await within(d).findAllByText('Choose a moment in the past.')).length).toBeGreaterThan(0);
  expect(await problems()).toEqual([]);
  await user.clear(day);
  await user.type(day, '2020-01-01');
  await user.click(within(d).getByRole('button', { name: 'Show what changes' }));
  d = await screen.findByRole('dialog', { name: 'Put back everything since then' });
  expect(await within(d).findByText(/Left out, because these settings do not exist any more/)).toBeTruthy();
  expect(sent(server, 'settings.back.look').at(-1)!.input).toMatchObject({ scope: 'since', since: expect.stringMatching(/^2020-01-01T|^2019-12-31T/) });
});

it('SET-06 finds everything that has to change together', () => {
  const m = (code: string, needs: string[] = [], state: 'on' | 'off' = 'on') => ({ code, state, needs, background: 'nothing' as const, uses: 0, leftOut: false });
  const all = [m('FIL'), m('PRJ', ['FIL']), m('SCR', ['PRJ']), m('DOM'), m('DEP', ['PRJ', 'DOM', 'SCR'])];
  expect(together(all, 'DOM', 'off')).toEqual({ DOM: 'off', DEP: 'off' });
  expect(together(all, 'FIL', 'off')).toEqual({ FIL: 'off', PRJ: 'off', SCR: 'off', DEP: 'off' });
  expect(together(all, 'FIL', 'view')).toEqual({ FIL: 'view' });
  expect(together(all.map((x) => ({ ...x, state: 'off' as const })), 'SCR', 'on')).toEqual({ SCR: 'on', PRJ: 'on', FIL: 'on' });
});

it('SET-06-T01 and T08 switches a module off and on again', async () => {
  const { server } = await open({ group: 'modules' });
  const row = await screen.findByRole('group', { name: 'Shells' });
  expect(within(screen.getByRole('group', { name: 'Containers' })).getByText(/Its own programs need 46 MiB now/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(row).getByRole('radio', { name: 'Off' }));
  expect(await screen.findByText('Shells: Off.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: /undo/i }));
  await waitFor(() => expect(sent(server, 'settings.modules.set').map((l) => l.input)).toEqual([{ states: { TRM: 'off' } }, { states: { TRM: 'on' } }]));
});

it('SET-06-T02 offers both when another module needs this one', async () => {
  const { server } = await open({ group: 'modules' });
  await user.click(within(await screen.findByRole('group', { name: 'Domains' })).getByRole('radio', { name: 'Off' }));
  const d = await screen.findByRole('dialog', { name: 'Releases needs Domains' });
  expect(sent(server, 'settings.modules.set')).toEqual([]);
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Switch off both' }));
  await waitFor(() => expect(sent(server, 'settings.modules.set')[0]!.input).toEqual({ states: { DOM: 'off', DEP: 'off' } }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
});

it('SET-06-T06 and SET-10-T06 hide what somebody may not do', async () => {
  const server = await mock(settings);
  onlyPermissions(server, ['files.read']);
  await renderApp(app, { texts, params: { group: 'back' } });
  expect(await screen.findByRole('button', { name: 'Put back everything of mine' })).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Put back everything of the server' })).toBeNull();
  expect(screen.queryByText('Modules')).toBeNull();
});

it('SET-07 sets region and zone from the lists only', async () => {
  const { server } = await open({ group: 'region' });
  const row = await screen.findByRole('group', { name: 'Time zone' });
  const box = within(row).getByRole('combobox');
  await user.clear(box);
  await user.type(box, 'Mars');
  expect((await within(row).findByRole('alert')).textContent).toBe('Choose an entry of the list.');
  await user.clear(box);
  await user.type(box, 'kolk');
  await user.click(await screen.findByRole('option', { name: 'Asia/Kolkata' }));
  await user.click(within(row).getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(sent(server, 'settings.personal.set')[0]!.input).toMatchObject({ key: 'set.time-zone', value: 'Asia/Kolkata' }));
  takeRegion({ zone: 'Asia/Kolkata', numbers: 'comma' });
  expect(await screen.findByText('1.234.567,89')).toBeTruthy();
  expect(region.get().zone).toBe('Asia/Kolkata');
  expect(await problems()).toEqual([]);
});

it('SET-10-T01, T03 and T08 puts back the server without its connection, and returns through the copy', async () => {
  const server = await mock(settings);
  await renderApp(app, { texts, params: { group: 'server.IAM', key: 'iam.never-block' } });
  await user.click(await screen.findByRole('button', { name: 'Change “Never block”' }));
  let d = await screen.findByRole('dialog', { name: 'Never block' });
  await user.clear(within(d).getByLabelText(/New value/));
  await user.type(within(d).getByLabelText(/New value/), '10.1.0.0/16');
  await user.click(within(d).getByRole('button', { name: 'Change the setting' }));
  let ask = await screen.findByRole('alertdialog');
  await user.type(within(ask).getByRole('textbox'), 'Never block');
  await user.click(within(ask).getByRole('button', { name: 'Change the setting' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  await screen.findByText('“Never block” is now 10.1.0.0/16.');
  await user.click(screen.getByRole('treeitem', { name: 'Back to standard' }));
  await user.click(await screen.findByRole('button', { name: 'Put back everything of the server' }));
  d = await screen.findByRole('dialog', { name: 'Put back everything of the server' });
  expect(await within(d).findByText('Left out, so that nobody is locked out: Never block.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: /^Put back \d settings$/ }));
  ask = await screen.findByRole('alertdialog');
  await user.type(within(ask).getByRole('textbox'), 'settings of this server');
  await user.click(within(ask).getByRole('button', { name: /^Put back/ }));
  await waitFor(() => expect(sent(server, 'settings.back.important').length).toBeGreaterThan(0));
  await user.click(screen.getAllByRole('button', { name: 'Earlier copies of these settings' })[1]!);
  expect(await screen.findByText(/5 changed settings, kept by/)).toBeTruthy();
});

it('SET-10 puts back the own settings and the look in one step, with a way back', async () => {
  look.set({ ...defaultLook, theme: 'dark', gap: 0 });
  const { server } = await open({ group: 'back' });
  await user.click(await screen.findByRole('button', { name: 'Put back everything of mine' }));
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('The look also returns to the standard: Colours and Gap between windows.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Put back 2 settings' }));
  expect(look.get()).toMatchObject({ theme: 'device', gap: 8 });
  expect(sent(server, 'settings.back.own')).toEqual([]);
  await user.click(await screen.findByRole('button', { name: /undo/i }));
  expect(look.get()).toMatchObject({ theme: 'dark', gap: 0 });
});

it('SET-10 shows the new list if somebody changed a setting in the meantime', async () => {
  const server = await mock(settings);
  server.handle('settings.back.server', () => { throw fault('SET-PLAN-CHANGED', 'Somebody has changed a setting in the meantime.', { status: 409, next: 'Look at the new list and decide again.' }); });
  await renderApp(app, { texts, params: { group: 'back' } });
  await user.click(await screen.findByRole('button', { name: 'Monitoring (1)' }));
  const d = await screen.findByRole('dialog');
  await user.click(await within(d).findByRole('button', { name: 'Put back 1 setting' }));
  expect(await within(d).findByText('Somebody has changed a setting in the meantime.')).toBeTruthy();
});

it('DSK-10 changes the accent, and says when texts use a stronger relative', async () => {
  await open({ group: 'look' });
  await user.click(within(await screen.findByRole('group', { name: 'Accent colour' })).getByRole('combobox'));
  await user.click(await screen.findByRole('option', { name: 'Amber' }));
  expect(look.get().accent).toBe('#b45309');
  expect(screen.getByLabelText('Choose the colour')).toBeTruthy();
  look.set((l) => ({ ...l, accent: '#ffff00' }));
  expect(await screen.findByText(/stronger relative of your colour/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Put the whole look back' }));
  expect(look.get().accent).toBe('');
  await user.click(await screen.findByRole('button', { name: /undo/i }));
  expect(look.get().accent).toBe('#ffff00');
});

it('DSK-10-T02 offers a smaller copy of a large picture', async () => {
  const close = vi.fn();
  vi.stubGlobal('createImageBitmap', vi.fn(async () => ({ width: 8000, height: 4000, close })));
  const draw = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage: vi.fn() } as never);
  const sizes: number[] = [];
  const blob = vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(function (this: HTMLCanvasElement, done) { sizes.push(this.width); done(new Blob(['small'], { type: 'image/jpeg' })); });
  const server = await mock(settings);
  const up = vi.fn();
  server.stream('desktop.picture.set', (_, c) => { up(); c.send({ id: 'p1' }); c.end?.(); });
  const { container } = await renderApp(app, { texts, params: { group: 'look' } });
  await screen.findByRole('group', { name: 'Background' });
  const file = new File([new Uint8Array(6 * 1024 * 1024)], 'x.jpg', { type: 'image/jpeg' });
  await user.upload((container ?? document.body).querySelector<HTMLInputElement>('input[type=file]')!, file);
  expect(await screen.findByText('This picture is larger than 5 MB.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Use a smaller copy' }));
  await waitFor(() => expect(sizes).toEqual([3840]));
  expect(close).toHaveBeenCalled();
  draw.mockRestore();
  blob.mockRestore();
  vi.unstubAllGlobals();
});
