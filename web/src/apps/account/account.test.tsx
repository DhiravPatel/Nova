import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import { suggestion } from './dialogs.tsx';
import app from './index.ts';
import accountMock from './mock.ts';

const user = userEvent.setup();
const identity = async () => {
  await user.type(await screen.findByLabelText('Code from your authenticator app'), '123 456');
  await user.click(screen.getByRole('button', { name: 'Confirm with code' }));
};

it.each(['methods', 'sessions', 'devices', 'lock', 'tokens', 'rules', 'blocks', 'emergency'])('%s has no problems for aids', async (tab) => {
  await mock(accountMock);
  await renderApp(app, { texts, params: { tab } });
  await screen.findAllByRole('tab');
  await screen.findAllByText({ methods: 'Work laptop', sessions: /Firefox on Linux/, tokens: 'Build system', blocks: /203\.0\.113/, devices: 'Chrome, Windows', lock: 'Lock after', rules: 'Through the SSH tunnel', emergency: 'What this does not stop' }[tab]!);
  expect(await problems()).toEqual([]);
});

it('IAM-04: shows new codes and takes one back', async () => {
  const server = await mock(accountMock);
  await renderApp(app, { texts });
  await user.click(await screen.findByRole('button', { name: 'Create new codes' }));
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Create new codes' }));
  await identity();
  expect(within(await screen.findByRole('list', { name: 'Recovery codes' })).getAllByRole('listitem')).toHaveLength(10);
  expect(screen.getByText(/the only two ways back in/)).toBeTruthy(); // IAM-04-T04
  await user.type(screen.getByLabelText('Type one of the new codes'), 'wrong');
  await user.click(screen.getByRole('button', { name: 'Finish' }));
  expect(await screen.findByText('That is not one of the new codes. Check the list again.')).toBeTruthy();
  expect(screen.getByText('AB3C-DEFG-HJK3')).toBeTruthy();
  await user.clear(screen.getByLabelText('Type one of the new codes'));
  await user.type(screen.getByLabelText('Type one of the new codes'), 'AB3C-DEFG-HJK3');
  await user.click(screen.getByRole('button', { name: 'Finish' }));
  expect(await screen.findByText(/10 codes are left/)).toBeTruthy();
  expect(server.log.filter((l) => l.action.startsWith('iam.')).every((l) => l.via === 'http')).toBe(true);
});

it('IAM-03: keeps the key after a wrong code and names the clock', async () => {
  await mock(accountMock);
  await renderApp(app, { texts, params: { open: 'app' } });
  await user.click(await screen.findByRole('button', { name: 'Show the key' }));
  await identity();
  expect(await screen.findByRole('img', { name: /Picture with the key/ })).toBeTruthy();
  await user.type(screen.getByLabelText('First code'), '000000');
  await user.click(screen.getByRole('button', { name: 'Switch on' }));
  expect(await screen.findByText(/about 2 minutes slow/)).toBeTruthy();
  expect(screen.getByText(/JBSW Y3DP/)).toBeTruthy();
});

it('IAM-06: ends one session after a question', async () => {
  await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'sessions' } });
  await user.click(await screen.findByRole('button', { name: 'Actions for Chrome on Android' }));
  await user.click(await screen.findByRole('menuitem', { name: 'End session' }));
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'End session' }));
  expect(await screen.findByText('1 session has ended.')).toBeTruthy();
});

it('hides blocks from others, and leads to the people', async () => {
  const server = await mock(accountMock);
  onlyPermissions(server, []);
  await renderApp(app, { texts, params: { tab: 'people' } });
  expect((await screen.findAllByRole('tab')).map((x) => x.textContent)).toEqual(['Sign-in methods', 'Sessions', 'Devices', 'Screen lock', 'Access tokens']);
});

it('IAM-11: suggests passwords that differ', () => {
  const list = new Set(Array.from({ length: 500 }, suggestion));
  expect(list.size).toBe(500);
  for (const s of list) expect(s).toMatch(/^([2-9a-z]{4}-){4}[2-9a-z]{4}$/);
});

