import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import projects from './mock.ts';

const user = userEvent.setup();
const sent = (s: Awaited<ReturnType<typeof mock>>, action: string) => s.log.filter((l) => l.action === action).at(-1)?.input;

it('RUN04: a broken environment is named and made anew in one click', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { project: 'shopapi1', tab: 'dependencies' } });
  expect(await screen.findByText('This environment points to a version that was removed.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Make it anew' }));
  await waitFor(() => expect(sent(s, 'projects.environment.make')).toEqual({ project: 'shopapi1', place: 'inside' }));
});

it('RUN05: names who is affected, what changes, and offers a trial, a date and a pause', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { runtimes: true } });
  expect(await screen.findByText('The version calendar has not been updated for two months.')).toBeTruthy();
  expect(screen.getByText(/Also used by reports/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'What changes with Python 3.14' }));
  expect(await screen.findByText(/distutils is gone/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Try 3.14.2' }));
  expect(await screen.findByText('The checks of the project fail with 3.14.2.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Warning' }));
  const d = await screen.findByRole('dialog', { name: 'Warning for “shop-api”' });
  await user.type(within(d).getByLabelText(/^Reason/), 'We move in spring');
  await user.click(within(d).getByRole('button', { name: 'Postpone' }));
  expect(await screen.findByText(/Postponed: We move in spring/)).toBeTruthy();
  expect(sent(s, 'projects.support.later')).toMatchObject({ project: 'shopapi1', lang: 'python', line: '3.11', reason: 'We move in spring' });
  await user.click(screen.getByRole('button', { name: 'Update calendar' }));
  await waitFor(() => expect(screen.queryByText('The version calendar has not been updated for two months.')).toBeNull());
});

it('RUN05: who may not change the server sees no buttons for the calendar', async () => {
  const s = await mock(projects);
  onlyPermissions(s, ['projects.read', 'runtimes.read']);
  await renderApp(app, { texts, params: { runtimes: true } });
  expect(await screen.findByText(/A person who may change the settings/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Update calendar' })).toBeNull();
  expect(screen.queryByRole('button', { name: /to the trash/ })).toBeNull();
});

it('RUN06: chooses only the certain ones, and the trash gives back', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { runtimes: true } });
  expect(await screen.findByRole('checkbox', { name: /Node\.js 20\.9\.0/ })).toHaveProperty('ariaChecked', 'true');
  expect(screen.getByRole('checkbox', { name: /Node\.js 25\.1\.0/ })).toHaveProperty('ariaChecked', 'false');
  await user.click(screen.getByRole('button', { name: /^Move .* to the trash$/ }));
  await waitFor(() => expect(sent(s, 'runtimes.unused.remove')).toEqual({ items: [{ kind: 'version', id: 'node 20.9.0' }] }));
  await user.click(await screen.findByRole('button', { name: 'Put back' }));
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Put back' })).toBeNull());
  expect(await problems()).toEqual([]);
});

it('RUN08: says what is sent, shows the urgent ones first with the way out, and decides', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { project: 'website1', tab: 'dependencies' } });
  expect(await screen.findByText(/only the names and versions of packages/)).toBeTruthy();
  expect(await screen.findByText(/Not checked yet/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Check now' }));
  expect(await screen.findByText('It comes with express. Update that one to get rid of it.')).toBeTruthy();
  const urgent = screen.getAllByText(/^(Solve now|Solve soon)$/).map((x) => x.textContent);
  expect(urgent).toEqual(['Solve now', 'Solve soon']);
  expect(screen.getByText(/There is no corrected version yet/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Prepare a branch' }));
  expect(await screen.findByText('The branch “nova/upgrade-qs-6.5.3” is ready.')).toBeTruthy();
  await user.click(screen.getAllByRole('button', { name: 'Decide' })[0]!);
  const d = await screen.findByRole('dialog', { name: 'What about qs?' });
  await user.type(within(d).getByLabelText(/^Reason/), 'Never called');
  await user.click(within(d).getByRole('button', { name: 'Save decision' }));
  await user.click(await screen.findByRole('button', { name: '1 entry put aside' }));
  expect(await screen.findByText(/Never called/)).toBeTruthy();
  expect(sent(s, 'projects.weaknesses.keep')).toMatchObject({ weakness: 'GHSA-1111-2222-3333', package: 'qs', kind: 'aside', reason: 'Never called' });
});
