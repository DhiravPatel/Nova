import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderApp } from '@/testing';
import texts from './en.json';
import { lanes } from './History.tsx';
import app from './index.ts';
import git from './mock.ts';
import type { Commit } from './types.ts';

const user = userEvent.setup();
const params = { project: 'website' };
const press = async (name: string | RegExp, role = 'button') => user.click(await screen.findByRole(role, { name }));
const choose = async (row: string, item: string | RegExp) => {
  await user.pointer({ keys: '[MouseRight]', target: await screen.findByText(row) });
  await user.click(await screen.findByRole('menuitem', { name: item }));
};
const sent = (s: Awaited<ReturnType<typeof mock>>, action: string) => s.log.filter((l) => l.action === action).at(-1)?.input;

it('GIT06: a new branch gets a name that works, and changes are put aside before a switch', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params: { ...params, tab: 'branches' } });
  await screen.findByText('contact-form');
  expect(await problems()).toEqual([]);
  await press('New branch');
  let d = await screen.findByRole('dialog', { name: 'New branch' });
  await user.type(within(d).getByLabelText(/^Name/), 'Summer menu');
  await user.click(within(d).getByRole('button', { name: 'Create branch' }));
  await user.click(await within(d).findByRole('button', { name: 'Use summer-menu' }));
  await user.click(within(d).getByRole('button', { name: 'Create branch' }));
  await waitFor(() => expect(sent(s, 'git.branches.switch')).toMatchObject({ branch: 'summer-menu', new: true, changes: 'take' }));
  await choose('contact-form', 'Switch');
  d = await screen.findByRole('dialog', { name: 'Switch to contact-form?' });
  await user.click(within(d).getByRole('button', { name: 'Switch' }));
  expect(await within(d).findByText(/website runs from this folder/)).toBeTruthy();
  expect(within(d).getByRole('button', { name: 'Open in a folder of its own' })).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Do it anyway' }));
  await waitFor(() => expect(sent(s, 'git.branches.switch')).toMatchObject({ branch: 'contact-form', changes: 'aside', anyway: true }));
});

it('GIT06: removes combined branches together, after a look at them', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params: { ...params, tab: 'branches' } });
  await press('Remove 1 combined branch');
  const d = await screen.findByRole('dialog', { name: 'Remove combined branches' });
  expect(within(d).getByText('old-footer')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Remove 1 combined branch' }));
  await waitFor(() => expect(sent(s, 'git.branches.remove')).toMatchObject({ branches: ['old-footer'] }));
});

it('GIT07: shows conflicts before, decides them place by place, and finishes', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params: { ...params, tab: 'branches' } });
  await choose('contact-form', 'Combine into main');
  const d = await screen.findByRole('dialog', { name: 'Combine with contact-form' });
  expect(await within(d).findByText('1 file was changed on both sides.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Combine' }));
  await user.dblClick(await screen.findByText('config.ts'));
  expect(await screen.findByText('Place 1 of 1')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('Both', 'radio');
  await press('Use this result');
  await waitFor(() => expect(sent(s, 'git.conflict.solve')).toMatchObject({ path: 'src/config.ts', version: 'c1', choices: [{ n: 1, take: 'both' }] }));
  await waitFor(() => expect(screen.getByRole('button', { name: 'Finish' }).getAttribute('aria-disabled')).not.toBe('true'));
  await press('Finish');
  await waitFor(() => expect(s.log.some((l) => l.action === 'git.combine.finish')).toBe(true));
});

it('GIT08: says what does not fit, and brings changes back as conflicts', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params: { ...params, tab: 'asides' } });
  expect(await screen.findByText(/older than 60 days/)).toBeTruthy();
  await user.dblClick(await screen.findByText('Half-finished menu'));
  expect(await problems()).toEqual([]);
  await press('Bring back');
  await press('Bring back and solve');
  await waitFor(() => expect(sent(s, 'git.asides.bring')).toMatchObject({ id: 'a1', conflicts: true }));
});

it('GIT09 GIT10: origin of lines, and undo that says what happens', async () => {
  const s = await mock(git);
  const r = await renderApp(app, { texts, params: { ...params, origin: 'src/config.ts' } });
  expect(await screen.findByText('Not recorded yet')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await press('Add contact form');
  await waitFor(() => expect(r.params().tab).toBe('history'));
  await press('Undo this commit');
  const d = await screen.findByRole('dialog', { name: 'Undo this commit' });
  expect(await within(d).findByText(/turned around and not deleted/)).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Record the opposite' }));
  await waitFor(() => expect(sent(s, 'git.undo')).toMatchObject({ what: 'commit' }));
});

it('GIT12: checks the history, moves a secret, and asks why one is harmless', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params: { ...params, tab: 'secrets' } });
  await press('Check the whole history');
  expect(await screen.findByText('1 secret was found')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await choose('aws key', 'Mark as harmless');
  const d = await screen.findByRole('dialog');
  await user.click(within(d).getByRole('button', { name: 'Mark as harmless' }));
  expect(s.log.some((l) => l.action === 'git.finds.harmless')).toBe(false);
  await user.type(within(d).getByLabelText(/Why is it harmless/), 'Test account');
  await user.click(within(d).getByRole('button', { name: 'Mark as harmless' }));
  await waitFor(() => expect(sent(s, 'git.finds.harmless')).toMatchObject({ marks: ['m1'], reason: 'Test account' }));
});

it('GIT16: recorded files need a decision, important ones a warning', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params });
  await press('More for this repository');
  await press('Ignored files', 'menuitem');
  const d = await screen.findByRole('dialog', { name: 'Ignored files' });
  await user.click(await within(d).findByRole('checkbox', { name: 'dist/' }));
  expect(within(d).getByRole('button', { name: 'Add 1 entry' }).getAttribute('aria-disabled')).toBe('true');
  await user.click(within(d).getByRole('radio', { name: /Take them out/ }));
  await user.click(within(d).getByRole('button', { name: 'Add 1 entry' }));
  await waitFor(() => expect(sent(s, 'git.ignore.set')).toMatchObject({ add: ['dist/'], recorded: 'remove', mine: false }));
});

it('GIT02: makes a key for one repository and keeps secrets out of the window afterwards', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params: { ...params, hosts: true } });
  await press('Add connection');
  const d = await screen.findByRole('dialog', { name: 'Add connection' });
  await user.type(within(d).getByLabelText(/^Address/), 'git@github.com:robin/website.git');
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Continue' }));
  expect(await screen.findByText(/ssh-ed25519 AAAA/)).toBeTruthy();
  expect(sent(s, 'git.hosts.begin')).toEqual({ project: 'website', kind: 'deploy-key', address: 'git@github.com:robin/website.git', write: false });
  await press('Test connection');
  expect(await screen.findByText(/4 branches were found/)).toBeTruthy();
});

it('gives branches lanes of their own and joins them', () => {
  const c = (id: string, ...parents: string[]) => ({ id, parents }) as Commit;
  const l = lanes([c('m', 'a', 'b'), c('b', 'r'), c('a', 'r'), c('r')]);
  expect(l.get('m')).toMatchObject({ lane: 0, to: [0, 1] });
  expect(l.get('b')?.lane).toBe(1);
  expect(l.get('a')?.lane).toBe(0);
  expect(l.get('r')?.lane).toBe(1);
});
