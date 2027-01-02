import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { defineMock, fault } from '@/mock';
import { mock, onlyPermissions, problems, renderApp, setDesktop } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import projects from './mock.ts';

const user = userEvent.setup();

it('shows the projects with problems first', async () => {
  await mock(projects);
  const r = await renderApp(app, { texts });
  expect(await screen.findByText('shop-api')).toBeTruthy();
  const names = screen.getAllByText(/^(shop-api|theme|website)$/).map((x) => x.textContent);
  expect(names).toEqual(['shop-api', 'theme', 'website']);
  expect(await problems()).toEqual([]);
  await user.dblClick(screen.getByText('website'));
  expect(r.params().project).toBe('website1');
});

it('PRJ01 T01 T04: creates from a template, warns about memory, and opens the project', async () => {
  const s = await mock(projects);
  const r = await renderApp(app, { texts, params: { create: true } });
  const d = await screen.findByRole('dialog', { name: 'Create a project' });
  await user.click(await within(d).findByRole('radio', { name: /Next\.js/ }));
  expect(within(d).getByText(/needs 1(\.0)? GiB/)).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Everything this template writes and runs' }));
  expect(await within(d).findByText(/npm run dev/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.type(within(d).getByLabelText(/^Name/), 'bakery');
  await user.click(within(d).getByRole('button', { name: 'Create project' }));
  await user.click(await within(d).findByRole('button', { name: 'Create anyway' }));
  // A reload while it works must not show the empty form again.
  await waitFor(() => expect(r.params().create).toBeUndefined());
  await waitFor(() => expect(r.params().project).toMatch(/^new/));
  expect(s.log.filter((l) => l.action === 'projects.create').at(-1)?.input).toMatchObject({ template: 'nextjs', name: 'bakery', git: true, anyway: true });
});

it('PRJ01: keeps what was typed when the server answers late', async () => {
  let answer = (_: unknown) => {};
  const late = new Promise((done) => { answer = done; });
  await mock(projects, (api) => api.handle('projects.room', () => late as never));
  await renderApp(app, { texts, params: { create: true } });
  const d = await screen.findByRole('dialog', { name: 'Create a project' });
  await user.type(await within(d).findByLabelText(/^Name/), 'bakery');
  answer({ parent: '/home/robin/projects', memory: 2 ** 32, total: 2 ** 33, disk: 2 ** 34, suggested: 'react' });
  expect(await within(d).findByText(/robin\/projects\/bakery/)).toBeTruthy();
  expect(within(d).getByLabelText(/^Name/)).toHaveProperty('value', 'bakery');
  expect(within(d).getByRole('radio', { name: /React/ })).toHaveProperty('ariaChecked', 'true');
});

it('PRJ01 T03 T05: refuses bad names and offers to bring in a folder that exists', async () => {
  await mock(projects);
  const r = await renderApp(app, { texts, params: { create: true, template: 'static' } });
  const d = await screen.findByRole('dialog');
  await user.type(await within(d).findByLabelText(/^Name/), '../x');
  await user.tab();
  expect(await within(d).findByText('Use letters, digits and dashes, at most 63.')).toBeTruthy();
  await user.clear(within(d).getByLabelText(/^Name/));
  await user.type(within(d).getByLabelText(/^Name/), 'website');
  await user.click(within(d).getByRole('button', { name: 'Create project' }));
  await user.click(await within(d).findByRole('button', { name: 'Bring in this folder' }));
  expect(r.params()).toMatchObject({ import: true, folder: '/home/robin/projects/website' });
  expect(await screen.findByText('This folder is already a project.')).toBeTruthy();
});

it('PRJ02 T01: shows what was recognised and why, and trusts nothing by itself', async () => {
  const s = await mock(projects);
  const r = await renderApp(app, { texts, params: { import: true } });
  const d = await screen.findByRole('dialog');
  await user.type(await within(d).findByLabelText(/^Folder/), '/home/robin/shop');
  await user.click(within(d).getByRole('button', { name: 'Look at it' }));
  expect(await within(d).findByText('Express, Node.js')).toBeTruthy();
  expect(within(d).getByText('package.json asks for express')).toBeTruthy();
  expect(within(d).getByText('DATABASE_URL')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Make it a project' }));
  await waitFor(() => expect(r.params().project).toMatch(/^imp/));
  expect(s.log.find((l) => l.action === 'projects.import')?.input).toMatchObject({ source: 'folder', trusted: false });
  expect(await screen.findByText('This code has not been trusted yet.')).toBeTruthy();
});

it('DSK05: opens the workspace of a project', async () => {
  const workspace = vi.fn(() => Promise.resolve());
  setDesktop({ open: () => true, app: () => undefined, apps: () => [], pin() {}, workspace });
  await mock(projects);
  await renderApp(app, { texts, params: { project: 'website1' } });
  await user.click(await screen.findByRole('button', { name: 'Open workspace' }));
  expect(workspace).toHaveBeenCalledWith(expect.objectContaining({ id: 'website1', name: 'website' }));
});

it('PRJ03 T02: one silent part leaves the rest of the page usable', async () => {
  const s = await mock(projects);
  s.handle('git.status', () => { throw fault('INTERNAL', 'Something went wrong.', { status: 500 }); });
  await renderApp(app, { texts, params: { project: 'website1' } });
  expect(await screen.findByText('Version control: the state is unknown at the moment.')).toBeTruthy();
  expect(screen.getByText('Port 3000')).toBeTruthy();
  expect(await screen.findByText('Node.js 24.1.0')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('PRJ03 T04: people who may only look see no buttons that change something', async () => {
  onlyPermissions(await mock(projects), ['projects.read']);
  await renderApp(app, { texts, params: { project: 'website1' } });
  expect(await screen.findByText('Port 3000')).toBeTruthy();
  for (const n of ['Stop', 'More', 'Terminal', 'Open page']) expect(screen.queryByRole('button', { name: n })).toBeNull();
});

it('PRJ04 T01 T02: stops after a question, and offers a free port when one is taken', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { project: 'website1' } });
  await user.click(await screen.findByRole('button', { name: 'Stop' }));
  const q = await screen.findByRole('alertdialog');
  await user.click(within(q).getByRole('button', { name: 'Stop' }));
  expect(await screen.findByRole('button', { name: 'Start' })).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'projects.stop').at(-1)?.confirm).toEqual({ object: 'website' });
});

it('PRJ04 T02: shows the crash and starts on a free port', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { project: 'shopapi1' } });
  expect(await screen.findByText(/No module named/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Start' }));
  await user.click(await screen.findByRole('button', { name: 'Use port 3003' }));
  await waitFor(() => expect(s.log.filter((l) => l.action === 'projects.start').at(-1)?.input).toEqual({ project: 'shopapi1', freePorts: true }));
});

