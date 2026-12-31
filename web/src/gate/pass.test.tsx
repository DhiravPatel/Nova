import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Suspense } from 'react';
import { beforeEach, expect, it, vi } from 'vitest';
import { fault, type MockApi } from '@/mock';
import { session } from '@/sdk/session.ts';
import { mock, problems } from '@/testing';
import Pass from './pass.tsx';
import { gateWish } from './wish.ts';

const script = ['javascript', 'alert(1)'].join(':');
beforeEach(() => sessionStorage.clear());
const show = async (answer: MockApi['handle'] extends (a: string, f: infer F) => unknown ? F : never) => {
  const s = await mock((api) => api.handle('domains.gate.pass', answer));
  const leave = vi.fn();
  await act(async () => { render(<Suspense><Pass hello={session.get().hello!} site="shop1" to="/reports?page=2" leave={leave} /></Suspense>); });
  return { s, leave };
};

it('DOM08: takes only a path of the address itself from the outside', () => {
  const at = (pathname: string, search = '') => gateWish({ pathname, search });
  expect(at('/gate/shop1', '?to=%2Fa%3Fb%3D1')).toEqual({ site: 'shop1', to: '/a?b=1' });
  // The gate hangs its mark behind #; without it nobody could come in.
  expect(at('/gate/shop1', '?to=%2Fa%23nova-begin%3DX')).toEqual({ site: 'shop1', to: '/a#nova-begin=X' });
  expect(at('/gate/shop1/')).toEqual({ site: 'shop1', to: '/' });
  for (const to of ['https://evil.example', '//evil.example', '/\\evil.example', script, '']) expect(at('/gate/shop1', `?to=${encodeURIComponent(to)}`), to).toEqual({ site: 'shop1', to: '/' });
  for (const p of ['/', '/gate', '/gate/', '/gate/a/b', '/gate/%2e%2e', '/gatex/a']) expect(at(p), p).toBeNull();
});
it('DOM08: asks for one pass and goes back', async () => {
  const { s, leave } = await show(() => ({ url: 'https://shop.example/.nova/enter?pass=x' }));
  await waitFor(() => expect(leave).toHaveBeenCalledWith('https://shop.example/.nova/enter?pass=x'));
  const calls = s.log.filter((l) => l.action === 'domains.gate.pass');
  expect(calls.map((l) => l.input)).toEqual([{ site: 'shop1', to: '/reports?page=2' }]);
});
it('DOM08: tells a refused person in plain words', async () => {
  const { leave } = await show(() => { throw fault('NO-PERMISSION', 'No.', { status: 403 }); });
  expect(await screen.findByText('You may not open this address')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Sign in as somebody else' })).toBeTruthy();
  expect(leave).not.toHaveBeenCalled();
  expect(await problems()).toEqual([]);
});
it('DOM08: shows other faults with the way to try again, and never follows a strange address', async () => {
  let url = script;
  const { leave } = await show(() => ({ url }));
  await screen.findByRole('button', { name: 'Try again' });
  expect(leave).not.toHaveBeenCalled();
  url = 'https://shop.example/';
  await userEvent.click(screen.getByRole('button', { name: 'Try again' }));
  await waitFor(() => expect(leave).toHaveBeenCalledWith(url));
});
it('DOM08: stops when the browser goes round in circles', async () => {
  sessionStorage.setItem('nova.gate.shop1', JSON.stringify([Date.now(), Date.now(), Date.now()]));
  const { s } = await show(() => ({ url: 'https://shop.example/' }));
  expect(await screen.findByText('Your browser comes back again and again.')).toBeTruthy();
  expect(s.log.some((l) => l.action === 'domains.gate.pass')).toBe(false);
});
it('DOM08: a guest sees the pass page in place of the desktop, and first the sign-in', async () => {
  history.replaceState(null, '', '/gate/shop1?to=%2Fa');
  try {
    const { Root } = await import('@/shell/Root.tsx');
    const s = await mock((api) => api.handle('domains.gate.pass', () => { throw fault('NO-PERMISSION', 'No.', { status: 403 }); }));
    const hello = session.get().hello!;
    s.log.length = 0;
    render(<Root />);
    expect(await screen.findByText('You may not open this address')).toBeTruthy();
    expect(screen.queryByRole('navigation')).toBeNull();
    s.log.length = 0;
    act(() => session.set({ state: 'out', hello }));
    expect(await screen.findByLabelText(/password/i, { selector: 'input' })).toBeTruthy();
    expect(s.log.some((l) => l.action === 'domains.gate.pass')).toBe(false);
  } finally {
    history.replaceState(null, '', '/');
  }
});
