import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import logs from './mock.ts';

const user = userEvent.setup();

it('LOG02 T01: offers the logs of services, kernel and files and follows one', async () => {
  const s = await mock(logs);
  const r = await renderApp(app, { texts });
  expect(await screen.findByText('Choose a source, or look at the errors of the last hour.')).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: /^nginx$/ }));
  expect(r.params()).toMatchObject({ sources: ['service:nginx.service'] });
  expect(await screen.findByText(/Connection refused/)).toBeTruthy();
  expect(screen.getByText('2 times')).toBeTruthy();
  expect(await problems()).toEqual([]);
  expect(s).toBeTruthy();
});

it('says when nothing was written', async () => {
  await mock(logs);
  await renderApp(app, { texts, params: { source: 'service:cron.service' } });
  expect(await screen.findByText('Nothing was written.')).toBeTruthy();
});

it('LOG10 T01 T02 T08: tests, refuses, adds, removes and brings back a pattern', async () => {
  const s = await mock(logs);
  await renderApp(app, { texts, params: { view: 'hiding' } });
  expect(await screen.findByText('GitHub token')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Add pattern' }));
  const d = await screen.findByRole('dialog');
  await user.type(within(d).getByLabelText(/^Name/), 'Too much');
  await user.type(within(d).getByLabelText(/^Pattern/), 'abc');
  await user.click(within(d).getByRole('button', { name: 'Test it' }));
  expect(await within(d).findByText('This pattern would hide 40 percent of all lines.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Add pattern' }));
  expect(await within(d).findByText(/It was not added/)).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Cancel' }));
  await user.click(screen.getByRole('button', { name: 'Remove Customer number' }));
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(s.log.some((l) => l.action === 'logs.hiding.add')).toBe(true));
});

it('LOG10 T06: people without the right do not see the patterns', async () => {
  onlyPermissions(await mock(logs), ['logs.read']);
  await renderApp(app, { texts, params: { view: 'hiding' } });
  expect(await screen.findByText('Choose a source, or look at the errors of the last hour.')).toBeTruthy();
  expect(screen.queryByRole('tab', { name: 'Hidden secrets' })).toBeNull();
});