it('PRJ14 T02: says to whom a port belongs', async () => {
  await mock(projects);
  await renderApp(app, { texts, params: { project: 'shopapi1', tab: 'settings' } });
  await user.click(await screen.findByRole('button', { name: 'Change port' }));
  const d = await screen.findByRole('dialog');
  await user.clear(within(d).getByLabelText(/^Port/));
  await user.type(within(d).getByLabelText(/^Port/), '3000');
  await user.click(within(d).getByRole('button', { name: 'Save port' }));
  expect(await within(d).findByText('Port 3000 belongs to the project “website”.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Choose a free one' }));
  expect(await screen.findByText('3042')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('PRJ06 T01 T02 T08: sorts variables, hides secrets, and offers the way back', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { project: 'shopapi1', tab: 'settings' } });
  expect(await screen.findByText('DATABASE_URL')).toBeTruthy();
  expect(screen.getByText('This address has no protocol part, such as https://.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Open secret: MAIL_TOKEN' })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Enter value: DATABASE_URL' }));
  const d = await screen.findByRole('dialog', { name: 'Variable of Development' });
  await user.type(within(d).getByLabelText(/^Value/), 'postgres://x');
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('checkbox', { name: /This is a secret/ }));
  expect(within(d).getByLabelText(/^Value/).getAttribute('type')).toBe('password');
  await user.click(within(d).getByRole('button', { name: 'Save variable' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'projects.variables.set')?.input).toMatchObject({ name: 'DATABASE_URL', envs: ['development'], secret: true, value: 'postgres://x' }));
  await user.click(await screen.findByRole('button', { name: 'Change: API_URL' }));
  const e = await screen.findByRole('dialog', { name: 'Variable of Development' });
  const box = within(e).getByLabelText(/^Value/);
  expect((box as HTMLInputElement).value).toBe('api.example/v1');
  await user.clear(box);
  await user.type(box, 'https://api.example');
  await user.click(within(e).getByRole('button', { name: 'Save variable' }));
  expect(await screen.findByText('web still uses the earlier values.')).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(s.log.filter((l) => l.action === 'projects.variables.set').at(-1)?.input).toMatchObject({ name: 'API_URL', value: 'api.example/v1' }));
});

it('PRJ06 T08: shows earlier values and puts one back', async () => {
  const s = await mock(projects);
  s.handle('projects.environment', () => ({ rows: [{ name: 'API_URL', from: 'nova', value: 'https://shop.example' }], stale: [], counts: { development: 1 } }));
  await renderApp(app, { texts, params: { project: 'shopapi1', tab: 'settings' } });
  await user.click(await screen.findByRole('button', { name: 'Earlier values: API_URL' }));
  await screen.findByText('http://localhost:3000');
  expect(await problems()).toEqual([]);
  await user.click(await screen.findByRole('button', { name: 'Use this one: http://localhost:3000' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'projects.variables.set')?.input).toEqual({ project: 'shopapi1', envs: ['development'], name: 'API_URL', value: 'http://localhost:3000' }));
});

