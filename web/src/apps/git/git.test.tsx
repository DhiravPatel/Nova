import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import { marks } from './marks.ts';
import git from './mock.ts';

const user = userEvent.setup();
const params = { project: 'website' };

it('GIT03 T01: shows what changed and keeps the choice of single lines', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params: { ...params, file: 'src/pages/index.astro' } });
  expect(await screen.findByText(/Closed on Mondays/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('checkbox', { name: 'Choose lines' }));
  await user.click(screen.getByRole('checkbox', { name: 'Take added line 21' }));
  await user.click(screen.getByRole('checkbox', { name: 'Take src/config.ts into the commit' }));
  await user.click(screen.getByRole('checkbox', { name: 'Take public/old-logo.svg into the commit' }));
  await user.type(screen.getByLabelText(/What did you change/), 'New hours');
  await user.click(screen.getByRole('button', { name: 'Commit 1 file' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'git.commit')?.input).toMatchObject({ message: 'New hours', files: [{ path: 'src/pages/index.astro', part: true, old: [4], new: [4], version: 'v1' }] }));
});

it('GIT04 T01 T03 T06: asks for the name, stops at secrets, records and takes back', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params });
  await user.type(await screen.findByLabelText(/What did you change/), 'New hours');
  await user.click(screen.getByRole('button', { name: 'Commit 3 files' }));
  const d = await screen.findByRole('dialog');
  await user.type(await within(d).findByLabelText(/^Name/), 'Robin');
  await user.type(within(d).getByLabelText(/^Email/), 'robin@example.org');
  await user.click(within(d).getByRole('button', { name: 'Save and continue' }));
  await user.click(await screen.findByRole('checkbox', { name: /src\/config.ts:1: aws key is harmless/ }));
  await user.type(screen.getByLabelText(/Why is it harmless/), 'Key of a test account');
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Commit 3 files' }));
  expect(await screen.findByText('No changes')).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'git.commit').at(-1)?.input).toMatchObject({ all: true, harmless: ['m1'], reason: 'Key of a test account' });
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(s.log.some((l) => l.action === 'git.commit.undo')).toBe(true));
});

it('GIT05 T01: asks for access in a dialog, never in the address, and sends', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params });
  await user.click(await screen.findByRole('button', { name: 'Send 1' }));
  const d = await screen.findByRole('dialog', { name: 'Sign in to github.com' });
  await user.type(within(d).getByLabelText(/^User name/), 'robin');
  await user.type(within(d).getByLabelText(/^Access token/), 'good');
  await user.click(within(d).getByRole('button', { name: 'Sign in' }));
  expect(await screen.findByText('1 commit was sent to origin/main.')).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'git.send').at(-1)?.input).toMatchObject({ access: { user: 'robin', secret: 'good', keep: true } });
});

it('GIT01 T05: shows the key of an unknown server before it connects', async () => {
  const s = await mock(git);
  await renderApp(app, { texts, params: { clone: true } });
  const d = await screen.findByRole('dialog', { name: 'Fetch a repository' });
  await user.type(within(d).getByLabelText(/^Address/), 'ext::sh -c id');
  await user.tab();
  expect(within(d).getByText(/Use an address that begins with/)).toBeTruthy();
  await user.clear(within(d).getByLabelText(/^Address/));
  await user.type(within(d).getByLabelText(/^Address/), 'git@github.com:robin/shop.git');
  await user.click(within(d).getByRole('button', { name: 'Fetch repository' }));
  const h = await screen.findByRole('dialog', { name: 'Is this really github.com?' });
  await user.click(await within(h).findByRole('radio'));
  await user.click(within(h).getByRole('button', { name: 'Trust this server' }));
  expect(await screen.findByText('The repository is in /home/robin/projects/shop.')).toBeTruthy();
  expect(s.log.some((l) => l.action === 'git.host.trust')).toBe(true);
});

it('GIT04 T09: shows the history with the files of a commit', async () => {
  await mock(git);
  const r = await renderApp(app, { texts, params: { ...params, tab: 'history' } });
  await user.dblClick(await screen.findByText('Add contact form'));
  await waitFor(() => expect(r.params().commit).toMatch(/^1a4f/));
  await user.click(await screen.findByRole('button', { name: 'src/pages/index.astro' }));
  expect(await screen.findByText(/Closed on Mondays/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('marks only the words that differ', () => {
  const m = marks([{ k: '-', t: 'const open = 8;', o: 1 }, { k: '+', t: 'const open = 7;', n: 1 }]);
  expect(m.get(0)?.filter((x) => x.on).map((x) => x.text).join('')).toBe('8');
  expect(m.get(1)?.filter((x) => x.on).map((x) => x.text).join('')).toBe('7');
});
