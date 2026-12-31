import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import secrets from './mock.ts';

const user = userEvent.setup();

it('shows names and states, never values', async () => {
  await mock(secrets);
  const r = await renderApp(app, { texts });
  expect(await screen.findByText('DB_PASSWORD')).toBeTruthy();
  expect(screen.getByText('Ends in 5 days')).toBeTruthy();
  expect(screen.getByText('Also in a file')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.type(screen.getByLabelText('Search secrets'), 'zzz');
  expect(await screen.findByText('No secret matches.')).toBeTruthy();
  await user.clear(screen.getByLabelText('Search secrets'));
  await user.dblClick(await screen.findByText('STRIPE_KEY'));
  expect(r.params().secret).toBe('s2');
});

it('SCR01 T01 T02 T03: stores a generated value, and asks before a placeholder or an existing name', async () => {
  const s = await mock(secrets);
  await renderApp(app, { texts, params: { add: true } });
  const d = await screen.findByRole('dialog', { name: 'Store a secret' });
  await user.type(within(d).getByLabelText(/^Name/), 'PAY_KEY');
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Store secret' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'secrets.store')?.input).toMatchObject({ project: 'website1', name: 'PAY_KEY', envs: ['development'], generate: true, use: ['*'] }));
  expect(await screen.findByText('PAY_KEY')).toBeTruthy();

  await user.click(screen.getByRole('button', { name: 'Store a secret' }));
  const e = await screen.findByRole('dialog', { name: 'Store a secret' });
  await user.type(within(e).getByLabelText(/^Name/), 'DB_PASSWORD');
  await user.click(within(e).getByRole('radio', { name: 'Enter' }));
  await user.type(within(e).getByLabelText(/^Value/), 'changeme');
  await user.click(within(e).getByRole('button', { name: 'Store secret' }));
  expect(await within(e).findByText('This value looks like a placeholder.')).toBeTruthy();
  await user.click(within(e).getByRole('button', { name: 'Save anyway' }));
  await user.click(await within(e).findByRole('button', { name: 'Save as a new version' }));
  await waitFor(() => expect(s.log.filter((l) => l.action === 'secrets.store').at(-1)?.input).toMatchObject({ replace: true }));
});

it('SCR02 T01: gives a secret to a program as a file in memory', async () => {
  const s = await mock(secrets);
  await renderApp(app, { texts, params: { secret: 's1' } });
  await user.click(await screen.findByRole('button', { name: 'Give to a program' }));
  const d = await screen.findByRole('dialog', { name: 'Give DB_PASSWORD to a program' });
  await user.click(within(d).getByRole('radio', { name: 'File in memory' }));
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Give to a program' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'secrets.assign')?.input).toMatchObject({ target: '*', form: 'file', under: 'DB_PASSWORD' }));
});

it('SCR03 T01: shows a value after the name, the identity and a reason, and hides it again', async () => {
  const s = await mock(secrets);
  await renderApp(app, { texts, params: { secret: 's2' } });
  await user.click(await screen.findByRole('button', { name: 'Show or copy' }));
  const d = await screen.findByRole('dialog', { name: 'Look at STRIPE_KEY' });
  await user.click(within(d).getByRole('radio', { name: 'Show' }));
  await user.click(within(d).getByRole('button', { name: 'Show value' }));
  expect(s.log.some((l) => l.action === 'secrets.reveal')).toBe(false); // the reason is missing
  await user.type(within(d).getByLabelText(/What do you need/), 'moving');
  await user.click(within(d).getByRole('button', { name: 'Show value' }));
  const q = await screen.findByRole('alertdialog');
  const name = within(q).queryByRole('textbox');
  if (name) await user.type(name, 'STRIPE_KEY');
  await user.click(within(q).getByRole('button', { name: 'Show value' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  expect(await screen.findByText('example-value-of-the-mock')).toBeTruthy();
  expect(screen.getByRole('timer').textContent).toMatch(/Disappears in/);
  await user.click(screen.getByRole('button', { name: 'Hide now' }));
  await waitFor(() => expect(screen.queryByText('example-value-of-the-mock')).toBeNull());
});

it('SCR04 T04: a value of another service is entered, not generated', async () => {
  await mock(secrets);
  await renderApp(app, { texts, params: { secret: 's2' } });
  await user.click(await screen.findByRole('button', { name: 'Change value' }));
  const d = await screen.findByRole('dialog', { name: 'Change STRIPE_KEY everywhere' });
  expect(within(d).getByText('Create a new value at Stripe and leave the old one valid.')).toBeTruthy();
  expect(within(d).queryByRole('radio', { name: 'Generate' })).toBeNull();
  expect(await problems()).toEqual([]);
});

it('SCR05 T01 T02: takes over a file, sorted by the person', async () => {
  const s = await mock(secrets);
  await renderApp(app, { texts, params: { bring: true } });
  const d = await screen.findByRole('dialog', { name: 'Take over an environment file' });
  await user.click(await within(d).findByRole('button', { name: 'Look at the file' }));
  expect(await within(d).findByText('Line 9 is not complete.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('checkbox', { name: 'PUBLIC_URL' }));
  await user.click(within(d).getByRole('checkbox', { name: /Put \.env away/ }));
  await user.click(within(d).getByRole('button', { name: 'Take over' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'secrets.import')?.input).toMatchObject({ project: 'website1', env: 'development', file: '.env', version: 'v1', replace: true, ignore: true, pick: [{ name: 'PUBLIC_URL', secret: true }, { name: 'DB_PASSWORD', secret: true }, { name: 'SESSION_SECRET', secret: true }] }));
});

it('SCR03 E1: says that using and seeing are different rights', async () => {
  onlyPermissions(await mock(secrets), ['secrets.read']);
  await renderApp(app, { texts, params: { secret: 's1' } });
  expect((await screen.findByRole('button', { name: /Show or copy/ })).getAttribute('aria-disabled')).toBe('true');
  expect(screen.queryByRole('button', { name: 'Change value' })).toBeNull();
});

it('SCR07: filters by the place, also back to everything', async () => {
  await mock(secrets);
  const r = await renderApp(app, { texts });
  await user.click(await screen.findByRole('combobox', { name: 'Belongs to' }));
  await user.click(await screen.findByRole('option', { name: 'shop-api' }));
  expect(r.params().project).toBe('shopapi1');
  await waitFor(() => expect(screen.queryByText('DB_PASSWORD')).toBeNull());
  await user.click(screen.getByRole('combobox', { name: 'Belongs to' }));
  await user.click(await screen.findByRole('option', { name: 'Everything' }));
  expect(await screen.findByText('DB_PASSWORD')).toBeTruthy();
});