it('IAM-12: a token starts empty, names the danger, and shows its secret once', async () => {
  const server = await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'tokens', open: 'token' } });
  const dialog = within(await screen.findByRole('dialog', { name: 'Create access token' }));
  await user.type(await dialog.findByLabelText(/^Name/), 'Build system');
  expect(dialog.getByText(/starts without any right/)).toBeTruthy();
  await user.type(dialog.getByRole('combobox', { name: /Where/ }), 'Project shop');
  await user.click(dialog.getByRole('button', { name: 'Add' }));
  expect(await dialog.findByText(/Whoever finds this token can/)).toBeTruthy();
  const submit = async () => {
    await user.click(dialog.getByRole('button', { name: 'Create token' }));
    const q = within(await screen.findByRole('alertdialog'));
    const typed = q.queryByRole('textbox');
    if (typed) await user.type(typed, server.log.at(-1)!.input ? (server.log.at(-1)!.input as { name: string }).name : '');
    await user.click(q.getByRole('button', { name: 'Create token' }));
  };
  await submit();
  await identity();
  expect(await dialog.findByText('You already have a token with this name.')).toBeTruthy(); // IAM-12-E2
  await user.click(dialog.getByRole('button', { name: 'Use “Build system 2”' }));
  await submit();
  expect(await screen.findByText(/^nova_/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.keyboard('{Escape}'); // IAM-12-E3
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Show it once more' }));
  await user.click(screen.getByRole('button', { name: 'I have copied it' }));
  expect(screen.queryByText(/^nova_/)).toBeNull();
  expect((await screen.findAllByText('Build system 2')).length).toBeGreaterThan(0);
  const sent = server.log.filter((l) => l.action === 'iam.tokens.create').at(-1)!.input as { rights: unknown[]; days: number };
  expect(sent.days).toBe(90);
  expect(sent.rights).toEqual([{ permission: 'apps.read', scope: { kind: 'project', id: 'shop', name: 'shop' } }, { permission: 'apps.deploy', scope: { kind: 'project', id: 'shop', name: 'shop' } }]);
});

it('IAM-12: a paused token says why and can be released', async () => {
  await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'tokens' } });
  await user.click(await screen.findByRole('button', { name: 'Actions for Night check' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Show details' }));
  expect(await screen.findByText(/kept sending too many requests/)).toBeTruthy();
  await user.keyboard('{Escape}');
  await user.click(await screen.findByRole('button', { name: 'Actions for Night check' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Release' }));
  await identity();
  expect(await screen.findByText('Night check works again.')).toBeTruthy();
});

it('IAM-15: one tap for a false alarm, and everything at once for a real one', async () => {
  const server = await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'devices' } });
  expect(await screen.findByText('You will not be told about new devices until you add a channel.')).toBeTruthy();
  await user.click(await screen.findByRole('button', { name: 'This was not me: Chrome, Windows' }));
  await identity();
  const steps = within(await screen.findByRole('dialog', { name: 'What to do next' }));
  expect(steps.getByText('Blocked: your password.')).toBeTruthy();
  expect(steps.getByText(/Set a new password/)).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(steps.getByRole('button', { name: 'Done' }));
  expect(await screen.findByText('That was not you')).toBeTruthy();
  expect(server.log.some((l) => l.action === 'iam.devices.other')).toBe(true);
});

it('IAM-07: chooses when the screen is locked', async () => {
  const server = await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'lock' } });
  await user.click(await screen.findByRole('checkbox', { name: 'Never lock this browser' }));
  expect(await screen.findByText('Everybody who can reach this device can work in your name.')).toBeTruthy();
  expect(server.log.find((l) => l.action === 'iam.lock.never')!.input).toEqual({ never: true });
  await user.click(screen.getByRole('button', { name: 'Make this a display' }));
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Make this a display' }));
  await waitFor(() => expect(server.log.some((l) => l.action === 'iam.display.start')).toBe(true));
});

it('IAM-08: shows recommended limits, explains a day, and warns before the own sign-out', async () => {
  const server = await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'rules' } });
  const tunnel = within(await screen.findByRole('group', { name: 'Through the SSH tunnel' }));
  expect(tunnel.getByText('Now 1 day. Recommended: 12 hours.')).toBeTruthy();
  expect(tunnel.getByText(/People stay signed in over night/)).toBeTruthy();
  const last = tunnel.getByLabelText(/^At the latest after/);
  await user.clear(last);
  await user.type(last, '91');
  await user.click(screen.getByRole('button', { name: 'Save limits' }));
  expect(await screen.findByText('Ninety days is the longest a session can last.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Use the recommended values' }));
  await user.click(screen.getByRole('button', { name: 'Save limits' }));
  expect(await screen.findByText('The new limits count from now on.')).toBeTruthy();
  expect(server.log.filter((l) => l.action === 'iam.limits.set').at(-1)!.input).toMatchObject({ tunnel: { idle: 720, absolute: 720 } });
});

