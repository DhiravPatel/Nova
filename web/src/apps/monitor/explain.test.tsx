import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import monitorMock from './mock.ts';

const user = userEvent.setup();
const start = async (tab: string, more: Record<string, unknown> = {}, ...parts: Parameters<typeof mock>) => {
  const s = await mock(monitorMock, ({ handle }) => handle('projects.list', () => ({ projects: [{ id: 'shop', name: 'shop' }, { id: 'blog', name: 'blog' }] })), ...parts);
  const r = await renderApp(app, { texts, params: { tab, ...more } as never });
  return { s, r };
};

it('MON05: says what is free, who uses it and names the victim and the cause', async () => {
  const { s, r } = await start('memory');
  expect(await screen.findByText('There is enough memory: 4.4 GiB can be used at once.')).toBeTruthy();
  expect(screen.getByText(/so it counts as available/)).toBeTruthy(); // the file store is not "used"
  expect(screen.getByText(/harmless: Linux moved away/)).toBeTruthy();
  expect(screen.getByText(/the system stopped "node", because memory was used up/)).toBeTruthy();
  expect(screen.getByText('It was the victim, not the cause: shop-db used the most memory.')).toBeTruthy();
  expect(screen.getByText(/shop-web grows by 120 MiB a day/)).toBeTruthy();
  expect(screen.getByText(/Give shop-db a limit/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('radio', { name: 'By program' }));
  expect(await screen.findByText('postgres in shop-db')).toBeTruthy();
  expect(s.log.at(-1)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'See what changed before' }));
  expect(r.params()).toMatchObject({ tab: 'changes', project: 'shop' });
});

