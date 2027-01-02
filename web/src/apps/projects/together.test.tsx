import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { around, mock, onlyPermissions, problems, renderApp, startFeeds } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import projects from './mock.ts';

const user = userEvent.setup();
const open = (params = {}) => renderApp(app, { texts, params: { project: 'website1', ...params } });
const confirm = async (name: string, verb: string) => {
  const d = await screen.findByRole('alertdialog');
  const field = within(d).queryByRole('textbox');
  if (field) await user.type(field, name);
  await user.click(within(d).getByRole('button', { name: verb }));
};

it('PRJ-07: adds a person, and says that a developer without an account has no files', async () => {
  const s = await mock(projects);
  await open({ tab: 'people' });
  expect(await screen.findByText('Kim Example')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Add a person' }));
  const d = await screen.findByRole('dialog', { name: 'Add a person' });
  await user.type(within(d).getByLabelText(/^Person/), 'Lee Example');
  await user.click(within(d).getByRole('combobox', { name: /^Role/ }));
  await user.click(await screen.findByRole('option', { name: 'Developer' }));
  await user.click(within(d).getByRole('button', { name: 'Add this person' }));
  await user.click(await within(d).findByRole('button', { name: 'Add them without an account' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(s.log.filter((l) => l.action === 'projects.members.set').map((l) => (l.input as { anyway?: boolean }).anyway)).toEqual([undefined, true]);
});

it('PRJ-07: taking somebody out asks first', async () => {
  const s = await mock(projects);
  await open({ tab: 'people' });
  await user.click(await screen.findByRole('button', { name: 'Remove Kim Example' }));
  await confirm('Kim Example', 'Remove');
  await waitFor(() => expect(s.log.some((l) => l.action === 'projects.members.remove')).toBe(true));
});

it('PRJ-07: a member from another account may start it, and sees neither files nor settings', async () => {
  const s = await mock(projects, (api) => api.stream('projects.watch', (_, c) => c.send({ projects: [{ id: 'website1', name: 'website', dir: '/home/kim/website', account: 'kim', source: 'template', origin: '', language: 'node', framework: '', state: 'ready', trusted: true, readOnly: false, autoStart: false, decided: false, createdAt: '', activeAt: '', parts: [], owner: 'Kim', mine: false, runs: true, busy: false, ports: [] }] })));
  onlyPermissions(s, ['projects.read', 'projects.run']);
  await open();
  expect(await screen.findByRole('button', { name: 'Start' })).toBeTruthy();
  expect(screen.getByText(/They run with the rights of that account/)).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Settings' })).toBeNull();
});

it('PRJ-13: shows what is missing, and a person can say why a point does not count', async () => {
  await mock(projects);
  await open();
  expect(await screen.findByText('There is no fresh backup')).toBeTruthy();
  expect(screen.getByText('The certificate could not be checked.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Say something about: There is no fresh backup' }));
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText(/^Why/), 'The host makes copies');
  await user.click(within(d).getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(screen.queryByText('There is no fresh backup')).toBeNull());
  expect(await problems()).toEqual([]);
});

it('PRJ-11: says what needs the project before it is put to rest, and wakes it up again', async () => {
  const s = await mock(projects);
  const stop = startFeeds();
  await open();
  await user.click(await screen.findByRole('button', { name: 'More' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Put to rest' }));
  const d = await screen.findByRole('dialog', { name: 'Put website to rest' });
  expect(await within(d).findByText('shop-api uses port 3000 of website.')).toBeTruthy();
  const go = () => within(d).getByRole('button', { name: 'Put it to rest' });
  await user.click(go());
  expect(s.log.some((l) => l.action === 'projects.rest')).toBe(false);
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('checkbox', { name: /I have read this/ }));
  await user.click(go());
  await confirm('website', 'Put it to rest');
  expect(await screen.findByText('A last backup was made.')).toBeTruthy();
  await user.click(screen.getAllByRole('button', { name: 'Close' }).at(-1)!);
  await user.click(await screen.findByRole('button', { name: 'Wake it up' }));
  await waitFor(() => expect(s.log.some((l) => l.action === 'projects.wake')).toBe(true));
  stop();
});

it('COL-01: marks a project that somebody else has open', async () => {
  await mock(projects);
  around.set({ off: false, mine: 'present', people: [{ person: 'kim', name: 'Kim Example', state: 'present', open: [{ kind: 'project', id: 'website1', name: 'website' }], changing: [] }] });
  await renderApp(app, { texts });
  expect(await screen.findByText('Open: Kim Example')).toBeTruthy();
  around.set(null);
});
