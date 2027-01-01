import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it } from 'vitest';
import peopleMock from '@/apps/people/mock.ts';
import Reminder from '@/gate/reminder.tsx';
import { fault } from '@/mock';
import { notifyFault, openOnce, needOf } from '@/sdk';
import { me } from '@/sdk/me.ts';
import { dismissNotice, notices } from '@/sdk/notices.ts';
import { FaultNotice, Select, Field } from '@/ui';
import { mock, onlyPermissions, problems, renderIn } from '@/testing';
import { Shell } from './Shell.tsx';
import { Questions } from './Hosts.tsx';

const user = userEvent.setup();
const click = async (name: string | RegExp, role = 'button') => user.click(await screen.findByRole(role, { name }));
beforeEach(() => localStorage.clear());
const refusal = (data?: Record<string, unknown>) => fault('NO-PERMISSION', 'You may not do this.', { status: 403, data });

it('PRM-07: a refusal carries the missing right, and only a refusal', () => {
  expect(needOf(refusal({ permission: 'files.write', action: 'files.save', object: { kind: 'project', id: 'shop', name: 'shop' } }))).toEqual({ permission: 'files.write', action: 'files.save', object: { kind: 'project', id: 'shop', env: undefined } });
  expect(needOf(refusal())).toBeNull();
  expect(needOf(fault('FIL-01', 'No.', { data: { permission: 'files.write' } }))).toBeNull();
});
it('PRM-07: a refused action can be asked for from its notice, and explained beside a form', async () => {
  const server = await mock(peopleMock);
  renderIn(<FaultNotice fault={refusal({ permission: 'databases.write', action: 'databases.edit' })} />);
  await click('Why?');
  expect(await screen.findByText('Allowed')).toBeTruthy();
  await user.click(within(screen.getByRole('dialog')).getAllByRole('button', { name: 'Close' })[0]!);
  act(() => notifyFault(refusal({ permission: 'databases.write', action: 'databases.edit', object: { kind: 'database', id: 'd1' } })));
  await user.click((await screen.findAllByRole('button', { name: 'Ask for access' })).at(-1)!);
  expect(await screen.findByText('Change rows in databases.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.type(screen.getByLabelText('Reason'), 'An order has the wrong address');
  await click('Send request');
  await screen.findByText('Your request was sent.');
  expect(server.log.find((l) => l.action === 'prm.request.make')?.input).toMatchObject({ permission: 'databases.write', action: 'databases.edit', object: { kind: 'database', id: 'd1' }, hours: 24 });
  // PRM-07-E2: the same request again leads to the open one.
  act(() => notifyFault(refusal({ permission: 'databases.write' })));
  await user.click((await screen.findAllByRole('button', { name: 'Ask for access' })).at(-1)!);
  await user.type(await screen.findByLabelText('Reason'), 'An order has the wrong address');
  await click('Send request');
  expect(await screen.findByText('You already asked for this. It is waiting for an answer.')).toBeTruthy();
});

it('PRM-08: raises rights with name and identity, shows the edge, and ends early', async () => {
  const server = await mock(peopleMock);
  render(<><Shell /><Questions /></>);
  await click(/look and session/);
  await click('Raise my rights', 'menuitem');
  expect((await screen.findByRole<HTMLInputElement>('spinbutton')).value).toBe('15');
  // Production wants a reason.
  await click('Raise my rights');
  expect(await screen.findByText('This is needed.')).toBeTruthy();
  await user.type(screen.getByLabelText('Reason'), 'Repair the mail');
  await click('Raise my rights');
  const d = within(await screen.findByRole('alertdialog'));
  await user.type(d.getByLabelText('Type administrator rights to confirm'), 'administrator rights');
  await user.click(d.getByRole('button', { name: 'Raise my rights' }));
  await user.type(await screen.findByLabelText('Code from your authenticator app'), '123456');
  await click('Confirm with code');
  expect((await screen.findByRole('timer')).textContent).toMatch(/^(15|14) min.* left$/);
  expect(server.log.find((l) => l.action === 'prm.raise.start' && l.confirm)?.input).toEqual({ minutes: 15, reason: 'Repair the mail' });
  await click('End now');
  await waitFor(() => expect(screen.queryByRole('timer')).toBeNull());
  expect(notices.get().some((n) => n.key === 'raised')).toBe(true);
});
it('PRM-08: nobody without the right is offered it, and the end is seen by itself', async () => {
  const server = await mock(peopleMock);
  onlyPermissions(server, ['files.read']);
  render(<Shell />);
  await click(/look and session/);
  await screen.findByRole('menuitem', { name: 'Sign out' });
  expect(screen.queryByRole('menuitem', { name: 'Raise my rights' })).toBeNull();
  act(() => me.set((m) => m && { ...m, raised: { id: 'x', since: new Date().toISOString(), until: new Date(Date.now() + 700).toISOString(), reason: '' } }));
  expect(await screen.findByRole('timer')).toBeTruthy();
  await waitFor(() => expect(screen.queryByRole('timer')).toBeNull(), { timeout: 3000 });
});

it('PRM-06: tells about the end of the access in its last week, once a day', async () => {
  await mock();
  const at = (days: number) => act(() => me.set((m) => m && { ...m, endsAt: new Date(Date.now() + days * 86_400_000).toISOString() }));
  at(20);
  render(<Reminder />);
  expect(notices.get()).toEqual([]);
  at(3);
  await waitFor(() => expect(notices.get()[0]?.text).toMatch(/^Your access to this server ends on /));
  const end = me.get()!.endsAt;
  act(() => dismissNotice(notices.get()[0]!.id));
  act(() => me.set((m) => m && { ...m, endsAt: undefined }));
  act(() => me.set((m) => m && { ...m, endsAt: end }));
  expect(notices.get()).toEqual([]);
});

it('PRM-03: a stream whose right has ended asks for the present rights', async () => {
  const server = await mock(({ stream }) => stream('x', (_, s) => s.end({ code: 'WITHDRAWN', message: 'No longer allowed.', status: 403 })));
  server.me.permissions = ['files.read'];
  openOnce('x', {}, { onMessage() {}, onEnd() {} });
  await waitFor(() => expect(me.get()?.permissions).toEqual(['files.read']));
});

it('shows a choice that is not possible with its reason', async () => {
  await mock();
  renderIn(<Field label="Role"><Select value="a" onChange={() => { throw new Error('chosen'); }} options={[{ value: 'a', label: 'First' }, { value: 'b', label: 'Second', disabledReason: 'Not for you' }]} /></Field>);
  await user.click(screen.getByRole('combobox'));
  const o = await screen.findByRole('option', { name: /Second/ });
  expect(within(o).getByText('Not for you')).toBeTruthy();
  expect(o.getAttribute('aria-disabled')).toBe('true');
});
