import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, problems, renderApp } from '@/testing';
import { known } from './actions.ts';
import texts from './en.json';
import app from './index.ts';
import audit from './mock.ts';
import type { LogState } from './types.ts';

const user = userEvent.setup();
const open = async (params = {}) => {
  const server = await mock(audit);
  const view = await renderApp(app, { texts, params });
  return { server, view };
};

it('AUD-01 has one sentence for every known action', () => {
  const flat = Object.keys(texts.do);
  expect(flat.sort()).toEqual([...known].sort());
});

it('AUD-01-T01 tells who did what, with the result', async () => {
  await open();
  expect((await screen.findAllByText('Moved old-photos to the trash')).length).toBeGreaterThan(0);
  expect(screen.getAllByText('Changed the server setting “Shortest password” from 12 to 14').length).toBeGreaterThan(0);
  expect(screen.getAllByText('Delete /etc/nginx permanently').length).toBeGreaterThan(0);
  expect(screen.getAllByText('Used “Water the garden” on roses').length).toBeGreaterThan(0);
  expect(screen.getAllByText('NOVA itself').length).toBeGreaterThan(0);
  expect(await problems()).toEqual([]);
});

it('AUD-01-T03 says that a cut off action has an unknown end', async () => {
  await open({ result: 'unknown' });
  const row = (await screen.findAllByText('Restart the container shop-db'))[0]!;
  expect(screen.getAllByText('Not known whether it finished').length).toBeGreaterThan(1);
  await user.click(row);
  const d = await screen.findByRole('dialog');
  expect(d.textContent).toContain('Look at the object itself');
  expect(await problems()).toEqual([]);
});

it('AUD-01 searches with the words of the sentences, which the server does not know', async () => {
  const { server, view } = await open();
  await screen.findAllByText('Moved old-photos to the trash');
  await user.type(screen.getByRole('textbox', { name: 'Search the log' }), 'to the trash');
  await waitFor(() => expect(view.params().text).toBe('to the trash'));
  await waitFor(() => expect(screen.queryByText('Saved the file docker-compose.yml')).toBeNull());
  const asked = server.log.filter((l) => l.action === 'audit.list').at(-1)!.input as { actions: string[] };
  expect(asked.actions).toContain('files.trash');
  expect(asked.actions.every((a) => /trash/.test(a) || a === 'runtimes.unused.remove')).toBe(true);
  expect(screen.getAllByText('Moved old-photos to the trash').length).toBeGreaterThan(0);
});

it('AUD-01 filters by object and goes back', async () => {
  const { view } = await open({ entry: 'e2000' });
  await user.click(await screen.findByRole('button', { name: 'Show everything about this object' }));
  await waitFor(() => expect(view.params()).toMatchObject({ object: 'FIL:old-photos', objectName: 'old-photos', time: 'all' }));
  await user.click(await screen.findByRole('button', { name: 'Show all objects' }));
  expect(view.params()).toEqual({ time: 'all' });
});

it('AUD-01 says that nothing matches and offers everything', async () => {
  const { view } = await open({ text: 'zzz' });
  await user.click((await screen.findAllByRole('button', { name: 'Clear search' })).at(-1)!);
  await waitFor(() => expect(view.params()).toEqual({ time: 'all' }));
});

it('AUD-01 checks the chain', async () => {
  const { server } = await open({ check: true });
  const d = await screen.findByRole('dialog');
  expect(await within(d).findByText('The chain holds. 920 entries were checked.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Check now' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'audit.check')).toBe(true));
  expect(await problems()).toEqual([]);
});

it('AUD-04 shows a broken chain before everything else', async () => {
  const bad: LogState = {
    entries: 20, firstAt: '2026-01-01T00:00:00Z', keepDays: 365, looks: 'sensitive', removed: null,
    check: { at: '2026-02-01T00:00:00Z', ok: false, checked: 20, missing: 4, breaks: [{ kind: 'missing', seq: 9, at: '2026-01-05T00:00:00Z', after: '2026-01-02T00:00:00Z', missing: 4 }] },
  };
  await mock(audit, ({ handle }) => handle('audit.state', () => bad));
  await renderApp(app, { texts });
  expect((await screen.findByRole('alert')).textContent).toContain('changed from outside of NOVA');
  await user.click(screen.getByRole('button', { name: 'Show the check' }));
  expect((await screen.findByRole('dialog')).textContent).toMatch(/4 entries between .* are missing/);
});

it('AUD-02 compares in a table, and keeps a filter', async () => {
  const { server, view } = await open({ result: 'refused' });
  await user.click(await screen.findByRole('radio', { name: 'Table' }));
  await waitFor(() => expect(view.params().form).toBe('table'));
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Saved filters' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Save this filter' }));
  await user.type(within(await screen.findByRole('dialog')).getByLabelText(/^Name/), 'Refused');
  await user.click(screen.getByRole('button', { name: 'Save this filter' }));
  await waitFor(() => expect(server.log.find((l) => l.action === 'audit.filters.save')?.input).toEqual({ name: 'Refused', shared: false, chosen: { result: 'refused', form: 'table' } }));
});

it('AUD-03 tells the life of one thing, with all its names and what happened elsewhere', async () => {
  await open({ history: 'file:FIL:old-photos', name: 'old-photos' });
  expect(await screen.findByText(/Names so far: old-photos.*photos/)).toBeTruthy();
  expect(screen.getByText('Changed elsewhere, for example in a terminal')).toBeTruthy();
  expect(screen.getByText('Its creation lies before NOVA was installed.')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('AUD-06 shows what a rule means, and warns before a shorter time', async () => {
  const { server } = await open({ rules: true });
  const d = await screen.findByRole('dialog');
  const days = await within(d).findByLabelText(/Keep entries for/);
  await user.clear(days);
  await user.type(days, '20');
  await user.click(within(d).getByRole('button', { name: 'Save the rules' }));
  expect(server.log.some((l) => l.action === 'audit.rules.set')).toBe(false);
  await user.clear(days);
  await user.type(days, '90');
  expect(within(d).getByText(/All Owners are told/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Save the rules' }));
  await waitFor(() => expect(server.log.find((l) => l.action === 'audit.rules.set')?.input).toMatchObject({ keepDays: 90, addresses: 'shortened' }));
});

it('AUD-06 shows people what is stored about them', async () => {
  await open({ mine: true });
  await user.click(await screen.findByRole('button', { name: 'What is stored' }));
  expect((await screen.findByRole('dialog')).textContent).toContain('203.0.113.0/24');
  expect(await problems()).toEqual([]);
});
