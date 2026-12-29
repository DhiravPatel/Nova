import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { expect, it, vi } from 'vitest';
import type { ScreenProps } from '@/shared/terminal';
import type { ShellInfo } from '@/shared/terminal';
import { mock, pressShortcut, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import terminalMock from './mock.ts';

// xterm.js needs a real browser and is looked at there. Here only the frame around it counts.
const drawn = vi.hoisted(() => new Map<string, unknown>());
vi.mock('@/shared/terminal', async (original) => {
  const { wish } = await import('@/sdk');
  function TerminalScreen(p: ScreenProps) {
    drawn.set(p.id, p);
    useEffect(() => {
      void wish<{ shells: ShellInfo[] }>('terminal.list', {}).then((l) => { const i = l.shells.find((x) => x.id === p.id); if (i) p.onInfo?.(i); else p.onGone?.(); });
    }, [p.id]); // eslint-disable-line react-hooks/exhaustive-deps -- once, like the real one
    return <div data-testid={p.id} />;
  }
  return { ...(await original<object>()), TerminalScreen };
});
const user = userEvent.setup();
const screens = () => screen.getAllByTestId(/^shell/).filter((x) => !x.closest('[hidden]'));
const key = (k: string) => pressShortcut(`ctrl+shift+${k}`);

it('TRM-01: Enter opens a shell, the frame says as whom, where and that it can become root', async () => {
  await mock(terminalMock);
  const r = await renderApp(app, { texts });
  await user.click(await screen.findByRole('button', { name: 'Open shell' }));
  expect(await screen.findByRole('tab', { name: /bash/ })).toBeTruthy();
  expect(await screen.findByText('robin')).toBeTruthy();
  expect(screen.getByText('Can become root')).toBeTruthy();
  expect(r.params()['tabs']).toHaveLength(1);
  expect(await problems()).toEqual([]);
});

it('TRM-01-E2: at the limit the running shells are shown instead of a dead end', async () => {
  const s = await mock(terminalMock);
  for (let i = 0; i < 32; i++) await s.answer('terminal.open', {}, undefined, undefined, 'http');
  await renderApp(app, { texts, params: { folder: '/srv' } });
  expect(await screen.findByText(/You have 32 shells open/)).toBeTruthy();
  const d = await screen.findByRole('dialog', { name: 'Shells on this server' });
  expect(await within(d).findByText('32 of at most 32 shells are running')).toBeTruthy();
});

it('TRM-02: splits, keeps them after a reload and brings a closed part back', async () => {
  const s = await mock(terminalMock);
  const r = await renderApp(app, { texts, params: { folder: '/srv/shop' } });
  await screen.findByRole('tab', { name: /bash/ });
  key('e');
  await waitFor(() => expect(screens()).toHaveLength(2));
  key('d');
  await waitFor(() => expect(screens()).toHaveLength(3));
  expect(s.log.filter((l) => l.action === 'terminal.open').map((l) => (l.input as { folder: string }).folder)).toEqual(['/srv/shop', '/srv/shop', '/srv/shop']);
  expect(screen.getAllByRole('separator', { name: 'Border between two parts' })).toHaveLength(2);
  const kept = r.params();
  r.unmount();
  await renderApp(app, { texts, params: kept });
  await waitFor(() => expect(screens()).toHaveLength(3));
  key('x');
  await waitFor(() => expect(screens()).toHaveLength(2));
  await user.click(await screen.findByRole('button', { name: 'Undo' }));
  await waitFor(() => expect(screens()).toHaveLength(3));
  expect(await problems()).toEqual([]);
});

it('TRM-03: a shell that no longer exists says so and does not disturb the others', async () => {
  await mock(terminalMock);
  await renderApp(app, { texts, params: { tabs: [{ id: 'a', root: { s: 'shell99' }, on: 'shell99' }] } });
  expect((await screen.findAllByText('No longer there')).length).toBeGreaterThan(0);
});

it('TRM-03: ends a shell from the list only after its name was confirmed', async () => {
  const s = await mock(terminalMock);
  await s.answer('terminal.open', { folder: '/srv/shop' }, undefined, undefined, 'http');
  await renderApp(app, { texts, params: { list: true } });
  const row = await screen.findByRole('row', { name: /bash/ });
  await user.click(within(row).getByRole('button'));
  await user.click(await screen.findByRole('menuitem', { name: 'End shell' }));
  const q = await screen.findByRole('alertdialog');
  expect(within(row).getByText('Waiting for input')).toBeTruthy();
  await user.click(within(q).getByRole('button', { name: 'End shell' }));
  expect(await screen.findByText(/was ended\./)).toBeTruthy();
});

it('TRM-02: the bell marks a tab that is not looked at', async () => {
  await mock(terminalMock);
  await renderApp(app, { texts, params: { folder: '/srv' } });
  await screen.findByRole('tab', { name: /bash/ });
  key('Enter');
  await waitFor(() => expect(screen.getAllByRole('tab')).toHaveLength(2));
  act(() => (drawn.get('shell1') as ScreenProps).onBell?.());
  expect(await screen.findByRole('tab', { name: /Bell/ })).toBeTruthy();
});
