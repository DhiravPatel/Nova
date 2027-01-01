import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import updates from './mock.ts';
import { shorten } from './Support.tsx';
import type { Self, Status } from './types.ts';

const user = userEvent.setup();
const base: Status = { version: '0.1.0', channel: 'stable', repository: '', updates: true, unsupported: false, notices: [], earlier: [] };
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

const old = { version: '0.0.9', until: '2030-01-01T00:00:00Z', at: '2029-12-01T00:00:00Z', holes: [] };
const openHealth = async () => user.click(await screen.findByRole('tab', { name: 'Health' }));

it('UPD-03 says what each channel would mean now and changes it without a question', async () => {
  const server = await mock(updates);
  await renderApp(app, { texts });
  expect((await screen.findAllByText('Would offer NOVA 0.2.0 now.')).length).toBeGreaterThan(0);
  expect(screen.getByText(/It takes effect once it catches up/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Change to Early' }));
  await waitFor(() => expect(server.log.find((l) => l.action === 'upd.set-channel')?.input).toEqual({ channel: 'early' }));
  expect(await screen.findByRole('button', { name: 'Change to Stable' })).toBeTruthy();
});

it('UPD-07 shows the loss in numbers and sends the chosen records', async () => {
  const server = await show({ earlier: [old] });
  await user.click(await screen.findByRole('button', { name: 'Go back to 0.0.9' }));
  const dialog = await screen.findByRole('dialog');
  await user.click(await within(dialog).findByRole('radio', { name: /Use the records of that time/ }));
  expect(dialog.textContent).toContain('3 days, 1 person, 2 projects and 140 entries');
  expect(await problems()).toEqual([]);
  await user.click(within(dialog).getByRole('button', { name: 'Go back to 0.0.9' }));
  const ask = await screen.findByRole('alertdialog');
  await user.type(within(ask).getByRole('textbox'), '0.0.9');
  await user.click(within(ask).getByRole('button', { name: 'Go back to 0.0.9' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  await waitFor(() => expect(server.log.filter((l) => l.action === 'upd.back').at(-1)?.input).toMatchObject({ version: '0.0.9', records: 'of-then' }));
});

it('UPD-07-E1 offers only the records of that time when the earlier version cannot read the present ones', async () => {
  await mock(updates, ({ handle }) => {
    handle('upd.status', () => ({ ...base, earlier: [old] }));
    handle('upd.look-back', () => ({ version: '0.0.9', translated: false, unknown: [], message: 'The present records are too new.', lost: { since: old.at, days: 0, people: 0, projects: 0, entries: 1 } }));
  });
  await renderApp(app, { texts });
  await user.click(await screen.findByRole('button', { name: 'Go back to 0.0.9' }));
  expect(await screen.findByText('The present records are too new.')).toBeTruthy();
  expect(screen.queryByRole('radio', { name: /Keep the present records/ })).toBeNull();
});

it('UPD-07-E2 asks for a yes before going to a version with an attacked hole', async () => {
  await show({ earlier: [{ ...old, attacked: true, holes: [{ id: 'N1', title: 'Previews could show foreign ports', severity: 'critical' }] }] });
  await user.click(await screen.findByRole('button', { name: 'Go back to 0.0.9' }));
  const dialog = await screen.findByRole('dialog');
  await within(dialog).findByRole('radio', { name: /Keep the present records/ });
  const off = () => {
    const go = within(dialog).getByRole('button', { name: /^Go back to 0.0.9/ });
    return go.getAttribute('aria-disabled') === 'true' || go.hasAttribute('disabled');
  };
  expect(off()).toBe(true);
  await user.click(within(dialog).getByRole('checkbox', { name: /limit NOVA to the tunnel/ }));
  await waitFor(() => expect(off()).toBe(false));
});

it('UPD-07 stays paused after going back until a person decides', async () => {
  const server = await show({ paused: true });
  await user.click(await screen.findByRole('button', { name: 'Let NOVA update itself again' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'upd.go-on')).toBe(true));
});

it('UPD-05 names the part that does not answer and starts it again', async () => {
  const self: Self = {
    ok: false, at: new Date().toISOString(), version: '0.1.0', waiting: 0, running: 0, errors: [],
    parts: [{ id: 'sender', state: 'silent', ms: 0, memory: 0, canStart: true, message: 'Messages are not being sent.' }],
    memory: { used: 1, promised: 2, people: 1, shells: 0, over: false, known: true }, records: { size: 1, tooOld: true },
  };
  const server = await mock(updates, ({ handle }) => { handle('upd.self', () => self); });
  await renderApp(app, { texts });
  await openHealth();
  expect(await screen.findByText('One part of NOVA does not answer.')).toBeTruthy();
  expect(screen.getByText('Messages are not being sent.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Start again' }));
  expect(await screen.findByText('Start “Messages” again?')).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'upd.restart-part' && l.confirm)).toHaveLength(0);
});

it('UPD-06 shows what is left out and how to end safe mode', async () => {
  await mock(updates, ({ handle }) => {
    handle('upd.safe-mode', () => ({ active: true, now: { since: new Date().toISOString(), by: 'NOVA', reason: 'NOVA failed to start three times.' }, on: [], left: ['CTR'], broken: [], off: [], missed: ['Backup of the shop'] }));
  });
  await renderApp(app, { texts });
  await openHealth();
  expect(await screen.findByText('NOVA failed to start three times.')).toBeTruthy();
  expect(screen.getByText('sudo nova safe-mode --end')).toBeTruthy();
  expect(screen.getByText('Backup of the shop')).toBeTruthy();
});

it('INS-15 compares only on request and names the command', async () => {
  const server = await mock(updates);
  await renderApp(app, { texts });
  await openHealth();
  const button = await screen.findByRole('button', { name: 'Compare now' });
  expect(server.log.some((l) => l.action === 'upd.repair-check')).toBe(false);
  await user.click(button);
  expect(await screen.findByText('Edited by hand')).toBeTruthy();
  expect(screen.getByText('sudo nova repair --files')).toBeTruthy();
});

it('UPD-10 shows everything before it is stored, and stores only what was left in', async () => {
  const server = await mock(updates);
  await renderApp(app, { texts });
  await openHealth();
  await user.click(await screen.findByRole('button', { name: 'Collect facts' }));
  expect(await screen.findByText(/A job of \[person 1\] failed/)).toBeTruthy();
  expect(server.log.some((l) => l.action === 'upd.facts.store')).toBe(false);
  await user.click(screen.getByRole('checkbox', { name: 'Keep “States”' }));
  await user.type(screen.getByLabelText(/Remove lines with these words/), 'address');
  expect(screen.queryByText(/did not answer\./)).toBeNull();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Store as a file' }));
  await waitFor(() => expect(server.log.find((l) => l.action === 'upd.facts.store')?.input).toMatchObject({ parts: ['versions', 'errors'], without: ['address'] }));
  expect(await screen.findByText('nova-facts-1.txt')).toBeTruthy();
});

it('UPD-10 takes out whole lines, whatever the case', () => {
  expect(shorten('one\nTwo words\nthree', ['two'])).toBe('one\nthree');
});
