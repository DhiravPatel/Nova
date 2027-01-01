import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Suspense } from 'react';
import { afterEach, expect, it } from 'vitest';
import peopleMock from '@/apps/people/mock.ts';
import { live } from '@/sdk/live.ts';
import { me } from '@/sdk/me.ts';
import { session } from '@/sdk/session.ts';
import { mock, problems } from '@/testing';
import { fromHash } from '@/shell/address.ts';
import Invitation from './invitation.tsx';
import gate from './en.json';
import { invitation, takeInvitation } from './link.ts';

const user = userEvent.setup();
afterEach(() => invitation.set(''));
const click = async (name: string) => user.click(await screen.findByRole('button', { name }));
/** Nobody is signed in, unless `inside`. */
async function show(token: string, inside = false) {
  const s = await mock(peopleMock);
  if (!inside) {
    live.stop();
    s.hello = { ...s.hello, signedIn: false };
    me.set(null);
    session.set({ state: 'out', hello: s.hello });
  }
  invitation.set(token);
  await act(async () => { render(<Suspense><Invitation hello={s.hello} token={token} /></Suspense>); });
  return s;
}

it('PRM-01: takes the secret out of the address at once', () => {
  history.replaceState(null, '', '/#/invite/abc-1');
  expect(fromHash(location.hash)).toBeNull();
  takeInvitation();
  expect([location.hash, invitation.get()]).toEqual(['', 'abc-1']);
  invitation.set('');
  history.replaceState(null, '', '/#/people?tab=roles');
  takeInvitation();
  expect([location.hash, invitation.get()]).toEqual(['#/people?tab=roles', '']);
  history.replaceState(null, '', '/');
});
it('PRM-01: says who invites whom to what, then creates the person', async () => {
  const s = await show('demo-token');
  expect(await screen.findByText('Robin Example invites you, Noor Example, to work on the server web-1.')).toBeTruthy();
  expect(screen.getByText('Project shop')).toBeTruthy();
  expect(screen.getByText('See projects.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await click('Accept invitation');
  await user.type(screen.getByLabelText('Password'), 'three quiet river stones');
  await user.type(screen.getByLabelText('Password again'), 'three quiet river stones');
  expect(await problems()).toEqual([]);
  await click('Continue to the app');
  await user.type(await screen.findByLabelText('First code'), '000000');
  await click('Finish');
  expect(await screen.findByText('That code does not match.')).toBeTruthy();
  await user.clear(screen.getByLabelText('First code'));
  await user.type(screen.getByLabelText('First code'), '123456');
  await click('Finish');
  expect(await screen.findByText('AB3C-DEFG-HJK3')).toBeTruthy();
  const calls = s.log.filter((l) => l.action.startsWith('prm.invite.'));
  expect(calls.every((l) => l.via === 'http')).toBe(true);
  expect(calls.at(-1)?.input).toEqual({ token: 'demo-token', name: 'Noor Example', login: 'noor', password: 'three quiet river stones', app: 'x1', appCode: '123456' });
  await click('Do this later');
  await waitFor(() => expect([session.get().state, invitation.get()]).toEqual(['in', '']));
});
it('PRM-01: a taken user name stands at its field', async () => {
  await show('demo-token');
  await click('Accept invitation');
  await user.clear(screen.getByLabelText('User name'));
  await user.type(screen.getByLabelText('User name'), 'robin');
  await user.type(screen.getByLabelText('Password'), 'three quiet river stones');
  await user.type(screen.getByLabelText('Password again'), 'three quiet river stones');
  await click('Continue to the app');
  await waitFor(() => expect(screen.getByLabelText('User name').getAttribute('aria-invalid')).toBe('true'));
});
it('PRM-01-E1: an old link leads to the sign-in', async () => {
  await show('old');
  expect(await screen.findByText('This invitation has expired. Ask for a new one.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await click(gate.toSignIn);
  expect(invitation.get()).toBe('');
});
it('PRM-01: "this is not for me" declines after a second look', async () => {
  const s = await show('demo-token');
  await click('This is not for me');
  expect(s.log.some((l) => l.action === 'prm.invite.decline')).toBe(false);
  await click('Decline invitation');
  expect(await screen.findByText('The invitation is declined')).toBeTruthy();
});
it('PRM-01: somebody else is signed in here', async () => {
  const s = await show('demo-token', true);
  expect(await screen.findByText('You are signed in as Robin Example')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Accept invitation' })).toBeNull();
  await click('Sign out and continue');
  await waitFor(() => expect(session.get().state).toBe('out'));
  expect(s.hello.signedIn).toBe(false);
  expect(await screen.findByRole('button', { name: 'Accept invitation' })).toBeTruthy();
});
it('PRM-01: the desktop stays loaded behind the page and comes back', async () => {
  const { Root } = await import('@/shell/Root.tsx');
  await mock(peopleMock);
  render(<Root />);
  await screen.findByRole('navigation');
  act(() => invitation.set('demo-token'));
  expect(await screen.findByText('You are signed in as Robin Example')).toBeTruthy();
  expect(screen.queryByRole('navigation')).toBeNull();
  await click('Stay signed in');
  expect(await screen.findByRole('navigation')).toBeTruthy();
});
