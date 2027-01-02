import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import type { ScreenProps } from '@/shared/terminal';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import together from './mock.ts';

vi.mock('@/shared/terminal', async (original) => ({ ...(await original<object>()), TerminalScreen: (p: ScreenProps) => <p>{`${p.stream} ${p.id}`}</p> }));

const user = userEvent.setup();
const open = (params = {}) => renderApp(app, { texts, params });
const withProjects = (api: Parameters<typeof together>[0]) => {
  api.handle('projects.list', () => ({ projects: [{ id: 'website1', name: 'website' }] }));
  api.handle('terminal.list', () => ({ shells: [{ id: 'sh1', account: 'robin', shell: '/bin/bash', folder: '/srv', program: 'bash', busy: false, cols: 80, rows: 24, viewers: 1, startedAt: '', activeAt: '', state: 'running' }] }));
};
const about = { tab: 'comments', kind: 'project', id: 'website1', name: 'website' };

it('COL-06: tells in sentences what happened, and a filter without a match can be cleared', async () => {
  await mock(together, withProjects);
  const r = await open();
  expect(await screen.findByText(/Kim Example released website/)).toBeTruthy();
  expect(screen.getByText('3 times')).toBeTruthy();
  expect(await problems(r.container)).toEqual([]);
  r.unmount();
  await open({ person: 'Nobody' });
  await user.click(await screen.findByRole('button', { name: 'Clear the filter' }));
  expect(await screen.findByText(/Kim Example released website/)).toBeTruthy();
});

it('COL-04: shows text of people as text, marks as done, and hides a secret before it is sent', async () => {
  const s = await mock(together, withProjects);
  const r = await open(about);
  expect(await screen.findByText(/The start page loads slowly/)).toBeTruthy();
  expect(await problems(r.container)).toEqual([]);
  await user.click(screen.getByRole('textbox', { name: /^Comment/ }));
  await user.paste('<b>try</b> password=hunter2');
  await user.click(screen.getByRole('button', { name: 'Send the comment' }));
  await user.click(await screen.findByRole('button', { name: 'Hide it and send' }));
  const mine = await screen.findByText(/<b>try<\/b> password=•••/);
  expect(mine.querySelector('b')).toBeNull();
  expect(s.log.filter((l) => l.action === 'comments.add')).toHaveLength(2);
  expect(JSON.stringify(localStorage)).not.toContain('hunter2');
  await user.click(screen.getAllByRole('button', { name: 'Mark as done' })[0]!);
  await waitFor(() => expect(screen.queryByText(/The start page loads slowly/)).toBeNull());
});

it('COL-04-E1: somebody who cannot see the project is offered access instead of being told', async () => {
  await mock(together, withProjects);
  await open(about);
  await user.click(await screen.findByRole('textbox', { name: /^Comment/ }));
  await user.paste('Please look');
  await user.click(screen.getByRole('combobox', { name: 'Tell somebody' }));
  await user.click(await screen.findByRole('option', { name: /Lee Example/ }));
  await user.click(screen.getByRole('button', { name: 'Send the comment' }));
  expect(await screen.findByText('Lee Example cannot see this project.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Give access' })).toBeTruthy();
});

it('COL-02: sharing says what it means, asks for the word, and a guest sees whose shell it is', async () => {
  const s = await mock(together, withProjects);
  const r = await open({ tab: 'shells', shell: 'sh1' });
  const d = await screen.findByRole('dialog', { name: 'Share a shell' });
  await user.click(await within(d).findByRole('checkbox', { name: 'Kim Example' }));
  await user.click(within(d).getByRole('radio', { name: /may type/ }));
  expect(within(d).getByText('Whoever types in your shell acts as you.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Share the shell' }));
  const ask = await screen.findByRole('alertdialog');
  await user.type(within(ask).getByRole('textbox'), 'share');
  await user.click(within(ask).getByRole('button', { name: 'Share the shell' }));
  expect(await screen.findByText('You share')).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'share.start').at(-1)!.input).toMatchObject({ shell: 'sh1', people: [{ person: 'kim', may: 'type' }], minutes: 60, earlier: false });
  r.unmount();
  await open({ share: 'share1' });
  expect(await screen.findByText('share.attach share1')).toBeTruthy();
  expect(screen.getByText('Logs of the shop of Kim Example')).toBeTruthy();
  expect(screen.getByText('Kim Example types')).toBeTruthy();
});

it('COL-07: invites a guest, shows the link once, and lists the secrets to renew', async () => {
  await mock(together, withProjects);
  await open({ tab: 'guests', project: 'website1' });
  await user.click(await screen.findByRole('button', { name: 'What happened during the visit' }));
  expect(await screen.findByText('MAIL_TOKEN')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Invite a guest' }));
  const d = await screen.findByRole('dialog', { name: 'Invite a guest' });
  await user.type(within(d).getByLabelText(/^Name of the guest/), 'Ira');
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Invite a guest' }));
  const ask = await screen.findByRole('alertdialog');
  await user.type(within(ask).getByRole('textbox'), 'Ira');
  await user.click(within(ask).getByRole('button', { name: 'Invite a guest' }));
  expect(await screen.findByText(/#\/invite\/token-example/)).toBeTruthy();
});

it('a guest finds only the shells that are shared with them', async () => {
  const s = await mock(together, withProjects);
  onlyPermissions(s, []);
  await open();
  expect(await screen.findByText(/Logs of the shop/)).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Guests' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Share a shell' })).toBeNull();
});
