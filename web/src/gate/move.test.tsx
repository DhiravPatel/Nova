import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Suspense } from 'react';
import { afterEach, expect, it, vi } from 'vitest';
import accountMock from '@/apps/account/mock.ts';
import { fault as refuse } from '@/mock';
import { live } from '@/sdk/live.ts';
import { me } from '@/sdk/me.ts';
import { session } from '@/sdk/session.ts';
import { mock, problems } from '@/testing';
import { After } from './after.tsx';
import { moving, takeInvitation } from './link.ts';
import Move from './move.tsx';

const user = userEvent.setup();
const token = 'm'.repeat(43);
afterEach(() => moving.set(''));
const look = { name: 'Noor Example', login: 'noor', host: 'nova.example.com', passkeys: true, until: new Date(Date.now() + 3600_000).toISOString(), password: false, shortest: 12 };

async function show(l: object | (() => never)) {
  const s = await mock(accountMock);
  live.stop();
  s.hello = { ...s.hello, signedIn: false };
  me.set(null);
  session.set({ state: 'out', hello: s.hello });
  s.handle('iam.move.look', typeof l === 'function' ? (l as () => never) : () => l);
  await act(async () => { render(<Suspense><Move hello={s.hello} token={token} /></Suspense>); });
  return s;
}

it('IAM-16: takes the personal link out of the address at once', () => {
  history.replaceState(null, '', `/#/move/${token}`);
  takeInvitation();
  expect([location.hash, moving.get()]).toEqual(['', token]);
  history.replaceState(null, '', '/');
});

it('IAM-16-E2: says that a link was used', async () => {
  await show(() => { throw refuse('IAM-16-E2', 'This link has been used. Ask for a new one.', { status: 410 }); });
  expect(await screen.findByText('This link has been used. Ask for a new one.')).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('IAM-16-T05: a bare number leads to an authenticator app', async () => {
  const s = await show({ ...look, host: '203.0.113.9', passkeys: false });
  s.handle('iam.move.begin', () => ({ app: { secret: 'JBSW Y3DP EHPK 3PXP', picture: ['01', '10'] } }));
  s.handle('iam.move.finish', () => { s.hello = { ...s.hello, signedIn: true }; return { done: true }; });
  expect(await screen.findByText(/This address is a bare number/)).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Continue to the app' }));
  await user.type(await screen.findByLabelText('Password'), 'river candle orbit 77');
  await user.type(screen.getByLabelText('Password again'), 'river candle orbit 77');
  await user.type(screen.getByLabelText('First code'), '123 456');
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Finish' }));
  await waitFor(() => expect(s.log.find((l) => l.action === 'iam.move.finish')!.input).toEqual({ token, code: '123 456', password: 'river candle orbit 77', repeat: 'river candle orbit 77' }));
  await waitFor(() => expect(moving.get()).toBe(''));
});

it('IAM-15: asks about a new device after the sign-in', async () => {
  const s = await mock(accountMock);
  const done = vi.fn(() => Promise.resolve());
  const news = [{ id: 'n1', device: 'Chrome, Windows', ip: '203.0.113.50', mode: 'public', at: new Date().toISOString() }];
  const { rerender } = render(<After hello={s.hello} news={news} onDone={done} />);
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'This was me' }));
  await waitFor(() => expect(done).toHaveBeenCalled());
  expect(s.log.some((l) => l.action === 'iam.devices.mine')).toBe(true);
  rerender(<After key="2" hello={s.hello} news={[]} move={{ host: 'nova.example.com', passkeys: true }} onDone={done} />);
  await user.click(screen.getByRole('button', { name: 'Do it now' }));
  expect(location.hash).toBe('#/account?tab=methods');
  history.replaceState(null, '', '/');
});
