import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { useT, type T } from '@/i18n';
import { fault } from '@/mock';
import { mock, onlyPermissions, problems, renderApp, renderIn, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import settings from './mock.ts';
import { find, items, near } from './search.ts';
import type { Setting } from './types.ts';

const user = userEvent.setup();
const open = async (params = {}) => {
  const server = await mock(settings);
  const view = await renderApp(app, { texts, params });
  return { server, view };
};
const sent = (server: Awaited<ReturnType<typeof mock>>, action: string) => server.log.filter((l) => l.action === action);
const dialogWith = (name: string) => waitFor(() => {
  const d = [...screen.queryAllByRole('dialog'), ...screen.queryAllByRole('alertdialog')].findLast((x) => x.textContent.includes(name));
  if (!d) throw new Error(`no dialog with ${name}`);
  return d;
});

it('SET-01-T01 changes a personal setting at once and offers the way back', async () => {
  const { server } = await open({ group: 'you.FIL' });
  await user.click(await screen.findByRole('switch'));
  expect(await screen.findByText('“Hidden files” is now On.')).toBeTruthy();
  expect(sent(server, 'settings.personal.set')[0]!.input).toMatchObject({ key: 'fil.hidden-files', value: true });
  await user.click(screen.getByRole('button', { name: /undo/i }));
  await waitFor(() => expect(sent(server, 'settings.personal.set').at(-1)!.input).toEqual({ key: 'fil.hidden-files', value: null }));
  expect(await problems()).toEqual([]);
});

it('SET-01 changes the look, which takes effect without the server', async () => {
  const { server } = await open();
  await user.click(await screen.findByRole('switch', { name: 'Off' }));
  const row = screen.getByRole('group', { name: 'Hide the dock' });
  expect(within(row).getByText('Changed')).toBeTruthy();
  await user.click(within(row).getByRole('button', { name: 'Put back' }));
  expect(within(row).queryByText('Changed')).toBeNull();
  expect(sent(server, 'settings.personal.set')).toEqual([]);
  expect(await problems()).toEqual([]);
});

it('SET-02-T01 shows the effect and asks before an important change', async () => {
  const { server } = await open({ key: 'iam.shortest-password' });
  const row = await screen.findByRole('group', { name: 'Shortest password' });
  await waitFor(() => expect(document.activeElement).toBe(row));
  await user.click(within(row).getByRole('button', { name: 'Change “Shortest password”' }));
  let d = await dialogWith('New value');
  const value = within(d).getByRole('spinbutton');
  await user.clear(value);
  await user.type(value, '5');
  await user.click(within(d).getByRole('button', { name: 'Change the setting' }));
  expect(await within(d).findByText('Enter a whole number from 8 to 64.')).toBeTruthy(); // T06
  await user.clear(value);
  await user.type(value, '14');
  await user.type(within(d).getByLabelText(/Reason/), 'New rule');
  expect(within(d).getByText('This applies to everyone on this server within two seconds.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Change the setting' }));
  await waitFor(async () => expect((d = await dialogWith('It changes from 12 to 14.'))).toBeTruthy());
  await user.type(within(d).getByRole('textbox'), 'Shortest password');
  await user.click(within(d).getByRole('button', { name: 'Change the setting' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  expect(await screen.findByText('“Shortest password” is now 14.')).toBeTruthy();
  expect(sent(server, 'settings.server.set').at(-1)).toMatchObject({ input: { key: 'iam.shortest-password', value: 14, expect: 12, reason: 'New rule' }, confirm: { object: 'Shortest password' } });
});

it('SET-02-T04 shows the change of somebody else instead of overwriting it', async () => {
  const server = await mock(settings);
  server.handle('settings.server.set', () => {
    throw fault('SET-CHANGED', 'Somebody else has changed this setting in the meantime.', { data: { value: 20, by: 'Sam Miller' } });
  });
  await renderApp(app, { texts, params: { key: 'iam.shortest-password' } });
  await user.click(await screen.findByRole('button', { name: 'Change “Shortest password”' }));
  const d = await dialogWith('New value');
  await user.clear(within(d).getByRole('spinbutton'));
  await user.type(within(d).getByRole('spinbutton'), '14');
  await user.click(within(d).getByRole('button', { name: 'Change the setting' }));
  expect(await within(d).findByText('Sam Miller has changed this to 20 in the meantime.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Continue with 20' }));
  expect((within(d).getByRole('spinbutton') as HTMLInputElement).value).toBe('20');
});

it('SET-03-T03 finds settings by everyday words, other names and with mistakes', async () => {
  const { view } = await open({ search: 'session timeout' });
  expect((await screen.findAllByRole('button', { name: /Idle limit in a tunnel/ })).length).toBe(1);
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: /Idle limit in a tunnel/ }));
  expect(view.params()).toMatchObject({ group: 'server.IAM', key: 'iam.idle-limit-in-a-tunnel' });
});

