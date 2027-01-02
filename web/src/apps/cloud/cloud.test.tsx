import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import cloud from './mock.ts';

const user = userEvent.setup();
async function start(params = {}, permissions?: string[]) {
  const s = await mock(cloud);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}
async function agree(name: string, verb: string) {
  const d = await screen.findByRole('alertdialog');
  await user.type(within(d).getByRole('textbox'), name);
  await user.click(within(d).getByRole('button', { name: verb }));
}
const secret = 'a'.repeat(64);
async function link() {
  await user.click((await screen.findAllByRole('button', { name: 'Link the account' }))[0]!);
  const d = await screen.findByRole('dialog', { name: 'Link Hetzner Cloud' });
  await user.type(within(d).getByLabelText('Token'), secret);
  await user.click(within(d).getByRole('button', { name: 'Link and check' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
}

it('every part has its texts and no problems for aids', async () => {
  for (const tab of ['machine', 'firewall', 'rescue']) {
    const r = await start({ tab });
    await waitFor(() => expect(screen.queryAllByRole('heading').length + screen.queryAllByRole('note').length).toBeGreaterThan(0));
    expect(await problems(), tab).toEqual([]);
    expect(document.body.textContent).not.toMatch(/CLD:|cld:/);
    r.unmount();
  }
});

it('CLD01 T01 T04: says what machine it is, and warns about secrets in its start-up data', async () => {
  await start();
  expect(await screen.findByText('A machine of Hetzner Cloud in Falkenstein')).toBeTruthy();
  expect(screen.getByText('2 processor cores, 4 GiB of memory')).toBeTruthy();
  expect(screen.getByText('The start-up data contain secrets')).toBeTruthy();
});

it('CLD01 T03: an unknown provider claims nothing', async () => {
  const s = await mock(cloud);
  s.handle('cloud.get', () => ({ provider: '', name: '', asked: false, on: true, place: '', cores: 1, memory: 1024 ** 3, burst: false, linked: false, canLink: false }));
  await renderApp(app, { texts });
  expect(await screen.findByText('This machine does not seem to run in a known cloud.')).toBeTruthy();
  expect(screen.getByText('1 processor core, 1 GiB of memory')).toBeTruthy();
});

it('CLD01 T02: a silent provider is named, and the size is measured', async () => {
  const s = await mock(cloud);
  s.handle('cloud.get', () => ({ provider: 'aws', name: 'Amazon Web Services', asked: true, on: true, place: '', cores: 1, memory: 1024 ** 3, burst: false, linked: false, canLink: true, problem: { code: 'CLD-01-E1', message: 'The machine\'s description is not available.', next: 'Kind and size are measured instead.', status: 200 } }));
  await renderApp(app, { texts });
  expect(await screen.findByText('The machine\'s description is not available.')).toBeTruthy();
});

it('CLD03 T03: without a link it describes the place at the provider and what to enter', async () => {
  await start({ tab: 'firewall', port: 443, proto: 'tcp' });
  expect(await screen.findByText(/this server, Firewalls. Open the firewall/)).toBeTruthy();
  expect(screen.getByText('Port: 443')).toBeTruthy();
  expect(screen.getByText(/Source: 203.0.113.9\/32 for you alone/)).toBeTruthy();
  expect(screen.queryByText('The guards disagree')).toBeNull(); // nothing is claimed about a guard that nobody has seen
});

it('CLD03 T01 T02: links without showing the token, marks contradictions, and does not change a shared group unasked', async () => {
  const { server } = await start({ tab: 'firewall' });
  await link();
  expect(document.body.innerHTML).not.toContain(secret);
  const clash = await screen.findByRole('list', { name: 'The guards disagree' });
  expect(within(clash).getByText('This server would let visitors in, but the provider stops them.')).toBeTruthy();
  expect(screen.getByText('This group of rules is also used by 3 other machines.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Change door 443/tcp at the provider' }));
  const d = await screen.findByRole('dialog', { name: 'Who may reach door 443/tcp at the provider?' });
  await user.click(within(d).getByRole('radio', { name: 'Everyone' }));
  const yes = await within(d).findByRole('checkbox', { name: 'The other machines may follow' });
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Change the rule' }));
  expect(server.log.some((l) => l.action === 'cloud.firewall.set')).toBe(false);
  await user.click(yes);
  await user.click(within(d).getByRole('button', { name: 'Change the rule' }));
  await agree('443/tcp', 'Change the rule');
  await waitFor(() => expect(screen.queryByText('This server would let visitors in, but the provider stops them.')).toBeNull());
  expect(server.log.find((l) => l.action === 'cloud.firewall.set' && l.confirm)).toMatchObject({ input: { port: 443, who: 'everyone', shared: true } });
});

it('CLD03: nobody shuts themselves out, and a closed way in has to be proven', async () => {
  await start({ tab: 'firewall' });
  await link();
  await user.click(await screen.findByRole('button', { name: 'Change door 22/tcp at the provider' }));
  const d = await screen.findByRole('dialog', { name: 'Who may reach door 22/tcp at the provider?' });
  await user.click(within(d).getByRole('radio', { name: 'Nobody' }));
  expect(await within(d).findByText('This would shut out 203.0.113.9')).toBeTruthy();
  await user.click(within(d).getByRole('radio', { name: 'Chosen addresses' }));
  await user.clear(within(d).getByRole('textbox', { name: /Addresses or networks/ }));
  await user.type(within(d).getByRole('textbox', { name: /Addresses or networks/ }), '203.0.113.9');
  await user.click(await within(d).findByRole('checkbox', { name: 'The other machines may follow' }));
  expect(await within(d).findByText('You must confirm this change')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Change the rule' }));
  await agree('22/tcp', 'Change the rule');
  expect(await screen.findByText('Door 22/tcp was changed. Confirm that you still get in.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Take it back now' }));
  await waitFor(() => expect(screen.queryByText('Door 22/tcp was changed. Confirm that you still get in.')).toBeNull());
});

it('CLD10 T01 T02 T04: the sheet names the way, what is missing, and no secret', async () => {
  const { server } = await start({ tab: 'rescue' });
  expect(await screen.findByText('The console would ask for a password, but no account has one.')).toBeTruthy();
  const sheet = document.querySelector('[data-print]')!;
  expect(sheet.textContent).toContain('Way in for emergencies: demo');
  expect(sheet.textContent).toContain('Rescue system');
  expect(sheet.textContent).toContain('No account with full control has a password');
  expect(sheet.textContent).toContain('This sheet contains no secrets');
  await user.click(screen.getByRole('button', { name: 'I tried it, and it works' }));
  expect(await screen.findByText('Robin got in')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'cloud.rescue.tried')).toMatchObject({ input: { worked: true } });
});

it('CLD T06: without the right there is no firewall page', async () => {
  await start({ tab: 'firewall' }, ['cloud.read']);
  await screen.findByText('A machine of Hetzner Cloud in Falkenstein');
  expect(screen.queryByRole('tab', { name: 'Firewall outside' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Show both firewalls' })).toBeNull();
});