it('MON06: names the brake, the cause and the running backup', async () => {
  await start('disk');
  expect(await screen.findByText('The provider slows down vda at 3,000/s.')).toBeTruthy();
  expect(screen.getByText(/Most of it comes from shop-db/)).toBeTruthy();
  expect(screen.getByText('Running at the moment: Back up every night.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('radio', { name: 'By program' }));
  expect(await screen.findByText('This system does not record this for single programs.')).toBeTruthy();
});

it('MON07: separates the ways, estimates the month and admits what is not assigned', async () => {
  await start('network');
  const t = await screen.findByRole('table', { name: 'Traffic by way' });
  for (const n of ['Internet', 'Private network', 'Inside the server']) expect(within(t).getByRole('rowheader', { name: n })).toBeTruthy();
  expect(screen.getByText('12 percent of the traffic could not be assigned.')).toBeTruthy();
  expect(screen.getByText(/about 240 GB will have been sent .* The price is not known/)).toBeTruthy();
  await user.click(screen.getByRole('radio', { name: 'This month' }));
  expect(await screen.findByText('The backup Every night has finished')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('MON08: shared parts stand alone, and what belongs to nobody can be assigned', async () => {
  const { s } = await start('use');
  expect(await screen.findByText('postgresql, shared by shop and blog')).toBeTruthy();
  expect(screen.getByText('8 percent belongs to no project.')).toBeTruthy();
  expect(screen.getByText(/0\.6 GiB more|614 MiB more/)).toBeTruthy(); // the space of its folder
  await user.click(screen.getByRole('button', { name: 'Count space now' }));
  await waitFor(() => expect(s.log.some((l) => l.action === 'mon.space.count')).toBe(true));
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Assign mailer' }));
  const d = await screen.findByRole('dialog', { name: 'Who uses mailer?' });
  const box = (await within(d).findAllByRole('checkbox'))[0]!;
  await user.click(box);
  await user.click(within(d).getByRole('button', { name: 'Assign projects' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'mon.use.assign')?.input).toMatchObject({ unit: 'service/mailer', projects: [expect.any(String)] }));
});

it('MON09: says when the brake takes hold and changes the warning', async () => {
  const { s } = await start('cloud');
  expect(await screen.findByText(/With the present use it lasts for 1 h 34 min/)).toBeTruthy();
  expect(screen.getByText(/The credit is not visible without the cloud link/)).toBeTruthy();
  expect(screen.getByText(/often runs in an unlimited mode/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  const f = screen.getByRole('spinbutton');
  await user.clear(f);
  await user.type(f, '45');
  await user.click(screen.getByRole('button', { name: 'Save warning' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'mon.cloud.warn')?.input).toEqual({ unit: 'minutes', value: 45 }));
});

it('MON09: a machine without an allowance has no such page', async () => {
  await start('overview', {}, ({ handle }) => handle('mon.cloud', () => ({ shown: false, brakes: [], warn: { unit: 'minutes', value: 30 } })));
  await screen.findByRole('heading', { name: 'All fine.' });
  expect(screen.queryByRole('tab', { name: 'Provider limits' })).toBeNull();
});

it('MON13: tries an address, saves it, and sends no field that Core does not know', async () => {
  const { s } = await start('checks');
  expect(await screen.findByText(/If the server itself is down, only a service outside can notice it/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Check api.example.org' }));
  const d = await screen.findByRole('dialog', { name: 'Add check' });
  expect(within(d).getByDisplayValue('https://api.example.org/')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Try it' }));
  expect(await within(d).findByText('It answered in 131 ms.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Save check' }));
  expect(await screen.findByText('api.example.org is checked from now on.')).toBeTruthy();
  const sent = s.log.findLast((l) => l.action === 'mon.check.save')!.input as object;
  expect(Object.keys(sent).sort()).toEqual(['everySeconds', 'expect', 'from', 'id', 'inner', 'kind', 'name', 'paused', 'port', 'project', 'target']);
  await user.click(screen.getByRole('button', { name: 'Actions for Blog' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Remove check' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'mon.check.remove')?.input).toEqual({ id: 'k2' }));
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'mon.check.restore')?.input).toEqual({ id: 'k2' }));
});

it('MON13 E1: explains a page that refuses only this check, with failures and availability', async () => {
  await start('checks', { check: 'k2' });
  const d = await screen.findByRole('dialog', { name: 'Blog' });
  expect(await within(d).findByText('The page answers people but refuses this check.')).toBeTruthy();
  expect(within(d).getByText(/^Available: 99\.91\s%$/)).toBeTruthy();
  expect(within(d).getByText('The answer is the error 502.')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('MON14: shows what happened shortly before an alert, and says when nothing did', async () => {
  const around = new Date(Date.now() - 3 * 3_600_000).toISOString();
  const { s } = await start('changes', { around });
  expect(await screen.findByText('One change happened shortly before.')).toBeTruthy();
  expect(screen.getByText(/does not prove/)).toBeTruthy();
  expect(screen.getByText('Made outside of NOVA. Only its trace is known.')).toBeTruthy();
  expect(screen.getByText('One small change is not shown.')).toBeTruthy();
  expect(s.log.find((l) => l.action === 'mon.changes')!.input).toMatchObject({ around, hours: 1, show: [], all: false });
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('combobox', { name: 'Kinds' }));
  await user.click(await screen.findByRole('option', { name: 'Data' }));
  expect(await screen.findByText('Nothing was changed in the hour before.')).toBeTruthy();
  expect(screen.getByText(/the cause may lie outside/)).toBeTruthy();
});

it('MON04 E1: offers to stop the service that starts a program again', async () => {
  const { s } = await start('programs', { view: 'list', show: 'all', search: 'dockerd' }, ({ handle }) => {
    handle('mon.program.end', () => ({ state: 'ended', count: 1, left: 0, unit: { id: 'service:docker.service', kind: 'service', name: 'docker.service', cpu: 0, memory: 0, read: 0, write: 0 }, notice: { code: 'MON-04-E1', message: 'A service starts this program again.' } }));
    handle('services.stop', () => ({ unit: 'docker.service', state: 'inactive', wakes: [], tested: false }));
  });
  await user.click(await screen.findByRole('button', { name: 'Actions for dockerd' }));
  await user.click(await screen.findByRole('menuitem', { name: 'End at once' }));
  expect(await screen.findByText('A service starts this program again.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Stop docker' }));
  await waitFor(() => expect(s.log.findLast((l) => l.action === 'services.stop')?.input).toEqual({ unit: 'docker.service' }));
});

it('offers nothing that a viewer may not do', async () => {
  const s = await mock(monitorMock);
  onlyPermissions(s, ['metrics.read']);
  await renderApp(app, { texts, params: { tab: 'checks' } });
  await screen.findByText('Blog');
  expect(screen.queryByRole('button', { name: 'Add check' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Actions for Blog' })).toBeNull();
});
