import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import { suggestion } from './dialogs.tsx';
import app from './index.ts';
import accountMock from './mock.ts';

const user = userEvent.setup();
const identity = async () => {
  await user.type(await screen.findByLabelText('Code from your authenticator app'), '123 456');
  await user.click(screen.getByRole('button', { name: 'Confirm with code' }));
};

it.each(['methods', 'sessions', 'people', 'blocks'])('%s has no problems for aids', async (tab) => {
  await mock(accountMock);
  await renderApp(app, { texts, params: { tab } });
  await screen.findAllByRole('tab');
  await screen.findAllByText({ methods: 'Work laptop', sessions: /Firefox on Linux/, people: /Sam Example/, blocks: /203\.0\.113/ }[tab]!);
  expect(await problems()).toEqual([]);
});

it('IAM-04: shows new codes and takes one back', async () => {
  const server = await mock(accountMock);
  await renderApp(app, { texts });
  await user.click(await screen.findByRole('button', { name: 'Create new codes' }));
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Create new codes' }));
  await identity();
  expect(within(await screen.findByRole('list', { name: 'Recovery codes' })).getAllByRole('listitem')).toHaveLength(10);
  expect(screen.getByText(/the only two ways back in/)).toBeTruthy(); // IAM-04-T04
  await user.type(screen.getByLabelText('Type one of the new codes'), 'wrong');
  await user.click(screen.getByRole('button', { name: 'Finish' }));
  expect(await screen.findByText('That is not one of the new codes. Check the list again.')).toBeTruthy();
  expect(screen.getByText('AB3C-DEFG-HJK3')).toBeTruthy();
  await user.clear(screen.getByLabelText('Type one of the new codes'));
  await user.type(screen.getByLabelText('Type one of the new codes'), 'AB3C-DEFG-HJK3');
  await user.click(screen.getByRole('button', { name: 'Finish' }));
  expect(await screen.findByText(/10 codes are left/)).toBeTruthy();
  expect(server.log.filter((l) => l.action.startsWith('iam.')).every((l) => l.via === 'http')).toBe(true);
});

it('IAM-03: keeps the key after a wrong code and names the clock', async () => {
  await mock(accountMock);
  await renderApp(app, { texts, params: { open: 'app' } });
  await user.click(await screen.findByRole('button', { name: 'Show the key' }));
  await identity();
  expect(await screen.findByRole('img', { name: /Picture with the key/ })).toBeTruthy();
  await user.type(screen.getByLabelText('First code'), '000000');
  await user.click(screen.getByRole('button', { name: 'Switch on' }));
  expect(await screen.findByText(/about 2 minutes slow/)).toBeTruthy();
  expect(screen.getByText(/JBSW Y3DP/)).toBeTruthy();
});

it('IAM-06: ends one session after a question', async () => {
  await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'sessions' } });
  await user.click(await screen.findByRole('button', { name: 'Actions for Chrome on Android' }));
  await user.click(await screen.findByRole('menuitem', { name: 'End session' }));
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'End session' }));
  expect(await screen.findByText('1 session has ended.')).toBeTruthy();
});

it('hides people and blocks from others', async () => {
  const server = await mock(accountMock);
  onlyPermissions(server, []);
  await renderApp(app, { texts, params: { tab: 'people' } });
  expect((await screen.findAllByRole('tab')).map((x) => x.textContent)).toEqual(['Sign-in methods', 'Sessions']);
});

it('IAM-11: suggests passwords that differ', () => {
  const list = new Set(Array.from({ length: 500 }, suggestion));
  expect(list.size).toBe(500);
  for (const s of list) expect(s).toMatch(/^([2-9a-z]{4}-){4}[2-9a-z]{4}$/);
});
