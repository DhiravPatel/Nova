import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import snippetsMock from './mock.ts';

const user = userEvent.setup();
const open = (params = {}) => renderApp(app, { texts, params });
const menuOf = async (row: RegExp, item: string) => {
  const r = await screen.findByRole('row', { name: row });
  await user.pointer({ keys: '[MouseRight]', target: r });
  await user.click(await screen.findByRole('menuitem', { name: item }));
};

it('RBK-01: lists snippets with their effect, hides those for another system and has no faults of access', async () => {
  await mock(snippetsMock);
  const r = await open();
  expect(await screen.findByRole('row', { name: /Restart the worker.*Interrupts/ })).toBeTruthy();
  expect(screen.queryByText('Update packages')).toBeNull();
  await user.click(screen.getByRole('checkbox', { name: 'Show # for another system'.replace('#', '1') }));
  expect(await screen.findByText('Update packages')).toBeTruthy();
  expect(await problems(r.container)).toEqual([]);
});

it('RBK-01: a command from the terminal leaves the address at once, and its blanks are suggested', async () => {
  const s = await mock(snippetsMock);
  const r = await open({ command: 'tail -n 50 /srv/shop/app.log' });
  expect(await screen.findByDisplayValue('tail -n 50 {{folder}}')).toBeTruthy();
  expect(JSON.stringify(r.params())).not.toContain('app.log');
  await user.clear(screen.getByLabelText(/^Name/));
  await user.type(screen.getByLabelText(/^Name/), 'Shop log');
  await user.click(screen.getByRole('button', { name: 'Save snippet' }));
  expect(await screen.findByRole('row', { name: /Shop log/ })).toBeTruthy();
  const sent = s.log.find((c) => c.action === 'snippets.save')!.input;
  expect(sent).toMatchObject({ name: 'Shop log', visible: 'me', blanks: [{ name: 'folder', kind: 'folder', default: '/srv/shop/app.log' }] });
});

it('RBK-01-E1: a password in the command is moved to the secret store only after a yes', async () => {
  const s = await mock(snippetsMock);
  await open({ edit: 'new' });
  await user.click(await screen.findByLabelText(/^Command/));
  await user.paste('./sync password=hunter2');
  await user.type(screen.getByLabelText(/^Name/), 'Sync');
  await user.click(screen.getByRole('button', { name: 'Save snippet' }));
  await user.click(await screen.findByRole('button', { name: 'Move it to the secret store' }));
  expect(await screen.findByRole('row', { name: /Sync/ })).toBeTruthy();
  expect(screen.queryByText(/hunter2/)).toBeNull();
  expect(s.log.filter((c) => c.action === 'snippets.save').map((c) => (c.input as { keep?: boolean }).keep)).toEqual([undefined, true]);
});

it('RBK-02: shows the finished line, takes special characters as text and runs exactly the line that was seen', async () => {
  const s = await mock(snippetsMock);
  const stop = startFeeds();
  await open({ snippet: 'logs' });
  const d = await screen.findByRole('dialog', { name: 'Last lines of a container' });
  const go = () => within(d).getByRole('button', { name: 'Run this line' });
  expect(go().getAttribute('aria-disabled') ?? String((go() as HTMLButtonElement).disabled)).toBe('true');
  await user.click(within(d).getByLabelText(/^Container/));
  await user.paste('web; reboot');
  expect(await within(d).findByText(/'web; reboot'/)).toBeTruthy();
  expect(within(d).getByText(/passed on as plain text/)).toBeTruthy();
  expect(within(d).queryByText('In the current terminal')).toBeNull();
  await user.click(within(d).getByRole('radio', { name: /In the background/ }));
  await user.click(go());
  await waitFor(() => expect(s.log.find((c) => c.action === 'snippets.run')?.input).toMatchObject({ place: 'background', values: { lines: '100', container: 'web; reboot' }, mark: "m:docker logs --tail 100 'web; reboot'" }));
  expect(await screen.findByText(/^Worked/)).toBeTruthy();
  stop();
});

it('RBK-02: asks before a line runs on a production server, and a no runs nothing', async () => {
  const s = await mock(snippetsMock);
  await open({ snippet: 'restart' });
  await user.click(await screen.findByRole('button', { name: 'Run this line' }));
  const q = await screen.findByRole('alertdialog');
  expect(q.textContent).toContain('This is a production server.');
  await user.click(within(q).getByRole('button', { name: 'Do not run it' }));
  expect(s.log.some((c) => c.action === 'snippets.run')).toBe(false);
});

it('RBK-02: a secret is asked for in a hidden field and never in the line', async () => {
  const s = await mock(snippetsMock);
  await open({ snippet: 'import', shell: 'shell1' });
  const d = await screen.findByRole('dialog', { name: 'Import prices' });
  const f = within(d).getByLabelText(/^key/);
  expect(f.getAttribute('type')).toBe('password');
  await user.type(f, 'topsecret');
  expect(d.textContent).not.toContain('topsecret');
  expect(within(d).queryByText('In the current terminal')).toBeNull();
  await user.click(within(d).getByRole('button', { name: 'Run this line' }));
  await waitFor(() => expect(s.log.find((c) => c.action === 'snippets.run')?.input).toMatchObject({ secrets: { key: 'topsecret' } }));
  expect(JSON.stringify(s.log.filter((c) => c.action === 'snippets.fill'))).not.toContain('topsecret');
});

it('RBK-01: deletes with a way back, and brings an earlier version back', async () => {
  const s = await mock(snippetsMock);
  await open();
  await menuOf(/Free space/, 'Delete snippet');
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  expect(await screen.findByRole('row', { name: /Free space/ })).toBeTruthy();
  await menuOf(/Free space/, 'Earlier versions');
  await user.click(await screen.findByRole('button', { name: 'Bring back version 1' }));
  await waitFor(() => expect(s.log.find((c) => c.action === 'snippets.restore')?.input).toEqual({ id: 'space', version: 1 }));
});

it('RBK-01: who may only run snippets sees no way to write, release or delete them', async () => {
  const s = await mock(snippetsMock);
  onlyPermissions(s, ['runbooks.run']);
  await open();
  await user.pointer({ keys: '[MouseRight]', target: await screen.findByRole('row', { name: /Restart the worker/ }) });
  expect((await screen.findAllByRole('menuitem')).map((m) => m.textContent)).toEqual(['Fill in and run']);
  expect(screen.queryByRole('button', { name: 'New snippet' })).toBeNull();
});
