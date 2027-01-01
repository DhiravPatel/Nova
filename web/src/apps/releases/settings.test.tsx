import { screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { loadTexts, registerTexts } from '@/i18n';
import { fault } from '@/mock';
import type { AppDef } from '@/sdk';
import { mock, onlyPermissions, problems, renderApp, renderIn, setDesktop } from '@/testing';
import { ProjectReleases } from '@/shared/releases';
import { click, confirm, fails, lastOf, open, sent, type, user } from './releases.fixture.ts';
import texts from './en.json';
import app from './index.ts';
import { releases } from './mock.ts';

const settings = (part: string, more = {}) => open({ app: 'shop', tab: 'settings', part, ...more });
const none = { open: () => false, app: () => undefined, apps: () => [], pin() {} };
afterEach(() => setDesktop(none));

describe('settings', () => {
  it.each(['build', 'checks', 'database', 'triggers', 'environments', 'switch', 'storage', 'end'])('%s has no problems for people who use aids', async (part) => {
    await settings(part);
    await waitFor(() => expect(screen.queryAllByRole('heading', { level: 2 }).length).toBeGreaterThan(0));
    expect(await problems()).toEqual([]);
  });
  it('build: limits with 0 as in the settings, and undo with the former values', async () => {
    const { s } = await settings('build');
    await type(/^Most memory/, '64');
    await click('Save limits');
    expect(await screen.findByText('Choose 0, or at least 128 MB.')).toBeTruthy();
    expect(sent(s, 'apps.edit')).toEqual([]);
    await type(/^Most memory/, '1024');
    await type(/^Variables for the build/, 'PUBLIC_URL\nSITE');
    await click('Save limits');
    await waitFor(() => expect(lastOf(s, 'apps.edit')).toEqual({ app: 'shop', build: { memoryMB: 1024, minutes: 0, variables: ['PUBLIC_URL', 'SITE'], packages: true } }));
    await click('Undo');
    await waitFor(() => expect(lastOf(s, 'apps.edit')).toEqual({ app: 'shop', build: { memoryMB: 0, minutes: 0, variables: [], packages: true } }));
  });
  it('DEP-08-T05: the checks are paused only with a reason, and that stays visible', async () => {
    const { s } = await settings('checks');
    await click('Pause the checks');
    const d = await screen.findByRole('dialog');
    await user.click(within(d).getByRole('button', { name: 'Pause the checks' }));
    expect(sent(s, 'apps.edit')).toEqual([]);
    await user.type(within(d).getByRole('textbox'), 'The check itself is broken');
    await user.click(within(d).getByRole('button', { name: 'Pause the checks' }));
    await waitFor(() => expect(lastOf(s, 'apps.edit')).toEqual({ app: 'shop', checksPaused: { on: true, reason: 'The check itself is broken' } }));
    expect(await screen.findByText('The checks are paused.')).toBeTruthy();
    await click('Switch on again');
    await waitFor(() => expect(lastOf(s, 'apps.edit')).toEqual({ app: 'shop', checksPaused: { on: false, reason: '' } }));
  });
  it('DEP-11: database steps want the name of the application', async () => {
    const { s } = await settings('database');
    await click('Copy the database first', 'checkbox');
    expect(await screen.findByText('Without a copy, a failed step cannot be undone.')).toBeTruthy();
    await click('Save database steps');
    await confirm('Save database steps', 'Shop');
    await waitFor(() => expect(lastOf(s, 'apps.database.set')).toMatchObject({ app: 'shop', name: 'Shop', database: { when: 'before', copy: false, minutes: 10, step: { command: 'npx prisma migrate deploy' } } }));
  });
  it('DEP-03-T01: the secret of the message is shown once', async () => {
    const { s } = await settings('triggers', { env: 'production' });
    await click('Release automatically');
    await click('Save');
    await user.type(await screen.findByLabelText(/code/i, { selector: 'input' }), '123456{Enter}');
    expect(await screen.findByText('whsec-example-5d1c9f0a72')).toBeTruthy();
    expect(lastOf(s, 'apps.triggers.set')).toEqual({ app: 'shop', env: 'production', trigger: { when: 'checks', branch: 'main', paths: [], how: 'message', paused: false } });
    expect(screen.getByRole('button', { name: 'Done' }).getAttribute('aria-disabled')).toBe('true');
    await click('I have stored the secret.', 'checkbox');
    await click('Done');
    await waitFor(() => expect(screen.queryByText('whsec-example-5d1c9f0a72')).toBeNull());
  });
  it('DEP-03-E2: lists refused messages', async () => {
    await settings('triggers', { env: 'test' });
    expect(await screen.findByText('2 messages were refused')).toBeTruthy();
    expect(screen.getByText('The signature was wrong.')).toBeTruthy();
  });
  it('DEP-12: shared data needs a clear yes', async () => {
    const { s } = await settings('environments');
    await click('Add an environment');
    await type(/^Label/, 'Review');
    await click(/Shared data/, 'radio');
    const d = await screen.findByRole('dialog');
    const button = () => within(d).getByRole('button', { name: 'Add an environment' });
    expect(button().getAttribute('aria-disabled')).toBe('true');
    await click('I know that both environments change the same data.', 'checkbox');
    await user.click(button());
    await waitFor(() => expect(lastOf(s, 'apps.env.set')).toEqual({ app: 'shop', env: 'review', new: true, label: 'Review', colour: 'blue', strict: false, values: 'test', data: 'shared', anyway: true }));
  });
  it('DEP-ENV-SHARED: a refusal asks as well, and undo returns to shared data', async () => {
    const { s } = await open({ app: 'ledger', tab: 'settings', part: 'environments' }, 'ready', (api) => {
      let first = true;
      const { handlers } = api as unknown as { handlers: Map<string, (i: unknown, c: unknown) => unknown> };
      const usual = handlers.get('apps.env.set')!;
      api.handle('apps.env.set', (i, c) => { if (first) { first = false; throw fault('DEP-ENV-SHARED', 'What is tried here would change the data of another environment.'); } return usual(i, c); });
    });
    const save = async () => user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Save environment' }));
    await click('Change Production');
    expect(screen.queryByRole('checkbox', { name: /^I know/ })).toBeNull();
    await save();
    expect(lastOf(s, 'apps.env.set')).not.toHaveProperty('anyway');
    expect(await screen.findByText('What is tried here would change the data of another environment.')).toBeTruthy();
    await click('I know that both environments change the same data.', 'checkbox');
    await save();
    await waitFor(() => expect(lastOf(s, 'apps.env.set')).toMatchObject({ data: 'shared', anyway: true }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await click('Change Production');
    await click(/Own data/, 'radio');
    await save();
    await waitFor(() => expect(lastOf(s, 'apps.env.set')).toMatchObject({ data: 'own' }));
    expect(lastOf(s, 'apps.env.set')).not.toHaveProperty('anyway');
    await user.click((await screen.findAllByRole('button', { name: 'Undo' })).at(-1)!);
    await waitFor(() => expect(lastOf(s, 'apps.env.set')).toMatchObject({ data: 'shared', anyway: true }));
  });
  it('DEP-12: a removed environment can come back', async () => {
    const { s } = await settings('environments');
    await click('Remove Test');
    await confirm('Remove Test');
    await click('Bring back Test');
    await waitFor(() => expect(lastOf(s, 'apps.env.back')).toEqual({ app: 'shop', env: 'test', name: 'Test' }));
    expect(await screen.findByRole('button', { name: 'Remove Test' })).toBeTruthy();
  });
  it('DEP-07, DEP-09: how visitors move over and what is watched', async () => {
    const { s } = await settings('switch', { env: 'production' });
    await type(/^Visitors who try it first/, '60');
    await click('Save switching');
    expect(await screen.findByText('Choose a number from 0 to 50.')).toBeTruthy();
    await type(/^Visitors who try it first/, '10');
    await click('Save switching');
    await waitFor(() => expect(lastOf(s, 'apps.env.set')).toEqual({ app: 'shop', env: 'production', strategy: 'beside', finishSec: 30, trial: 10 }));
    await click('Errors', 'checkbox');
    await click('Save watching');
    await waitFor(() => expect(lastOf(s, 'apps.env.set')).toEqual({ app: 'shop', env: 'production', watch: { minutes: 10, signs: ['checks', 'restarts', 'errors'], then: 'back' } }));
  });
  it('DEP-22: removes only what is chosen', async () => {
    const { s } = await settings('storage');
    const box = await screen.findByRole('checkbox', { name: /Remember the basket/ });
    expect(screen.queryByRole('checkbox', { name: /Add a search for products/ })).toBeNull();
    await user.click(box);
    await click(/^Remove and free/);
    await waitFor(() => expect(lastOf(s, 'releases.clean')).toEqual({ app: 'shop', releases: [expect.stringMatching(/^r-shop-/) as string] }));
  });
  it('DEP-23-T01: shows everything that would be left, then deletes', async () => {
    const { s, r } = await settings('end');
    await click('Show what would be deleted');
    expect(await screen.findByText('Another application uses this one: Ledger')).toBeTruthy();
    expect(screen.getByText('PAYMENT_KEY')).toBeTruthy();
    expect(screen.getByText(/Databases stay/)).toBeTruthy();
    await click('Also remove the addresses', 'checkbox');
    await click('Continue');
    await confirm('Delete Shop', 'Shop', true);
    await waitFor(() => expect(r.params()).toEqual({}));
    expect(lastOf(s, 'apps.delete')).toEqual({ app: 'shop', name: 'Shop', backup: true, visitors: 'notice', addresses: true, secrets: false, kept: false, anyway: true });
  });
  it('DEP-20: the maintenance page has a text and a planned end', async () => {
    const { s } = await open({ app: 'shop' });
    await click('More for Production');
    await click('Show a maintenance page', 'menuitem');
    await click('Show maintenance page');
    await waitFor(() => expect(lastOf(s, 'apps.maintenance')).toMatchObject({ app: 'shop', name: 'Shop', env: 'production', on: true, people: true, text: 'We are working on Shop. We will be back soon.', until: expect.any(String) as string }));
    expect(screen.queryByRole('alertdialog')).toBeNull();
    await click('End maintenance');
    await confirm('End maintenance');
    await waitFor(() => expect(lastOf(s, 'apps.maintenance')).toMatchObject({ on: false }));
  });
  it('DEP-23: stops one environment', async () => {
    const { s } = await settings('end');
    await click('Stop Test');
    await click(/Another address/, 'radio');
    await type(/^Lead to/, 'example.org');
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Stop Test' }));
    expect(await screen.findByText('Write a complete address that begins with https://')).toBeTruthy();
    await type(/^Lead to/, 'https://example.org/');
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Stop Test' }));
    await waitFor(() => expect(lastOf(s, 'apps.stop')).toEqual({ app: 'shop', name: 'Shop', env: 'test', visitors: 'redirect', to: 'https://example.org/' }));
  });
  it('shows a fault of the server beside the fields', async () => {
    await open({ app: 'shop', tab: 'settings' }, 'ready', fails('apps.edit', 'INVALID', 'Give a build at least 128 MB.', { status: 422 }));
    await click('Save limits');
    expect(await screen.findByText('Give a build at least 128 MB.')).toBeTruthy();
  });
  it('people who may only look see the settings and nothing to save', async () => {
    const s = await mock(releases('ready'));
    onlyPermissions(s, ['apps.read']);
    await renderApp(app, { texts, params: { app: 'shop', tab: 'settings', part: 'checks' } });
    expect(await screen.findByText('You may look at these settings, but not change them.')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /^Save|^Pause/ })).toBeNull();
  });
});

describe('part for the project home', () => {
  const show = async (project: string, more = {}) => {
    await mock(releases('ready'));
    registerTexts(app.id, app.module, texts, () => Promise.resolve(texts));
    await loadTexts(app.id);
    const opened = vi.fn(() => true);
    setDesktop({ ...none, open: opened, apps: () => [app as AppDef] });
    renderIn(<ProjectReleases project={project} trusted mine {...more} />);
    return opened;
  };
  it('shows what is live and leads to a release', async () => {
    const opened = await show('shopapi1');
    expect(await screen.findByRole('button', { name: 'Shop' })).toBeTruthy();
    expect(await screen.findByText('Ready for visitors')).toBeTruthy();
    await click('Go back with Shop in Production');
    expect(opened).toHaveBeenLastCalledWith('releases', expect.objectContaining({ app: 'shop', env: 'production', ask: 'back' }), undefined);
    await click('Release');
    expect(opened).toHaveBeenLastCalledWith('releases', expect.objectContaining({ ask: 'release', project: 'shopapi1' }), undefined);
    expect(await problems()).toEqual([]);
  });
  it('offers the first release, but only for a trusted project', async () => {
    await show('theme111', { trusted: false });
    expect(await screen.findByText('This project was not released yet.')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Release' }).getAttribute('aria-disabled')).toBe('true');
  });
});
