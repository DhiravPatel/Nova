import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import security from './mock.ts';

const user = userEvent.setup();
async function start(section: string, permissions?: string[]) {
  const s = await mock(security);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params: { section } }), { server: s });
}
async function agree(name: string, verb: string) {
  const d = await screen.findByRole('alertdialog');
  await user.type(within(d).getByRole('textbox'), name);
  await user.click(within(d).getByRole('button', { name: verb }));
}

/** Everything that the server can find (internal/modules/sec). */
const checks = ['door-open', 'firewall-basis', 'firewall-unread', 'outside', 'ssh-passwords', 'ssh-root', 'ssh-root-key', 'ssh-methods', 'key-of-removed-person', 'key-without-owner', 'key-weak', 'blocks-off', 'account-empty-password', 'second-root', 'service-with-shell',
  'admin-without-person', 'account-unused', 'sudo-dangling', 'sudo-hidden-root', 'sudo-free', 'startup-secrets', 'identity-older', 'identity-wide', 'identity-open', 'records-gap', 'sign-in-denied', 'weakness', 'restart-due', 'secret-public', 'secret-was-public', 'secret-readable',
  'update-lists-old', 'updates-by-hand', 'update-held', 'person-weak-sign-in', 'secret-in-repository', 'project-without-backup', 'backup-old', 'runtime-over', 'runtime-soon-over', 'container-risky', 'nova-hole'];

it('SECR2: every finding has an explanation and a next step', () => {
  const points = texts.point as Record<string, Record<string, string>>;
  for (const c of checks) for (const k of ['title', 'why', 'next']) expect(points[c]?.[k], `${c} ${k}`).toBeTruthy();
  expect(Object.keys(points).sort()).toEqual([...checks].sort());
});

it('SEC01 T01 T02: the worst five first, the number is marked as incomplete, and full marks are not called safe', async () => {
  await start('score');
  const top = (await screen.findAllByRole('list', { name: 'Open points' }))[0]!;
  const rows = within(top).getAllByRole('listitem');
  expect(rows).toHaveLength(5);
  expect(rows[0]!.textContent).toContain('postgres on port 5432 is open to the whole internet.');
  expect(rows[0]!.textContent).toContain('Critical');
  expect(rows[0]!.textContent).toContain('Next step:');
  expect(screen.getByText('1 of 20 checks could not run.')).toBeTruthy();
  expect(screen.getByText('Look from outside: Nobody has looked from outside yet.')).toBeTruthy();
  expect(screen.getByText(/It never means “safe”/)).toBeTruthy();
});

it('SEC01: no number is shown if too little was checked', async () => {
  const s = await mock(security);
  s.handle('security.score.get', () => ({ at: new Date().toISOString(), level: 'personal', own: false, open: [], aside: [], lower: [], checks: 4, fine: ['ssh'], missing: [{ name: 'keys', feature: 'SEC-05' }, { name: 'updates', feature: 'SEC-01' }, { name: 'backups', feature: 'SEC-01' }], past: [], problem: { code: 'SEC-01-E1', message: '3 of 4 checks could not run.', status: 503 } }));
  await renderApp(app, { texts, params: { section: 'score' } });
  expect(await screen.findByText('There is no number yet, because too many checks could not run.')).toBeTruthy();
  expect(screen.queryByText('No known gaps were found.')).toBeNull();
});

it('SEC01 T03: a point is put aside only with a reason, and comes back', async () => {
  const { server } = await start('score');
  await user.click(await screen.findByRole('button', { name: 'Does not apply: SSH accepts passwords.' }));
  const d = await screen.findByRole('dialog', { name: 'This point does not apply' });
  await user.click(within(d).getByRole('button', { name: 'Leave it for now' }));
  expect(within(d).getAllByRole('alert').length).toBeGreaterThan(0);
  expect(server.log.some((l) => l.action === 'security.score.aside')).toBe(false);
  await user.type(within(d).getByLabelText('Reason'), 'Only from the office');
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Leave it for now' }));
  await user.click(await screen.findByRole('button', { name: '1 point that does not apply' }));
  expect(screen.getByText(/Put aside by Robin: “Only from the office”/)).toBeTruthy();
  expect(server.log.find((l) => l.action === 'security.score.aside')).toMatchObject({ input: { key: 'ssh-passwords:ssh', reason: 'Only from the office', until: expect.stringMatching(/^\d{4}-\d\d-\d\d$/) } });
  await user.click(screen.getByRole('button', { name: 'Count again: SSH accepts passwords.' }));
  await waitFor(() => expect(screen.queryByText(/Put aside by Robin/)).toBeNull());
});

it('SEC07 T01 T02: sentences for each visit, gaps as a finding, and a question to the person', async () => {
  const { server } = await start('signins');
  const list = await screen.findByRole('list', { name: 'Sign-ins' });
  const dana = within(list).getAllByRole('listitem')[0]!;
  expect(dana.textContent).toContain('Signed in by SSH with a key from 198.51.100.77');
  expect(within(dana).getByText('New place')).toBeTruthy();
  expect(screen.getByText('Records are missing for a time')).toBeTruthy();
  expect(within(list).getByText(/1,440 times/)).toBeTruthy(); // SEC07 T03: a machine is summed up
  expect(within(list).queryByText('test')).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Ask Dana about this sign-in' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'security.signins.ask')).toBe(true));
  await user.click(screen.getByRole('button', { name: 'It was me' }));
  expect(await screen.findByText('Confirmed by the person')).toBeTruthy();
});

