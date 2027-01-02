import { execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import security from './mock.ts';
import { network, networks } from './nets.ts';
import { newPair, openssh } from './newkey.ts';
import { sections } from './sections.ts';

const user = userEvent.setup();
async function start(params = {}, permissions?: string[]) {
  const s = await mock(security);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  if (permissions) onlyPermissions(s, permissions);
  return Object.assign(await renderApp(app, { texts, params }), { server: s });
}
/** Answers the question of the server, by typing the name. */
async function agree(name: string, verb: string) {
  const d = await screen.findByRole('alertdialog');
  await user.type(within(d).getByRole('textbox'), name);
  await user.click(within(d).getByRole('button', { name: verb }));
}

it('every section has its texts, no problems for aids, and no missing text', async () => {
  for (const s of sections) {
    const r = await start({ section: s.id });
    await waitFor(() => expect(screen.queryAllByRole('heading').length + screen.queryAllByRole('list').length).toBeGreaterThan(0));
    expect(await problems(), s.id).toEqual([]);
    expect(document.body.textContent).not.toMatch(/SEC:|sec:/);
    r.unmount();
  }
});

it('SEC02: shows the combined effect, the danger first, and containers truthfully', async () => {
  await start({ section: 'firewall' });
  const open = await screen.findByRole('list', { name: 'Open to everyone' });
  const first = within(open).getAllByRole('listitem')[0]!;
  expect(first.textContent).toContain('5432/tcp');
  expect(within(first).getByText('Container')).toBeTruthy();
  expect(screen.getByText('A database or tool is open to the whole internet.')).toBeTruthy();
});

it('SEC02 T01 SECR1: limits a door, then waits for a confirmation and can take it back', async () => {
  const { server } = await start({ section: 'firewall' });
  await user.click(await screen.findByRole('button', { name: 'Change door 5432/tcp' }));
  const d = await screen.findByRole('dialog', { name: 'Who may reach door 5432/tcp?' });
  expect(await within(d).findByText('The internet will no longer reach: 5432/tcp.')).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Apply the rule' }));
  await agree('5432/tcp', 'Apply the change');
  expect(await screen.findByText('The firewall was changed. Confirm that you still get in.')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'security.firewall.set' && l.confirm)).toMatchObject({ input: { port: 5432, proto: 'tcp', who: 'private', from: [] } });
  await user.click(screen.getByRole('button', { name: 'Take it back now' }));
  await waitFor(() => expect(within(screen.getByRole('list', { name: 'Open to everyone' })).getByText('5432/tcp')).toBeTruthy());
  await waitFor(() => expect(screen.queryByRole('timer')).toBeNull());
});

it('SEC02 T02: a rule that shuts the person out cannot be sent before the exception', async () => {
  const { server } = await start({ port: 22 });
  const d = await screen.findByRole('dialog', { name: 'Who may reach door 22/tcp?' });
  expect(await within(d).findByText('You would lose your own way in.')).toBeTruthy();
  const go = within(d).getByRole('button', { name: /Apply the rule/ });
  await user.click(go);
  expect(server.log.some((l) => l.action === 'security.firewall.set')).toBe(false);
  await user.click(within(d).getByRole('checkbox', { name: 'Keep my own address' }));
  await waitFor(() => expect(within(d).queryByText('You would lose your own way in.')).toBeNull());
  await user.click(within(d).getByRole('button', { name: 'Apply the rule' }));
  await agree('22/tcp', 'Apply the change');
  await waitFor(() => expect(server.log.find((l) => l.action === 'security.firewall.set' && l.confirm)?.input).toMatchObject({ except: true }));
});

it('SEC02: the basis keeps websites and SSH, and not the database', async () => {
  const { server } = await start({ section: 'firewall' });
  await user.click(await screen.findByRole('button', { name: 'Set up the recommended basis' }));
  const d = await screen.findByRole('dialog', { name: 'Set up the recommended basis' });
  expect(within(d).getByRole('checkbox', { name: '22/tcp sshd' }).getAttribute('data-state')).toBe('checked');
  expect(within(d).getByRole('checkbox', { name: '5432/tcp postgres' }).getAttribute('data-state')).toBe('unchecked');
  await user.click(within(d).getByRole('button', { name: 'Apply the basis' }));
  await agree('firewall', 'Apply the change');
  await waitFor(() => expect((server.log.find((l) => l.action === 'security.firewall.basis' && l.confirm)?.input as { open: { port: number }[] }).open.map((o) => o.port)).toEqual([22, 80, 443]));
});

