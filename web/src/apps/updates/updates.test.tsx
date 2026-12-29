import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import updates from './mock.ts';
import type { Status } from './types.ts';

const user = userEvent.setup();
const base: Status = { version: '0.1.0', channel: 'stable', repository: '', updates: true, unsupported: false, notices: [] };
const show = async (s: Partial<Status>) => {
  const server = await mock(updates, ({ handle }) => handle('upd.status', () => ({ ...base, ...s })));
  await renderApp(app, { texts });
  return server;
};

it('UPD-01-T01 shows what changes before what is new, and marks a hole that concerns this server', async () => {
  await mock(updates);
  await renderApp(app, { texts });
  const heads = (await screen.findAllByRole('heading', { level: 3 })).map((h) => h.textContent);
  expect(heads.indexOf('Works differently')).toBeLessThan(heads.indexOf('New'));
  expect(screen.getByText('Closes a security hole')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('UPD-01-E1 offers an upload when the list cannot be fetched', async () => {
  const server = await show({ checkedAt: new Date(0).toISOString(), problem: 'The list of versions was last seen 9 days ago.' });
  expect(await screen.findByText('The list of versions was last seen 9 days ago.')).toBeTruthy();
  const input = document.querySelector<HTMLInputElement>('input[type=file]')!;
  await user.upload(input, new File(['{"signed":1}'], 'versions.json', { type: 'application/json' }));
  await waitFor(() => expect(server.log.find((l) => l.action === 'upd.upload-list')?.input).toEqual({ what: 'versions', content: '{"signed":1}' }));
  expect(await problems()).toEqual([]);
});

it('UPD-01 says prominently that the own version is no longer supported', async () => {
  await show({ unsupported: true, supportedUntil: '2026-01-31T00:00:00Z' });
  expect((await screen.findByRole('alert')).textContent).toContain('NOVA 0.1.0 is no longer supported.');
});

it('UPD-02 updates after one question that names the way back', async () => {
  const server = await mock(updates);
  await renderApp(app, { texts });
  await user.click(await screen.findByRole('button', { name: 'Update to 0.2.0' }));
  const dialog = await screen.findByRole('alertdialog').catch(() => screen.findByRole('dialog'));
  expect(dialog.textContent).toContain('returns to 0.1.0 by itself');
  await user.type(within(dialog).getByRole('textbox'), '0.2.0');
  await user.click(within(dialog).getByRole('button', { name: 'Update to 0.2.0' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  await waitFor(() => expect(server.log.filter((l) => l.action === 'upd.install').at(-1)?.confirm).toEqual({ object: '0.2.0' }));
  expect(await screen.findByText('NOVA was updated to 0.2.0.', {}, { timeout: 4000 })).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Go back to 0.1.0' })).toBeTruthy();
});

it('UPD-02 tells that a broken version returned, and why', async () => {
  await show({ update: { id: 'u1', phase: 'returned', from: '0.1.0', to: '0.3.0', changed: new Date().toISOString(), reason: 'The new version did not answer.' } });
  expect((await screen.findByRole('alert')).textContent).toMatch(/NOVA 0\.3\.0 did not work\. NOVA returned to 0\.1\.0\..*did not answer/);
  expect(await problems()).toEqual([]);
});

it('UPD-04 opens a closed function only on request', async () => {
  const server = await mock(updates);
  await renderApp(app, { texts });
  await user.click(await screen.findByRole('button', { name: 'Open the function anyway' }));
  expect(await screen.findByText('Someone opened the function although the hole is not closed.')).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'upd.lift')).toHaveLength(1);
});