it('SET-03-T01 and T06 many words, within 50 milliseconds', async () => {
  let t!: T;
  const Grab = () => ((t = useT('settings')), null);
  await open();
  renderIn(<Grab />);
  const base: Setting[] = Object.keys(texts.say).map((key) => ({ key, module: key.slice(0, 3).toUpperCase(), name: key.slice(4).replaceAll('-', ' '), meaning: '', kind: 'int', default: 1, value: 8443, changed: false, personal: false, mayChange: true, light: false }));
  const all = items(t, base, true);
  const first = (text: string) => find(all, text).slice(0, 4).map((i) => i.id);
  for (const [text, want] of [
    ['dark mode', 'look.theme'], ['darkmode', ''], ['logged out too often', 'iam.idle-limit-in-a-tunnel'], ['sign out automatically', 'iam.idle-limit-in-a-tunnel'], ['2fa', 'iam.second-factor'],
    ['fail2ban', 'iam.block-time'], ['telemetry', 'privacy'], ['scrolback', 'trm.saved-lines'], ['font size', 'look.textSize'], ['recycle bin', 'fil.trash-keeping-time'], ['do not disturb', 'look.quiet'],
    ['passwrod length', 'iam.shortest-password'], ['backup', 'records'], ['hostname', 'mark'], ['autosave', 'edt.automatic-saving'], ['8443', 'alr.repeat-critical-alerts'],
  ] as const) if (want) expect(text === '8443' ? find(all, text).map((i) => i.id) : first(text), text).toContain(want);
  const begin = performance.now();
  for (let i = 0; i < 20; i++) find(all, 'sesion timeuot logged');
  expect((performance.now() - begin) / 20).toBeLessThan(50);
  expect(near('timeuot', 'timeout', 1)).toBe(true);
  expect(near('port', 'post', 0)).toBe(false);
});

it('SET-03-T02 says that there is no such setting', async () => {
  await open({ search: 'xylophone' });
  expect(await screen.findByText('There is no setting for this.')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('SET-03-T04 shows what somebody may not change, with the reason', async () => {
  const server = await mock(settings);
  onlyPermissions(server, ['files.read']);
  await renderApp(app, { texts, params: { group: 'server.IAM' } });
  expect((await screen.findAllByText('Only people who may change server settings can change this.')).length).toBeGreaterThan(2);
  expect(screen.getByText('Only people who may change server settings can see this value.')).toBeTruthy();
  expect(screen.queryByRole('button', { name: /Change “/ })).toBeNull();
  expect(screen.queryByText('Usage data')).toBeNull();
  expect(await problems()).toEqual([]);
});

it('SET-02-T09 puts back from the history', async () => {
  const { server } = await open({ group: 'history' });
  expect(await screen.findByText('Second factor: from Everyone on a public address to Everyone, everywhere')).toBeTruthy();
  expect(screen.getByText('Reason: We work from hotels.')).toBeTruthy();
  expect(screen.getByText('This setting does not exist any more.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Put back to Everyone on a public address' }));
  const d = await dialogWith('New value');
  await user.click(within(d).getByRole('button', { name: 'Change the setting' }));
  await waitFor(() => expect(sent(server, 'settings.server.set').at(-1)?.input).toMatchObject({ key: 'iam.second-factor', value: null, expect: 'everywhere' }));
});

it('SET-08 names every decision of the low-memory mode', async () => {
  const { server } = await open({ group: 'memory' });
  expect(await screen.findByText('Normal: 5 seconds. Low-memory: 15 seconds.')).toBeTruthy();
  await user.click(screen.getByRole('radio', { name: 'On' }));
  await waitFor(() => expect(sent(server, 'settings.memory.set')[0]!.input).toEqual({ mode: 'on' }));
  expect(await screen.findByText('The low-memory mode is on.')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('SET-08-E1 says how little is left and leads to what uses it', async () => {
  await mock(settings, ({ handle }) => handle('settings.memory.get', () => ({ mode: 'on', low: true, below: 1, own: 1, decisions: [], short: { code: 'SET-08-E1', message: 'The server has only 40 MB left.' } })));
  await renderApp(app, { texts, params: { group: 'memory' } });
  expect((await screen.findByRole('alert')).textContent).toContain('The server has only 40 MB left.');
  expect(screen.getByRole('button', { name: 'Show what uses the memory' })).toBeTruthy();
});

it('BKP-14 copies by hand, checks a copy and says what is missing in it', async () => {
  const { server } = await open({ group: 'records' });
  const end = startFeeds();
  expect(await screen.findByText('The master key is not in the copies')).toBeTruthy();
  expect(screen.getByText('sudo nova records restore')).toBeTruthy();
  expect(screen.getByText('/var/lib/nova/keys/master.key', { exact: false })).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Copy now' }));
  expect(await screen.findByText('The records are copied and checked.', {}, { timeout: 4000 })).toBeTruthy();
  expect(sent(server, 'records.copy')).toHaveLength(1);
  end();
});

it('UPD-09 sends nothing, shows the text and takes a no', async () => {
  const { server } = await open({ group: 'privacy' });
  expect(await screen.findByText('NOVA sends nothing')).toBeTruthy();
  expect(screen.getByRole('region', { name: 'The complete text' }).textContent).toContain('ubuntu 24.04');
  expect((screen.getByRole('radio', { name: 'No, nothing' }) as HTMLInputElement).getAttribute('aria-checked')).toBe('true');
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Save the decision' }));
  await waitFor(() => expect(sent(server, 'settings.usage.set')[0]!.input).toEqual({ choice: 'nothing' }));
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Save the decision' })).toBeNull());
});

it('DSK-11 marks the server', async () => {
  const { server } = await open({ group: 'mark' });
  const name = await screen.findByLabelText('Name');
  await user.clear(name);
  await user.type(name, 'web-2');
  await user.click(screen.getByRole('button', { name: 'Save name and label' }));
  await waitFor(() => expect(sent(server, 'server.label.set')[0]!.input).toEqual({ name: 'web-2', label: 'production', colour: 'red' }));
  expect(await problems()).toEqual([]);
});