it('PRJ06 T03: creates a local file and names what is not in it', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { project: 'shopapi1', tab: 'settings' } });
  await user.click(await screen.findByRole('button', { name: 'More about variables' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Create a local file' }));
  const d = await screen.findByRole('dialog', { name: 'Create a local file' });
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Create file' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'projects.variables.file')?.input).toEqual({ project: 'shopapi1', env: 'development', file: '.env.local' }));
  expect(await screen.findByText(/because they are secret: MAIL_TOKEN/)).toBeTruthy();
});

it('PRJ12 T01: names what goes and what stays, and leaves the folder unless chosen', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { project: 'website1', remove: 'website1' } });
  const d = await screen.findByRole('dialog', { name: 'Delete website' });
  expect(await within(d).findByText('Some work exists only here.')).toBeTruthy();
  expect(within(d).getByText('This stays')).toBeTruthy();
  expect((within(d).getByRole('checkbox') as HTMLInputElement).getAttribute('aria-checked') ?? String((within(d).getByRole('checkbox') as HTMLInputElement).checked)).toBe('false');
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Delete project' }));
  const q = await screen.findByRole('alertdialog');
  await user.type(within(q).getByRole('textbox'), 'website');
  await user.click(within(q).getByRole('button', { name: 'Delete project' }));
  await user.type(await screen.findByLabelText(/code/i), '123456{Enter}');
  expect(await screen.findByText('Folder /home/robin/projects/website: still there')).toBeTruthy();
  expect(s.log.filter((l) => l.action === 'projects.delete').at(-1)?.input).toMatchObject({ folder: false });
});

it('RUN03 T03: asks for each package before its script runs, and shows updates before they happen', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { project: 'website1', tab: 'dependencies' } });
  await user.click(await screen.findByRole('checkbox', { name: /sharp/ }));
  expect(screen.getByText('node install/check')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Allow 1 package' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'projects.dependencies.install')?.input).toMatchObject({ allow: ['sharp'] }));
  await user.click(await screen.findByRole('button', { name: 'Look for updates' }));
  const d = await screen.findByRole('dialog', { name: 'Updates' });
  expect(within(d).getByText('16.1.2')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Update 2 packages' }));
  await waitFor(() => expect(s.log.filter((l) => l.action === 'projects.dependencies.install').at(-1)?.input).toMatchObject({ mode: 'update', plan: 'plan1' }));
});

it('RUN03: says before an installation that scripts run without a sandbox', async () => {
  const s = await mock(projects);
  const set = { manager: 'npm', file: 'package.json', lang: 'node', state: 'missing', works: true };
  s.handle('projects.runtimes', () => ({ needs: [], sets: [set], confined: false, last: {} }));
  await renderApp(app, { texts, params: { project: 'website1', tab: 'dependencies' } });
  expect(await screen.findByText('Scripts of packages run without a sandbox here.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Install' })).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('RUN01 T01: lists the installed versions and installs another beside them', async () => {
  const s = await mock(projects);
  await renderApp(app, { texts, params: { runtimes: true } });
  expect(await screen.findByText('Node.js 20.9.0')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Install 3.14.2' }));
  expect(await screen.findByText('Python 3.14.2')).toBeTruthy();
  expect(s.log.find((l) => l.action === 'runtimes.install')?.input).toEqual({ lang: 'python', version: '3.14.2' });
});

/** What the project page asks of the backups; the application has its own invented data. */
const saves = defineMock(({ handle, job }) => {
  const saved = new Date(Date.now() - 9 * 3600_000).toISOString();
  handle('backups.overview', () => ({ plans: [{ name: 'Everything important', lastTest: { at: saved, ok: true }, covers: [{ kind: 'project', id: 'website1' }] }] }));
  handle('backups.copies', ({ project }: { project: string }) => ({ copies: project === 'website1' ? [{ id: 'c1', at: saved, state: 'complete' }] : [] }));
  handle('backups.run', ({ project }: { project: string }) => job({ id: 'backup1', kind: 'backups.run', title: 'Back up', object: { kind: 'project', id: project, name: project } }));
});

it('BKP05: shows the backups of a project and makes one, or offers nothing without the rights', async () => {
  const s = await mock(projects, saves);
  const r = await renderApp(app, { texts, params: { project: 'website1' } });
  expect(await screen.findByText(/^Last copy/)).toBeTruthy();
  expect(await screen.findByText(/^Restoring was tested/)).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Restore …' })).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Back up now' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'backups.run')?.input).toEqual({ project: 'website1' }));
  r.unmount();
  const s2 = await mock(projects);
  onlyPermissions(s2, ['projects.read']);
  await renderApp(app, { texts, params: { project: 'website1' } });
  expect(await screen.findByText('About this project')).toBeTruthy();
  expect(screen.queryByText('Backup')).toBeNull();
  expect(s2.log.some((l) => l.action.startsWith('backups.'))).toBe(false);
});