it('IAM-17: signs everyone out, and releases one by one', async () => {
  const server = await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'emergency' } });
  await user.type(await screen.findByLabelText('Reason'), 'A laptop was stolen.');
  await user.click(screen.getByRole('button', { name: 'Sign everyone out' }));
  const q = within(await screen.findByRole('alertdialog'));
  expect(q.getByText(/This ends 3 sessions of 2 people/)).toBeTruthy();
  await user.type(q.getByRole('textbox'), 'everyone');
  await user.click(q.getByRole('button', { name: 'Sign everyone out' }));
  await identity();
  expect(await screen.findByText('Robin Example signed everyone out.')).toBeTruthy();
  expect(screen.getByText('One integration stopped because its token is paused.')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(screen.getByRole('button', { name: 'Actions for shop, live' }));
  await user.click(await screen.findByRole('menuitem', { name: 'Release' }));
  await waitFor(() => expect(screen.queryByText('shop, live')).toBeNull());
  await user.click(screen.getByRole('button', { name: 'End the emergency' }));
  await waitFor(() => expect(screen.queryByText('Robin Example signed everyone out.')).toBeNull());
  expect(server.log.find((l) => l.action === 'iam.emergency.start')!.input).toMatchObject({ reason: 'A laptop was stolen.', keep: 'session', tokens: 'pause' });
});

it('IAM-16: shows the progress of a move and creates links', async () => {
  const server = await mock(accountMock);
  server.handle('iam.move.get', () => ({ move: { id: 'm1', host: 'nova.example.com', origin: 'https://nova.example.com', passkeys: true, ask: 'next', by: 'Robin', at: new Date().toISOString(), missing: 1,
    people: [{ id: 'p1', name: 'Robin Example', state: 'ready' }, { id: 'p2', name: 'Noor Example', state: 'waiting' }], late: { code: 'IAM-16-E1', message: 'One person has not registered on the new address yet.' } } }));
  await renderApp(app, { texts });
  expect(await screen.findByText('One person has not registered on the new address yet.')).toBeTruthy();
  await user.click(screen.getByRole('button', { name: 'Create a link for Noor Example' }));
  await identity();
  expect(within(await screen.findByRole('dialog', { name: 'Link for Noor Example' })).getByText(/nova\.example\.com\/#\/move\//)).toBeTruthy();
  expect(await problems()).toEqual([]);
});

it('API-02: signs in the companion only after the person typed the code and looked', async () => {
  const server = await mock(accountMock);
  onlyPermissions(server, []); // everybody may, without the right to create tokens
  await renderApp(app, { texts, params: { tab: 'tokens', open: 'companion' } });
  const dialog = within(await screen.findByRole('dialog', { name: 'Sign in the command-line companion' }));
  await user.type(dialog.getByLabelText(/^Code/), 'bcdf ghj');
  await user.click(dialog.getByRole('button', { name: 'Look who is waiting' }));
  expect(await dialog.findByText('Nobody is waiting with this code.')).toBeTruthy();
  await user.type(dialog.getByLabelText(/^Code/), 'k');
  await user.click(dialog.getByRole('button', { name: 'Look who is waiting' }));
  expect(await dialog.findByText('198.51.100.7')).toBeTruthy();
  expect(await problems()).toEqual([]);
  await user.click(dialog.getByRole('radio', { name: /Only look/ }));
  await user.click(dialog.getByRole('button', { name: 'Allow' }));
  await identity();
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(server.log.filter((l) => l.action === 'iam.companion.allow').at(-1)!.input).toEqual({ code: 'BCDF-GHJK', may: 'look', days: 30 });
  expect((await screen.findAllByText('Companion on laptop')).length).toBeGreaterThan(0);
});

it('API-02: warns about another network, and refuses', async () => {
  const server = await mock(accountMock);
  await renderApp(app, { texts, params: { tab: 'tokens', open: 'companion' } });
  const dialog = within(await screen.findByRole('dialog', { name: 'Sign in the command-line companion' }));
  await user.type(dialog.getByLabelText(/^Code/), 'XWVT-ZZZZ{Enter}');
  expect(await dialog.findByText('It waits in another network.')).toBeTruthy();
  await user.click(dialog.getByRole('button', { name: 'Refuse' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  expect(server.log.some((l) => l.action === 'iam.companion.allow')).toBe(false);
});