it('SEC08 T01 T03 T04: what is urgent today, why, and what a restart needs', async () => {
  await start('weaknesses');
  const now = await screen.findByRole('list', { name: 'Today' });
  expect(within(now).getAllByRole('listitem').length).toBeGreaterThan(0);
  expect(now.textContent).toContain('openssl');
  expect(now.textContent).toContain('Used for attacks now');
  expect(now.textContent).toContain('known attacks, reachable from outside, high severity');
  expect(screen.getByText('Restart what still uses the old version: php8.3-fpm.service.', { exact: false })).toBeTruthy();
  expect(screen.getByText('The software inside of containers is not examined.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: '1 more that can wait' }));
  expect(screen.getByText('Stop it if you do not need it.')).toBeTruthy();
});

it('SEC08 SECR3: names what leaves the server before it does', async () => {
  const { server } = await start('weaknesses');
  await user.click(await screen.findByRole('button', { name: 'Settings' }));
  const d = await screen.findByRole('dialog', { name: 'Settings' });
  expect(d.textContent).toMatch(/osv\.dev.*cisa\.gov/);
  await user.click(within(d).getByRole('switch', { name: /Ask the public lists/ }));
  await user.click(within(d).getByRole('button', { name: 'Save the settings' }));
  await waitFor(() => expect(server.log.find((l) => l.action === 'security.weak.settings')).toMatchObject({ input: { outside: false } }));
  expect(await screen.findByText('Only the security updates of the system are compared')).toBeTruthy();
});

it('SEC10 T01 T02 T03: closes a file, never shows a value, and keeps an example apart', async () => {
  const { server } = await start('secrets');
  expect(await screen.findByText('This file can be downloaded by anyone: ".env" of "shop".')).toBeTruthy();
  expect(screen.getByText(/Closed by NOVA at once/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Close access to /home/dana/tool/settings.py' })).toBeNull(); // not with somebody else's account
  await user.click(screen.getByRole('button', { name: 'Close access to /srv/shop/config/mail.ini' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'security.secrets.close')).toBe(true));
  await user.click(screen.getByRole('button', { name: 'Mark /srv/shop/.env.example as harmless' }));
  const d = await screen.findByRole('dialog', { name: 'Mark this as harmless' });
  await user.type(within(d).getByLabelText('Reason'), 'Only an example');
  await user.click(within(d).getByRole('button', { name: 'Leave it for now' }));
  expect(await screen.findByRole('button', { name: '1 marked as harmless' })).toBeTruthy();
});

it('SEC10 T10: has the path of a public file refused, and allows it again', async () => {
  const { server } = await start('secrets');
  await user.click(await screen.findByRole('button', { name: 'Refuse the address of /srv/shop/public/config.js' }));
  expect(await screen.findByText('The path is refused at shop.example.org.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Allow the address of /srv/shop/public/config.js again' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'security.secrets.unblock')).toBe(true));
});

it('SEC12 T01 T02 T03 T08: rules in words, a dangling name, and a lock with a way back', async () => {
  await start('accounts');
  expect(await screen.findByText('ubuntu may do everything as root without a password.')).toBeTruthy();
  expect(screen.getByText('This rule uses names that do not exist any more.')).toBeTruthy();
  expect(screen.getByText('In truth this is full control')).toBeTruthy();
  expect(screen.getByText(/This is the standard account of Amazon Web Services/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Lock robin' })).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Lock ubuntu' }));
  await agree('ubuntu', 'Lock the account');
  expect(await screen.findByText(/Robin locked ubuntu/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Take back the change to ubuntu' }));
  await agree('ubuntu', 'Take back');
  await waitFor(() => expect(screen.queryByText(/Robin locked ubuntu/)).toBeNull());
});

it('SEC17 T01 T02: suggests who has asked, and names a service that would lose the access', async () => {
  const { server } = await start('identity');
  await user.click(await screen.findByRole('button', { name: 'Choose who may ask' }));
  const d = await screen.findByRole('dialog', { name: 'Choose who may ask' });
  expect(within(within(d).getByRole('list', { name: 'Chosen services' })).getByText('backup')).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('radio', { name: 'Nobody' }));
  await user.click(within(d).getByRole('button', { name: 'Protect the identity' }));
  await agree('identity', 'Protect the identity');
  expect(await within(d).findByText('"backup" uses the cloud identity.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Allow it' }));
  await user.click(within(d).getByRole('button', { name: 'Protect the identity' }));
  await agree('identity', 'Protect the identity');
  expect(await screen.findByText('Chosen services: backup')).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'security.identity.set' && l.confirm).at(-1)).toMatchObject({ input: { allow: 'chosen', accounts: ['backup'], known: [] } });
});

it('T06: who may not search or change accounts does not see these parts', async () => {
  await start('accounts', ['security.read']);
  await screen.findByRole('tab', { name: 'Overview' });
  for (const name of ['Accounts', 'Weaknesses', 'Exposed secrets']) expect(screen.queryByRole('tab', { name })).toBeNull();
  await waitFor(() => expect(screen.queryAllByRole('button', { name: /^Does not apply/ })).toHaveLength(0));
});