it('SEC03 T01 T02 T03: makes a command, compares, and names an address that stayed silent', async () => {
  await start({ section: 'outside' });
  await user.click(await screen.findByRole('button', { name: 'Make the command' }));
  const box = await screen.findByRole('textbox', { name: 'What the command has said' });
  await user.type(box, 'nova x end');
  await user.click(screen.getByRole('button', { name: 'Compare the result' }));
  expect(await screen.findByText('The outside check could not run.')).toBeTruthy();
  await user.type(box, ' open');
  await user.click(screen.getByRole('button', { name: 'Compare the result' }));
  expect(await screen.findByText('2 doors need your attention.')).toBeTruthy();
  expect(screen.getByText('Open against the rules')).toBeTruthy();
  expect(screen.getByText('Nothing answered at 2001:db8::5.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Limit this door' }));
  expect(await screen.findByRole('dialog', { name: 'Who may reach door 5432/tcp?' })).toBeTruthy();
});

it('SEC04 T01 T02: names the account without a key, and takes an exception', async () => {
  const { server } = await start({ section: 'ssh' });
  await user.click(await screen.findByRole('button', { name: 'Change the settings' }));
  const d = await screen.findByRole('dialog', { name: 'Change the settings' });
  expect(await within(d).findByText('“backup” signs in with a password and has no key.')).toBeTruthy();
  expect(await problems(d)).toEqual([]);
  await user.click(within(d).getByRole('button', { name: /Apply the settings/ }));
  expect(server.log.some((l) => l.action === 'security.ssh.set')).toBe(false);
  await user.click(within(d).getByRole('checkbox', { name: 'Let backup use the password further on' }));
  await waitFor(() => expect(within(d).getByRole('button', { name: 'Apply the settings' }).getAttribute('aria-disabled')).not.toBe('true'));
  await user.click(within(d).getByRole('button', { name: 'Apply the settings' }));
  await agree('SSH', 'Apply the settings');
  expect(await screen.findByText('The SSH server was changed. Confirm that you still get in.')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'security.ssh.set' && l.confirm)?.input).toMatchObject({ passwords: 'refuse', root: 'refuse', methods: 'modern', except: ['backup'] });
});

it('SEC05 T03 T04: a key without an owner comes first, once with all places and the tool that writes it', async () => {
  await start({ section: 'keys' });
  const first = within(await screen.findByRole('list', { name: 'SSH keys' })).getAllByRole('listitem')[0]!;
  expect(first.textContent).toContain('Without an owner');
  expect(first.textContent).toContain('Opens the account root');
  expect(first.textContent).toContain('Opens the account robin');
  expect(first.textContent).toContain('cloud-init writes this file. The key could return.');
  expect(screen.getByText('1 key has no owner.')).toBeTruthy();
});

it('SEC05 T02 T08: the last key stays, another one is refused and put back', async () => {
  await start({ section: 'keys' });
  await user.click(await screen.findByRole('button', { name: 'Remove the key Robin' }));
  await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Remove' }));
  await agree('robin', 'Remove');
  const d = await screen.findByRole('dialog', { name: 'Remove the key Robin' });
  expect(await within(d).findByText('This is the last key for this server.')).toBeTruthy();
  await user.click(within(d).getByRole('button', { name: 'Cancel' }));
  await user.click(screen.getByRole('button', { name: 'Remove the key old-laptop' }));
  await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Remove' }));
  await agree('SSH', 'Remove');
  await user.click(await screen.findByRole('button', { name: '1 removed key' }));
  expect(screen.getByText(/Refused by Robin/)).toBeTruthy();
});

