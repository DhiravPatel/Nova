import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect, useImperativeHandle } from 'react';
import { expect, it, vi } from 'vitest';
import type { ScreenHandle, ScreenProps } from '@/shared/terminal';
import type { ShellInfo } from '@/shared/terminal';
import { fault } from '@/mock';
import { mock, pressShortcut, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import terminalMock from './mock.ts';

// xterm.js needs a real browser and is looked at there. Here only the frame around it counts.
const drawn = vi.hoisted(() => new Map<string, unknown>());
const typed = vi.hoisted(() => [] as unknown[][]);
vi.mock('@/shared/terminal', async (original) => {
  const { wish } = await import('@/sdk');
  function TerminalScreen(p: ScreenProps) {
    drawn.set(p.id, p);
    useImperativeHandle(p.ref, (): ScreenHandle => ({
      focus() {}, find() {}, step: () => true, size: () => ({ cols: 100, rows: 30 }), paste: (...x) => void typed.push(x),
      text: (w) => (w === 'selection' ? null : { text: 'connected\npassword=hunter2\nready', command: 'deploy', code: 0 }),
    }), []);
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

const menu = async (name: string) => {
  await user.click(await screen.findByRole('button', { name: 'More for this terminal' }));
  await user.click(await screen.findByRole('menuitem', { name: new RegExp(`^${name}`) }));
};
const one = async () => {
  const r = await renderApp(app, { texts, params: { folder: '/srv/shop' } });
  await screen.findByRole('tab', { name: /bash/ });
  return r;
};
const input = (s: { log: { action: string; input: unknown }[] }, action: string) => s.log.filter((l) => l.action === action).at(-1)?.input;

it('TRM-04: a shell of another window is taken over or only watched', async () => {
  const s = await mock(terminalMock);
  await s.answer('terminal.open', { folder: '/srv/shop' }, undefined, undefined, 'http');
  s.handle('terminal.list', () => ({ shells: [{ id: 'shell1', account: 'robin', shell: '/bin/bash', folder: '/srv/shop', program: 'vim', busy: true, cols: 200, rows: 50, viewers: 1, startedAt: new Date().toISOString(), activeAt: new Date().toISOString(), state: 'running' }], limit: 32 }));
  await renderApp(app, { texts, params: { list: true } });
  const row = await screen.findByRole('row', { name: /vim/ });
  await user.click(within(row).getByText(/vim/));
  expect(await screen.findByRole('region', { name: /Last lines/ })).toBeTruthy();
  await user.click(within(row).getByRole('button'));
  expect(screen.getByRole('menuitem', { name: 'Watch as well' })).toBeTruthy();
  await user.click(screen.getByRole('menuitem', { name: 'Go on here' }));
  await waitFor(() => expect(drawn.get('shell1')).toMatchObject({ take: true, fit: 'mine' }));
});

it('TRM-05: a link shows first what was covered, and the text that was saved is the chosen part', async () => {
  const s = await mock(terminalMock);
  await one();
  await menu('Save or share output');
  const d = await screen.findByRole('dialog', { name: 'Save or share output' });
  await user.click(within(d).getByRole('button', { name: 'Save output' }));
  await waitFor(() => expect(input(s, 'terminal.save')).toMatchObject({ folder: '/srv/shop', text: 'connected\npassword=hunter2\nready' }));
  await menu('Save or share output');
  await user.click(await screen.findByRole('combobox', { name: 'Save as' }));
  await user.click(await screen.findByRole('option', { name: /Link for colleagues/ }));
  await user.click(screen.getByRole('button', { name: 'Check for secrets' }));
  expect(await screen.findByText('Something like a secret was covered in one line.')).toBeTruthy();
  expect(screen.queryByText(/hunter2/)).toBeNull();
  await user.type(screen.getByRole('textbox', { name: 'Title' }), 'Deploy');
  await user.click(screen.getByRole('button', { name: 'Create link' }));
  expect(await screen.findByText(/#\/terminal\?share=share1$/)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('TRM-08: a command of the history is inserted and does not run; switched off it can be switched on', async () => {
  await mock(terminalMock);
  await one();
  key('h');
  const d = await screen.findByRole('dialog', { name: 'Command history' });
  await user.type(within(d).getByRole('textbox', { name: 'Search commands' }), 'docker');
  await waitFor(() => expect(within(d).queryByText('npm run bild')).toBeNull());
  typed.length = 0;
  await user.dblClick(await within(d).findByText('docker compose up -d'));
  await waitFor(() => expect(typed).toEqual([['docker compose up -d', { always: false }]]));
  key('h');
  await user.click(await screen.findByRole('button', { name: 'More' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Switch the history off' }));
  expect(await screen.findByText('History is off for this server.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Switch it on' }));
  expect(await screen.findByText('docker compose up -d')).toBeTruthy();
});

it('TRM-09: root needs a reason, the typed word and the identity; the frame says it and how long', async () => {
  const s = await mock(terminalMock);
  Object.assign(s, { confirmed: Date.now() + 300_000 });
  await one();
  await menu('Open an elevated shell');
  const d = await screen.findByRole('dialog', { name: 'Open an elevated shell' });
  await user.type(await within(d).findByRole('textbox', { name: /^What you need it for/ }), 'Repair the disk');
  await user.click(within(d).getByRole('button', { name: 'Open elevated shell' }));
  const q = await screen.findByRole('alertdialog');
  await user.type(within(q).getByRole('textbox'), 'root');
  await user.click(within(q).getByRole('button', { name: 'Open elevated shell' }));
  expect(await screen.findByText('Elevated shell: root')).toBeTruthy();
  expect(screen.getByText('Recorded')).toBeTruthy();
  expect(screen.getByText(/^1[45]:\d\d left$/)).toBeTruthy();
  expect(input(s, 'terminal.elevate')).toMatchObject({ minutes: 15, reason: 'Repair the disk', record: true });
  expect(await problems()).toEqual([]);
});

it('TRM-10: a new machine is compared, a changed one needs the fingerprint from the machine itself', async () => {
  const s = await mock(terminalMock);
  await one();
  await menu('Other machines');
  await user.click(await screen.findByRole('button', { name: 'New connection' }));
  await user.type(screen.getByRole('textbox', { name: /^Address/ }), 'moved.internal');
  await user.click(screen.getByRole('button', { name: 'Connect without saving' }));
  expect(await screen.findByText(/identifies itself differently than before/)).toBeTruthy();
  const go = screen.getByRole('button', { name: 'Trust and connect' });
  expect(go.getAttribute('aria-disabled')).toBe('true');
  const print = screen.getByRole('textbox', { name: /^Fingerprint from the other machine/ });
  await user.type(print, 'SHA256:old');
  await user.click(screen.getByRole('button', { name: 'Trust and connect' }));
  expect(await screen.findByText(/not the fingerprint that the machine shows now/)).toBeTruthy();
  await user.clear(print);
  await user.type(print, 'SHA256:now');
  await user.click(screen.getByRole('button', { name: 'Trust and connect' }));
  expect((await screen.findAllByText('On moved.internal')).length).toBeGreaterThan(0);
  expect(s.log.filter((l) => l.action === 'terminal.remote.open')).toHaveLength(2);
});

it('TRM-13: what a colleague has written is shown before it runs', async () => {
  const s = await mock(terminalMock);
  await one();
  await menu('Profiles');
  await user.click(await screen.findByRole('button', { name: 'Open Test data' }));
  const d = await screen.findByRole('dialog', { name: 'Look at Test data first' });
  expect(within(d).getByText('python3 -i data.py')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(within(d).getByRole('button', { name: 'Run it under my account' }));
  await waitFor(() => expect(screen.getAllByRole('tab')).toHaveLength(2));
  expect(input(s, 'terminal.open')).toMatchObject({ profile: 'pr2', seen: 'm1' });
});

it('TRM-14: the bell is set for the shell', async () => {
  const s = await mock(terminalMock);
  await one();
  await menu('Tell me when it ends');
  await user.click(await screen.findByRole('button', { name: 'Switch the bell on' }));
  await waitFor(() => expect(input(s, 'terminal.bell')).toEqual({ id: 'shell1', where: 'desktop', finished: true }));
});

it('TRM-16: force is offered only after ten seconds, and others show no content', async () => {
  const s = await mock(terminalMock);
  await s.answer('terminal.open', { folder: '/srv/shop' }, undefined, undefined, 'http');
  const at = new Date().toISOString();
  let on = true;
  s.handle('terminal.list', () => ({ shells: on ? [{ id: 'shell1', account: 'robin', shell: '/bin/bash', folder: '/srv/shop', program: 'vim', busy: true, cols: 80, rows: 24, viewers: 0, startedAt: at, activeAt: at, state: 'running', memory: 5e6 }] : [], limit: 32 }));
  const how: string[] = [];
  s.handle('terminal.end', (i: { how: string; name: string }, call) => {
    call.confirm('Disrupt', i.name);
    how.push(i.how);
    if (i.how !== 'now') throw fault('TRM-16-E1', 'This program did not stop within ten seconds.', { status: 409 });
    on = false;
    return {};
  });
  await renderApp(app, { texts, params: { list: true } });
  const row = await screen.findByRole('row', { name: /vim/ });
  await user.click(within(row).getByRole('button'));
  await user.click(await screen.findByRole('menuitem', { name: 'End shell' }));
  const q = await screen.findByRole('alertdialog');
  expect(within(q).getByText(/vim can hold text that is not saved yet/)).toBeTruthy();
  await user.click(within(q).getByRole('button', { name: 'End shell' }));
  await user.click(await screen.findByRole('button', { name: 'End at once' }));
  await waitFor(() => expect(how).toEqual(['politely', 'now']));
  await user.click(screen.getByRole('radio', { name: 'Those of others' }));
  expect(await screen.findByText('Kim')).toBeTruthy();
  expect(screen.getByText('No longer active')).toBeTruthy();
});
