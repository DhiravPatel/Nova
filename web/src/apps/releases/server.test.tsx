import { screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AppDef } from '@/sdk';
import { problems, setDesktop } from '@/testing';
import { changed, click, confirm, fails, lastOf, open, sent, user } from './releases.fixture.ts';
import app from './index.ts';
import type { Preview, RunDetails } from './types.ts';

/** What the real server says and wants beyond the usual way (docs/api-releases.md, "Additions"). */
const none = { open: () => false, app: () => undefined, apps: () => [], pin() {} };
afterEach(() => setDesktop(none));
const desktop = () => {
  const opened = vi.fn(() => true);
  setDesktop({ ...none, open: opened, apps: () => ['projects', 'git', 'backups', 'domains'].map((id) => ({ ...app, id }) as AppDef) });
  return opened;
};
const steps = [{ name: '20261231_drop', file: 'prisma/migrations/20261231_drop/migration.sql', dangers: ['drop-table'], what: 'orders_old' }];
const detail = (more: Partial<RunDetails>) => changed('releases.get', (r: RunDetails) => ({ ...r, ...more }));
const failed = (code: string, data = {}) => detail({ error: { code, message: `Said by the server: ${code}`, status: 409, data } });

describe('answers of the real server', () => {
  it('DEP-12: a group is released and taken back together only when somebody asks for it', async () => {
    const { s, r } = await open({ app: 'shop', env: 'test', ask: 'release' });
    await screen.findByText('Already built. This release is quick.');
    await click('Also release the other applications of “Shop”', 'checkbox');
    await click('Release to Test');
    await confirm('Release to Test', 'Shop');
    await waitFor(() => expect(lastOf(s, 'releases.start')).toMatchObject({ app: 'shop', group: true }));
    r.unmount();
    const b = await open({ app: 'shop', env: 'production', ask: 'back' });
    await click('Also go back with the other applications of “Shop”', 'checkbox');
    await click(/^Go back to/);
    await waitFor(() => expect(lastOf(b.s, 'releases.back')).toMatchObject({ app: 'shop', group: true }));
  });

  it.each([
    ['DEP-NO-COPY', 'I release without a copy of the database.', 'copy'],
    ['DEP-22-E1', 'I release although the disk is nearly full.', 'disk'],
    ['DEP-12-E1', 'I release although values are missing.', 'variables'],
    ['DEP-07-E1', 'I release although the memory is tight.', 'memory'],
    ['DEP-DANGEROUS-STEP', 'I have read the dangerous database steps.', 'dangerous'],
  ])('%s: the refusal becomes a box to tick, and its word is sent', async (code, label, word) => {
    const { s } = await open({ app: 'shop', env: 'test', ask: 'release' }, 'ready', fails('releases.start', code, 'Refused.', { data: { steps } }));
    await screen.findByText('Already built. This release is quick.');
    expect(screen.queryByRole('checkbox', { name: label })).toBeNull();
    await click('Release to Test');
    await click(label, 'checkbox');
    await click('Release to Test');
    await waitFor(() => expect(sent(s, 'releases.start')).toHaveLength(2));
    expect(sent(s, 'releases.start')[0]!.input).not.toHaveProperty('anyway');
    expect(lastOf(s, 'releases.start')).toMatchObject({ anyway: [word] });
  });

  it('warnings that the server does not refuse are read, but never sent as "anyway"', async () => {
    const { s } = await open({ app: 'shop', env: 'test', ask: 'release' }, 'ready', changed('releases.preview', (p: Preview) => ({ ...p, warnings: ['older', 'jump', 'no-database-step', 'shared', 'dangerous'], variables: { ...p.variables, missing: [], shared: ['Production'] } })));
    expect(await screen.findByText('The same data is used in Production.')).toBeTruthy();
    for (const box of within(screen.getByRole('dialog')).getAllByRole('checkbox', { name: /^I / })) await user.click(box);
    await click('Release to Test');
    await confirm('Release to Test', 'Shop');
    await waitFor(() => expect(lastOf(s, 'releases.start')).toMatchObject({ anyway: ['dangerous'] }));
  });

  it.each([['DEP-NO-COPY', 'I release without a copy of the database.'], ['DEP-DANGEROUS-STEP', 'I have read the dangerous database steps.'], ['DEP-22-E1', 'I release although the disk is nearly full.']])('%s on a run: "anyway" leads to the box, and does not tick it', async (code, label) => {
    const { r } = await open({ run: 'run-5' }, 'ready', failed(code, { steps }));
    expect(await screen.findByText(`Said by the server: ${code}`)).toBeTruthy();
    expect(screen.getByText('Removes a table')).toBeTruthy();
    await click('Release anyway');
    expect(r.params()).toMatchObject({ app: 'shop', ask: 'release' });
    expect((await screen.findByRole('checkbox', { name: label })).getAttribute('aria-checked')).toBe('false');
  });

  it('a run shows its warnings, its own measured numbers and its database steps', async () => {
    await open({ run: 'run-5' }, 'ready', detail({
      state: 'watching', error: undefined, warnings: ['left-out', 'no-copy', 'worse', 'slower', 'something-new'], switchedAt: new Date(Date.now() - 60_000).toISOString(), endedAt: undefined,
      watchUntil: new Date(Date.now() + 4 * 60_000 - 5000).toISOString(), before: { requests: 1200, errors: 0.5, ms: 80 }, after: { requests: 640, errors: 7.5, ms: 310 }, database: steps as RunDetails['database'],
    }));
    for (const x of ['Files that hold secrets were left out of the release.', 'No copy of the database was made.', 'The new version answers much more slowly than the former one.']) expect(await screen.findByText(x)).toBeTruthy();
    expect(screen.queryByText(/something-new/)).toBeNull();
    const table = await screen.findByRole('table', { name: 'After the switch' });
    for (const x of [/^0\.5\s%$/, /^7\.5\s%$/, '640', '1,200']) expect(within(table).getByText(x)).toBeTruthy();
    expect(screen.getByText(/NOVA watches for another 4 min/)).toBeTruthy();
    await click('Changes', 'tab');
    expect(await screen.findByText('Removes a table')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });

  it.each([
    ['DEP-NOT-TRUSTED', { project: 'shopapi1' }, 'Open the project', ['projects', { project: 'shopapi1' }]],
    ['DEP-NO-COMMIT', {}, 'Open Git', ['git', { project: 'shopapi1' }]],
    ['DEP-NO-COPY', {}, 'Set up a backup', ['backups', { project: 'shopapi1', start: true }]],
    ['DEP-SECRET-FILES', { names: ['.env'] }, 'Open the variables', ['projects', { project: 'shopapi1', tab: 'settings' }]],
  ] as const)('%s leads to the application that helps', async (code, data, button, [id, params]) => {
    const opened = desktop();
    await open({ run: 'run-5' }, 'ready', failed(code, data));
    await screen.findByText(`Said by the server: ${code}`);
    await click(button);
    expect(opened.mock.lastCall?.slice(0, 2)).toEqual([id, expect.objectContaining(params)]);
  });

  it.each([
    ['DEP-NO-CHECK', {}, 'Open the proof of health', { tab: 'settings', part: 'checks' }],
    ['DEP-HOST-ACCESS', {}, 'Open the automatic releases', { tab: 'settings', part: 'triggers' }],
    ['DEP-HOST-CHANGED', {}, 'Open the automatic releases', { tab: 'settings', part: 'triggers' }],
    ['DEP-SECRET-IN-IMAGE', { names: ['PAYMENT_KEY'] }, 'Open the build settings', { tab: 'settings', part: 'build' }],
    ['DEP-INTERRUPTED', {}, 'Release again', { ask: 'release' }],
    ['DEP-NOTHING-BEFORE', {}, 'Release a repaired version', { ask: 'release' }],
    ['DEP-PROGRAM-ENDED', { run: 'run-long' }, 'Show the log', { run: 'run-long' }],
    ['DEP-UNHEALTHY', { run: 'run-long' }, 'Show the log', { run: 'run-long' }],
    ['DEP-BUILD-FAILED', { run: 'run-long' }, 'Show the log', { run: 'run-long' }],
  ])('%s offers the step that helps', async (code, data, button, params) => {
    const { r } = await open({ run: 'run-5' }, 'ready', changed('releases.get', (x: RunDetails) => (x.id === 'run-5' ? { ...x, steps: x.steps.map((s) => ({ ...s, cause: undefined })), error: { code, message: `Said by the server: ${code}`, status: 409, data } } : x)));
    const said = (await screen.findByText(`Said by the server: ${code}`)).closest<HTMLElement>('.gap-2')!;
    if ('names' in data) expect(within(said).getByText('It is about PAYMENT_KEY.')).toBeTruthy();
    await user.click((await screen.findAllByRole('button', { name: button })).at(-1)!);
    expect(r.params()).toMatchObject(params);
  });

  it('DEP-GUARDED: a release that is needed again leads back to a fresh list', async () => {
    const { s } = await open({ app: 'shop', tab: 'settings', part: 'storage' }, 'ready', fails('releases.clean', 'DEP-GUARDED', 'A chosen release is in use now.'));
    await user.click(await screen.findByRole('checkbox', { name: /Remember the basket/ }));
    await click(/^Remove and free/);
    expect(await screen.findByText('A chosen release is in use now.')).toBeTruthy();
    const before = sent(s, 'releases.clean.plan').length;
    await click('Look at the list again');
    await waitFor(() => expect(sent(s, 'releases.clean.plan').length).toBeGreaterThan(before));
    expect(screen.getByRole('checkbox', { name: /Remember the basket/ }).getAttribute('aria-checked')).toBe('false');
  });

  it('everything else shows message and next step of the server', async () => {
    await open({ run: 'run-5' }, 'ready', detail({ error: { code: 'DEP-SOMETHING', message: 'The folder is locked.', next: 'Wait a minute.', status: 409 } }));
    expect(await screen.findByText('The folder is locked.')).toBeTruthy();
    expect(screen.getByText('Wait a minute.')).toBeTruthy();
  });
});