it('SEC05 T01: a private key is never sent', async () => {
  const { server } = await start({ section: 'keys', addKey: true });
  const d = await screen.findByRole('dialog', { name: 'Add a key' });
  const box = within(d).getByRole('textbox', { name: 'Public key' });
  await user.type(box, '-----BEGIN OPENSSH PRIVATE KEY-----');
  await user.click(within(d).getByRole('button', { name: 'Add a key' }));
  expect(await within(d).findByText(/This is a private key/)).toBeTruthy();
  expect(server.log.some((l) => l.action === 'security.keys.add')).toBe(false);
  await user.clear(box);
  await user.type(box, 'ssh-ed25519 AAAA me');
  await user.click(within(d).getByRole('button', { name: 'Add a key' }));
  await agree('robin', 'Add a key');
  await waitFor(() => expect(server.log.find((l) => l.action === 'security.keys.add' && l.confirm)?.input).toMatchObject({ account: 'robin', person: 'p1', key: 'ssh-ed25519 AAAA me', from: [], tunnel: false }));
});

it('SEC06 T01 T02 T08: shows who is blocked and who was left out, blocks and releases', async () => {
  const { server } = await start({ section: 'blocks' });
  expect(await screen.findByText(/203\.0\.113\.40 failed 22 times at SSH\./)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Release 198.51.100.23' }));
  await waitFor(() => expect(screen.queryByText('198.51.100.23')).toBeNull());
  await user.click(screen.getByRole('button', { name: 'Block an address' }));
  const d = await screen.findByRole('dialog', { name: 'Block an address' });
  await user.type(within(d).getByRole('textbox', { name: 'Address' }), '203.0.113.9');
  await user.click(within(d).getByRole('button', { name: 'Block the address' }));
  expect(await within(d).findByText('Your office network was about to be blocked.')).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'security.blocks.add')).toHaveLength(1);
});

it('T07: who may only look gets no buttons that change something', async () => {
  for (const section of ['firewall', 'ssh', 'keys', 'blocks', 'outside']) {
    const r = await start({ section }, ['security.read']);
    await waitFor(() => expect(document.body.textContent!.length).toBeGreaterThan(200));
    expect(screen.queryByRole('button', { name: /^(Change|Remove|Release|Add|Block an|Set up|Make the|Name the)/ }), section).toBeNull();
    r.unmount();
  }
});

it('reads addresses and networks as the server wants them', () => {
  expect(network('203.0.113.7')).toBe('203.0.113.7/32');
  expect(network('203.0.113.7/24')).toBe('203.0.113.0/24');
  expect(network('255.255.255.255/1')).toBe('128.0.0.0/1');
  expect(network('2001:DB8::1')).toBe('2001:db8::1/128');
  expect(network('2001:db8:1:2:3::9/64')).toBe('2001:db8:1:2::/64');
  expect(network('2001:db8:ffff::/33')).toBe('2001:db8:8000::/33');
  for (const x of ['', 'x', '1.2.3', '1.2.3.256', '0.0.0.0/0', '1.2.3.4/33', '::/0', '1.2.3.4/8/8', ':::', 'a.b']) expect(network(x), x).toBeNull();
  expect(networks('1.2.3.4, 1.2.3.4\n5.6.7.8 oops')).toEqual({ list: ['1.2.3.4/32', '5.6.7.8/32'], wrong: 'oops' });
});

it('SEC05: a key made in the browser is one that OpenSSH reads', async () => {
  const k = await newPair('nova');
  const pair = k ?? openssh(new Uint8Array(32).fill(1), new Uint8Array(32).fill(2), 'nova', 7);
  expect(k, 'this Node.js makes ed25519 keys').toBeTruthy();
  const dir = mkdtempSync(join(tmpdir(), 'nv-sec-'));
  try {
    const file = join(dir, 'key');
    writeFileSync(file, pair.privateKey, { mode: 0o600 });
    expect(execFileSync('ssh-keygen', ['-y', '-P', '', '-f', file], { encoding: 'utf8' }).trim().split(' ').slice(0, 2).join(' ')).toBe(pair.publicKey);
  } finally {
    rmSync(dir, { recursive: true });
  }
});

it('PRV08 PRV03: the firewall shows shared previews, and the consent can be withdrawn here', async () => {
  const { server } = await start({ section: 'firewall' });
  expect((await screen.findByRole('list', { name: 'Shared previews' })).textContent).toContain('For everyone with the link, by Robin. With a password.');
  await user.click(await screen.findByRole('button', { name: 'Withdraw' }));
  await waitFor(() => expect(screen.queryByText('NOVA closes new ports by itself.')).toBeNull());
  expect(server.log.some((l) => l.action === 'security.consent.withdraw')).toBe(true);
});
