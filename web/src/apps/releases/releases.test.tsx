import { screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mock, onlyPermissions, problems, renderApp, renderIn, setDesktop } from '@/testing';
import { changed, click, confirm, fails, lastOf, open, sent, type, user } from './releases.fixture.ts';
import texts from './en.json';
import app from './index.ts';
import { releases } from './mock.ts';
import { unsure } from './Prepare.tsx';
import { rates } from './Run.tsx';
import { linksOf, Spoken } from './RunLog.tsx';
import type { AppDef } from '@/sdk';
import type { BackPlan, Choice, Compared, Plan, Preview, RunDetails, RunStep } from './types.ts';

const narrow = (px: number) => { const old = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth'); Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => px }); return () => { if (old) Object.defineProperty(HTMLElement.prototype, 'clientWidth', old); }; };
let undo: (() => void) | undefined;
afterEach(() => { undo?.(); undo = undefined; });

describe('applications', () => {
  it('shows every environment with label, state, release and address', async () => {
    await open();
    const table = await screen.findByRole('grid', { name: 'Applications' });
    expect(within(table).getAllByRole('row')).toHaveLength(6);
    const ledger = within(table).getByText('Ledger').closest<HTMLElement>('[role=row]')!;
    expect(within(ledger).getByText('Automatic releases paused')).toBeTruthy();
    expect(within(ledger).getByText('Production')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('explains itself while there is nothing, and says when nothing matches', async () => {
    const { r } = await open({}, 'none');
    expect(await screen.findByText('No application yet.')).toBeTruthy();
    expect(screen.getByText('Choose a project and prepare its first release.')).toBeTruthy();
    await user.click(screen.getAllByRole('button', { name: 'Prepare an application' })[0]!);
    expect(r.params()).toMatchObject({ ask: 'prepare' });
    r.unmount();
    await open({ search: 'zzz' });
    expect(await screen.findByText('No application matches.')).toBeTruthy();
    await click('Clear the search');
    expect(await screen.findByText('Ledger')).toBeTruthy();
  });
  it('people who may only look see no way to change something', async () => {
    const s = await mock(releases('ready'));
    onlyPermissions(s, ['apps.read']);
    await renderApp(app, { texts, params: { app: 'shop' } });
    expect(await screen.findByText('Ready for visitors?')).toBeTruthy();
    for (const name of [/^Release/, /^Go back/, /^Take over/]) expect(screen.queryByRole('button', { name })).toBeNull();
  });
});

describe('prepare', () => {
  it('DEP-01-T01: one page of questions, the plan as sentences, and the trial begins by itself', async () => {
    const { s, r } = await open({ ask: 'prepare', project: 'website1' });
    expect(await screen.findByText('A program of your project will run on this server.')).toBeTruthy();
    expect(screen.getByText('npm ci')).toBeTruthy();
    expect(screen.getByText('/ answers with a success.')).toBeTruthy();
    expect(screen.getByText('A value is missing')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Create and try the build');
    await waitFor(() => expect(sent(s, 'apps.try')).toHaveLength(1));
    expect(lastOf(s, 'apps.create')).toMatchObject({ project: 'website1', name: 'next-js', checks: [{ kind: 'address', path: '/', seconds: 5 }], health: { row: 3, withinSec: 120 }, env: { name: 'test', label: 'Test' } });
    expect(await screen.findByText('The way to the first release')).toBeTruthy();
    await click('Show the steps');
    expect(r.params()).toMatchObject({ run: expect.any(String) as string });
    expect(await screen.findByText('The trial succeeded')).toBeTruthy();
  });
  it('DEP-02-E1: asks a person if two kinds are equally likely', async () => {
    const { s } = await open({ ask: 'prepare', project: 'theme111' });
    expect(await screen.findByText('There are two good ways to release this project.')).toBeTruthy();
    expect(screen.queryByText('This is what will happen')).toBeNull();
    expect(screen.getByText(/already seems to be released in another way: pm2/)).toBeTruthy();
    await click(/Node.js \(Program\)/, 'radio');
    expect(await screen.findByText('This is what will happen')).toBeTruthy();
    expect(sent(s, 'apps.create')).toEqual([]);
    const c = (weight: number, why: string) => ({ weight, why, plan: { style: 'folder' } }) as unknown as Choice;
    expect([unsure([c(80, 'a'), c(74, 'b')]), unsure([c(80, 'a'), c(40, 'b')]), unsure([c(80, 'a')])]).toEqual([true, false, false]);
  });
  it('DEP-02: containers are only offered with an engine', async () => {
    const { r } = await open({ ask: 'prepare', project: 'website1' });
    expect(await screen.findByRole('radio', { name: /Dockerfile \(Container\)/ })).toBeTruthy();
    r.unmount();
    await open({ ask: 'prepare', project: 'website1' }, 'ready', changed('apps.look', (d: object) => ({ ...d, engine: false })));
    expect(await screen.findByRole('radio', { name: /Next.js/ })).toBeTruthy();
    expect(screen.queryByRole('radio', { name: /Container/ })).toBeNull();
  });
  it('DEP-02-T02: a changed step makes the plan an own one', async () => {
    const { s } = await open({ ask: 'prepare', project: 'website1' });
    await click('Change the plan');
    await type(/^Step 2/, 'npm run build:fast');
    await click('Create and try the build');
    await waitFor(() => expect(sent(s, 'apps.create')).toHaveLength(1));
    expect((lastOf(s, 'apps.create') as { plan: Plan }).plan).toMatchObject({ method: 'commands', steps: [{ command: 'npm ci' }, { command: 'npm run build:fast' }] });
  });
});

describe('release', () => {
  it('DEP-04-T01: shows what changes, wants the name, and follows the steps to the end', async () => {
    const { s, r } = await open({ app: 'shop', env: 'test', ask: 'release' });
    const d = await screen.findByRole('dialog');
    expect(await within(d).findByText('There are no new commits.')).toBeTruthy();
    await click(/Round prices up/, 'radio');
    expect(await within(d).findByText('This version is older than the live one.')).toBeTruthy();
    await click(/Show the delivery date/, 'radio');
    expect(await within(d).findByText('Already built. This release is quick.')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click('Release to Test');
    await confirm('Release to Test', 'Shop');
    await waitFor(() => expect(r.params()).toMatchObject({ run: expect.any(String) as string }));
    expect(lastOf(s, 'releases.start')).toMatchObject({ app: 'shop', name: 'Shop', env: 'test', version: { kind: 'commit' } });
    expect(await screen.findByText('Succeeded')).toBeTruthy();
    expect(screen.getAllByText('Done').length).toBeGreaterThan(5);
  });
  it('DEP-11-T03, DEP-12-E1: dangers and missing values have to be read first', async () => {
    const { s } = await open({ app: 'shop', env: 'production', ask: 'release' });
    expect(await screen.findByText('Removes a column')).toBeTruthy();
    expect(screen.getByText(/Safer are two releases/)).toBeTruthy();
    expect(screen.getByText('DELIVERY_URL has a value in Test, but not in Production.')).toBeTruthy();
    const go = screen.getByRole('button', { name: 'Release to Production' });
    expect(go.getAttribute('aria-disabled')).toBe('true');
    await click('I release although values are missing.', 'checkbox');
    await click('I have read the dangerous database steps.', 'checkbox');
    await click('Release to Production');
    await confirm('Release to Production', 'Shop');
    await waitFor(() => expect(lastOf(s, 'releases.start')).toMatchObject({ anyway: ['variables', 'dangerous'] }));
  });
  it('DEP-12-T04: takes over the tested bytes and builds nothing', async () => {
    const { s } = await open({ app: 'shop' });
    await click('Take over to Production');
    expect(await screen.findByText('Exactly the files that were tested in Test are released. Nothing is built again.')).toBeTruthy();
    await click('I release although values are missing.', 'checkbox');
    await click('I have read the dangerous database steps.', 'checkbox');
    await click('Release to Production');
    await confirm('Release to Production', 'Shop');
    await waitFor(() => expect(lastOf(s, 'releases.promote')).toEqual({ app: 'shop', name: 'Shop', from: 'test', to: 'production', anyway: ['variables', 'dangerous'] }));
    await screen.findByText('Start the new version');
    expect(screen.queryByText('Install the packages')).toBeNull();
  });
  it('DEP-04-E1: names who is releasing and leads there', async () => {
    const { r } = await open({ app: 'shop', env: 'test', ask: 'release' }, 'ready', fails('releases.start', 'DEP-04-E1', 'Sam Example is releasing this application right now.', { data: { person: 'Sam Example', run: 'run-5' } }));
    await screen.findByText('Already built. This release is quick.');
    await click('Release to Test');
    expect(await screen.findByText('Sam Example is releasing this application right now.')).toBeTruthy();
    await click('Watch this release');
    expect(r.params()).toMatchObject({ run: 'run-5' });
  });
  it('DEP-04-E2: the freeze can be ended by those who may', async () => {
    const { s } = await open({ app: 'ledger', env: 'production' });
    expect(await screen.findByText('NOVA went back to the former release by itself.')).toBeTruthy();
    await click('Release automatically again');
    await waitFor(() => expect(lastOf(s, 'apps.triggers.pause')).toEqual({ app: 'ledger', env: 'production', frozen: false }));
    await waitFor(() => expect(screen.queryByText('NOVA went back to the former release by itself.')).toBeNull());
  });
  it('DEP-07-E1: offers a short break if the memory is too small', async () => {
    const { s } = await open({ app: 'shop', env: 'test', ask: 'release' }, 'ready', fails('releases.start', 'DEP-07-E1', 'There is not enough memory for two versions.', { data: { need: 700, free: 200 } }));
    await screen.findByText('Already built. This release is quick.');
    await click('Release to Test');
    await click('Release with a short break');
    await waitFor(() => expect(lastOf(s, 'releases.start')).toMatchObject({ short: true }));
  });
  it('commit messages are text, and hidden signs become visible', async () => {
    await open({ app: 'shop', env: 'test', ask: 'release' }, 'ready', changed('releases.preview', (p: Preview) => ({ ...p, commits: { ...p.commits, total: 1, commits: [{ id: 'a'.repeat(40), subject: '<img src=x onerror=alert(1)>\u202egnp', author: 'Eve', at: new Date().toISOString() }] } })));
    const l = await screen.findByText(/<img src=x onerror=alert\(1\)>/);
    expect(l.textContent).not.toContain('\u202e');
    expect(document.querySelector('img')).toBeNull();
  });
});

describe('steps and log', () => {
  it('DEP-06-T01: a failed build opens at its cause and explains it', async () => {
    await open({ run: 'run-5' });
    expect(await screen.findByText('TypeScript found an error in the code.')).toBeTruthy();
    const log = screen.getByRole('region', { name: 'Steps and their output' });
    expect(await within(log).findByText('Checking types …')).toBeTruthy();
    expect(within(log).queryByText('$ npm ci')).toBeNull();
    expect(screen.getByText(/Visitors still see/)).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click(/Install the packages/);
    expect(await within(log).findByText('$ npm ci')).toBeTruthy();
  });
  it('DEP-06-T02: search and "only errors" narrow the lines', async () => {
    await open({ run: 'run-5' });
    await screen.findByText('TypeScript found an error in the code.');
    await user.type(screen.getByLabelText('Search the log'), 'package-1');
    expect(await screen.findByText('11 lines match')).toBeTruthy();
    await user.clear(screen.getByLabelText('Search the log'));
    await click('Only errors', 'radio');
    const log = screen.getByRole('region', { name: 'Steps and their output' });
    await waitFor(() => expect(within(log).queryByText('Checking types …')).toBeNull());
    expect(await within(log).findByText(/Found 1 error/)).toBeTruthy();
  });
  it('DEP-05-T01, DEP-08-T02: failures keep the present version and say so', async () => {
    const { r } = await open({ app: 'shop', env: 'test', ask: 'release' });
    await click(/Ask the new address service/, 'radio');
    await screen.findByText('This version is older than the live one.');
    await click('I want to release an older version.', 'checkbox');
    await click('Release to Test');
    await confirm('Release to Test', 'Shop');
    expect(await screen.findByText('The database cannot be reached.')).toBeTruthy();
    expect(await screen.findByText('Visitors still see ed7cf64.')).toBeTruthy();
    await click('Checks', 'tab');
    expect(await screen.findByText('The answer had the status 503.')).toBeTruthy();
    expect(screen.getByText('The answer names a problem with the database.')).toBeTruthy();
    expect(r.params()).toMatchObject({ part: 'checks' });
  });
  it('DEP-09-T01: goes back by itself, freezes, and asks for the reason afterwards', async () => {
    await open({ app: 'shop', env: 'test', ask: 'release' });
    await click(/Round prices up/, 'radio');
    await screen.findByText('This version is older than the live one.');
    await click('I want to release an older version.', 'checkbox');
    await click('Release to Test');
    await confirm('Release to Test', 'Shop');
    expect(await screen.findByText('Taken back')).toBeTruthy();
    await click('Back to the application');
    expect(await screen.findByText('NOVA went back to the former release by itself.')).toBeTruthy();
    expect((await screen.findAllByText('What was the reason?')).length).toBe(1);
  });
  it('DEP-04-T05: can be stopped before the switch only', async () => {
    const { s } = await open({ app: 'shop', env: 'test', ask: 'release' });
    await screen.findByText('Already built. This release is quick.');
    await click('Release to Test');
    await confirm('Release to Test', 'Shop');
    await click('Stop');
    await waitFor(() => expect(sent(s, 'releases.stop')).toHaveLength(1));
    expect(await screen.findByText('Stopped')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Stop' })).toBeNull();
  });
  it('links only places inside of the project', () => {
    const label = (f: string, l: number) => `${f}:${l}`;
    const at = { folder: '/srv/shop', mine: true, plan: {} as Plan };
    const got = linksOf(at, label, vi.fn())!;
    expect(got('src/a.ts:12:3 broke').map((x) => x.label)).toEqual(['src/a.ts:12']);
    expect(got('/srv/shop/lib/b.py:7').map((x) => x.label)).toEqual(['lib/b.py:7']);
    for (const x of ['/etc/passwd:1', '../other/a.ts:3', 'node_modules/x/i.js:4:1', '/srv/shop2/a.ts:3']) expect(got(x), x).toEqual([]);
    expect(linksOf({ ...at, folder: undefined }, label, vi.fn())).toBeUndefined();
  });
  it('tells screen readers steps and never lines, without flooding', async () => {
    await open();
    const step = (id: string, state: RunStep['state']): RunStep => ({ id, title: id, kind: 'build', state, lines: 9 });
    const r = renderIn(<Spoken steps={[step('One', 'running'), step('Two', 'waiting')]} />);
    expect(await within(r.container).findByText('Step 1 of 2: One. Running.')).toBeTruthy();
  });
  it('DEP-09: weighs errors by requests, before and after the switch', () => {
    const t = Date.parse('2026-05-01T10:00:00Z');
    const p = (min: number, requests: number, errors: number, ms: number) => ({ at: new Date(t + min * 60_000).toISOString(), requests, errors, ms, memoryMB: 0 });
    const { before, since } = rates({ marks: [], points: [p(-90, 900, 50, 9), p(-30, 100, 1, 50), p(-10, 300, 5, 90), p(0, 0, 0, 0), p(10, 50, 10, 200)] }, t);
    expect(before).toEqual({ requests: 400, errors: 4, ms: 80 });
    expect(since).toEqual({ requests: 50, errors: 10, ms: 200 });
  });
});

describe('go back', () => {
  it('DEP-10-T01: two taps on a phone', async () => {
    undo = narrow(320);
    const { s, r } = await open();
    await click('Go back with Shop in Production');
    const d = await screen.findByRole('dialog');
    expect(await within(d).findByText('1 commit is taken back')).toBeTruthy();
    expect(within(d).getByText('LOG_LEVEL')).toBeTruthy();
    expect(await problems()).toEqual([]);
    await click(/^Go back to 66426bb/);
    await waitFor(() => expect(lastOf(s, 'releases.back')).toMatchObject({ app: 'shop', name: 'Shop', env: 'production', settings: 'then' }));
    expect(screen.queryByRole('alertdialog')).toBeNull();
    await waitFor(() => expect(r.params()).toMatchObject({ run: expect.any(String) as string }));
    await type(/^Reason/, 'The search was slow');
    await click('Save reason');
    await waitFor(() => expect(lastOf(s, 'releases.reason')).toMatchObject({ reason: 'The search was slow' }));
  });
  it('DEP-10-E1: offers the nearest stored release', async () => {
    let nearest: BackPlan['nearest'];
    const { r } = await open({ app: 'shop', env: 'production', ask: 'back', from: 'gone' }, 'ready', changed('releases.back.plan', (d: BackPlan) => { nearest = d.nearest ?? nearest; return d; }));
    expect(await screen.findByText('This release was cleaned up.')).toBeTruthy();
    await click(/^Take /);
    expect(await screen.findByRole('button', { name: /^Go back to [0-9a-f]{7}$/ })).toBeTruthy();
    expect(nearest).toBeDefined();
    r.unmount();
  });
  it('DEP-10-E2: a former secret that is gone leads to the settings of today', async () => {
    const { s } = await open({ app: 'shop', env: 'production', ask: 'back' }, 'ready', changed('releases.back.plan', (d: BackPlan) => ({ ...d, settings: [{ name: 'OLD_KEY', change: 'gone' as const }] })));
    expect(await screen.findByText('A former secret does not exist any more.')).toBeTruthy();
    await click(/^Go back to/);
    await waitFor(() => expect(lastOf(s, 'releases.back')).toMatchObject({ settings: 'today' }));
  });
});

describe('history', () => {
  it('DEP-15-T01: the filter stands in the window, and a run opens', async () => {
    const { s, r } = await open({ app: 'shop', tab: 'history', result: 'failed' });
    const table = await screen.findByRole('grid', { name: 'History' });
    expect(within(table).getAllByRole('row')).toHaveLength(2);
    expect(lastOf(s, 'releases.list')).toMatchObject({ app: 'shop', result: 'failed' });
    await user.type(screen.getByLabelText('Search commit, tag or text'), 'zzz');
    expect(await screen.findByText('No release matches this filter.')).toBeTruthy();
    expect(r.params()).toMatchObject({ search: 'zzz' });
    await click('Clear the filter');
    await waitFor(() => expect(within(screen.getByRole('grid', { name: 'History' })).getAllByRole('row').length).toBeGreaterThan(6));
    await click('Errors, load and speed');
    expect(await screen.findByText('Releases and alerts in this time')).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('DEP-15: loads older pages once more is wanted', async () => {
    undo = narrow(320);
    const calls: { after?: string }[] = [];
    await open({ app: 'shop', tab: 'history' }, 'ready', (api) => {
      const handlers = (api as unknown as { handlers: Map<string, (i: object, c: unknown) => { runs: RunDetails[]; more: boolean }> }).handlers;
      const usual = handlers.get('releases.list')!;
      api.handle('releases.list', (i: { after?: string }, c) => { calls.push(i); return usual({ ...i, limit: 3 }, c); });
    });
    const list = await screen.findByRole('list', { name: 'History' });
    expect(within(list).getAllByRole('listitem')).toHaveLength(3);
    await click('Show more');
    await waitFor(() => expect(within(list).getAllByRole('listitem')).toHaveLength(6));
    expect(calls.at(-1)!.after).toBeTruthy();
    await click('Show more');
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Show more' })).toBeNull());
    expect(within(list).getAllByRole('listitem')).toHaveLength(7);
  });
  it('DEP-15-T02, DEP-15-E1: compares two releases, variables only by name', async () => {
    await open({ app: 'shop', tab: 'history' }, 'ready', changed('releases.compare', (d: Compared) => ({ ...d, commits: { ...d.commits, gone: true, commits: [], total: 0 } })));
    await click('Compare two releases');
    expect(await screen.findByText('zod')).toBeTruthy();
    expect(screen.getByText('Only names are compared here. Values are never shown.')).toBeTruthy();
    expect(screen.getByText(/The commit of the former release does not exist any more/)).toBeTruthy();
    expect(await problems()).toEqual([]);
  });
  it('says what comes here before the first release', async () => {
    await open({ app: 'tools', tab: 'history' });
    expect(await screen.findByText('Your first release will appear here.')).toBeTruthy();
  });
});

describe('small screens', () => {
  it.each([{}, { app: 'shop' }, { app: 'shop', tab: 'history' }, { app: 'shop', tab: 'settings', part: 'environments' }, { run: 'run-5' }, { app: 'tools' }])('works at 320 pixels: %o', async (params) => {
    undo = narrow(320);
    await open(params);
    await waitFor(() => expect(screen.queryAllByRole('button').length).toBeGreaterThan(2));
    expect(screen.queryByRole('grid', { name: /Applications|History/ })).toBeNull();
    expect(await problems()).toEqual([]);
  });
});

it('leads to the domains with application and environment', async () => {
  const opened = vi.fn(() => true);
  setDesktop({ open: opened, app: () => undefined, apps: () => [{ id: 'domains' } as AppDef], pin() {} });
  await open({ app: 'ledger' });
  await user.click((await screen.findAllByRole('button', { name: 'Connect an address' }))[0]!);
  expect(opened.mock.calls[0]).toEqual(expect.arrayContaining(['domains', expect.objectContaining({ connect: true, project: 'shopapi1', app: 'ledger', env: 'production' })]) as never);
  setDesktop({ open: () => false, app: () => undefined, apps: () => [], pin() {} });
});
