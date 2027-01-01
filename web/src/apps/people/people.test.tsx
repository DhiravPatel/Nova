import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { fault } from '@/mock';
import { mock, onlyPermissions, problems, renderApp } from '@/testing';
import texts from './en.json';
import app from './index.ts';
import peopleMock from './mock.ts';
import { places, spans } from './Requests.tsx';

const user = userEvent.setup();
type Server = Awaited<ReturnType<typeof mock>>;
const last = (s: Server, action: string) => s.log.filter((l) => l.action === action).at(-1);
const click = async (name: string | RegExp, role = 'button') => user.click(await screen.findByRole(role, { name }));
const choose = async (label: string, option: RegExp | string) => {
  await user.click(await screen.findByRole('combobox', { name: label }));
  await user.click(await screen.findByRole('option', { name: option }));
};
/** Critical: the typed name, then the identity. */
const confirm = async (name: string, verb: string, again = false) => {
  const d = within(await screen.findByRole('alertdialog'));
  await user.type(d.getByLabelText(`Type ${name} to confirm`), name);
  await user.click(d.getByRole('button', { name: verb }));
  // The proof of a moment ago still counts.
  if (again) return;
  await user.type(await screen.findByLabelText('Code from your authenticator app'), '123 456');
  await click('Confirm with code');
};
const open = async (params: Record<string, unknown> = {}, ...more: Parameters<typeof mock>) => {
  const server = await mock(peopleMock, ...more);
  return Object.assign(await renderApp(app, { texts, params }), { server });
};

it.each([
  [{}, 'Sam Example'], [{ view: 'invitations' }, 'Alex Example'], [{ tab: 'access' }, 'Robin Example'], [{ tab: 'requests' }, 'Requests of Sam Example'], [{ tab: 'roles' }, 'Operator'],
  [{ tab: 'ownership' }, 'Not included'], [{ person: 'p3' }, 'Kim Example'], [{ person: 'p3', leave: 'remove' }, /A hidden way in/], [{ invite: true }, 'What will change', 'Invite a person'],
] as [Record<string, unknown>, string | RegExp, string?][])('%o has no problems for aids', async (params, text, title) => {
  await open(params);
  if (title) await screen.findByLabelText('Name');
  else expect((await screen.findAllByText(text)).length).toBeGreaterThan(0);
  expect(await problems()).toEqual([]);
});

it('shows others only their own access, requests, roles and the owners', async () => {
  const server = await mock(peopleMock);
  onlyPermissions(server, []);
  await renderApp(app, { texts, params: { tab: 'people' } });
  expect((await screen.findAllByRole('tab')).map((x) => x.textContent?.replace(/\d.*/, ''))).toEqual(['My access', 'Requests', 'Roles', 'Ownership']);
  expect(screen.queryByRole('button', { name: 'Give access' })).toBeNull();
});

it('PRM-01: is honest about being alone, and about a search without a match', async () => {
  const r = await open({}, ({ handle, server }) => handle('prm.people.list', () => [{ id: 'p1', name: server.me.person.name, login: 'robin', state: 'active', account: '', roles: ['Owner'], fullControl: [], strong: true, seenAt: '', access: [], self: true, may: false, onlyOwner: true }]));
  expect(await screen.findByText('You are the only person here.')).toBeTruthy();
  r.unmount();
  await open({ search: 'zzz' });
  await user.click((await screen.findAllByRole('button', { name: 'Clear search' })).at(-1)!);
  expect(await screen.findByText('Sam Example')).toBeTruthy();
});

it('PRM-01: invites with little by default and shows the link once', async () => {
  const { server } = await open({ invite: true });
  await user.type(await screen.findByLabelText('Name'), 'Alex Example');
  expect(screen.getByRole('combobox', { name: 'Role' }).textContent).toContain('Developer');
  expect(screen.getByRole('radio', { name: 'Create a new one' }).getAttribute('data-state')).toBe('checked');
  expect(screen.getByRole('combobox', { name: 'Link is valid for' }).textContent).toContain('3 days');
  // Without a project nothing is sent.
  await click('Create invitation');
  expect(last(server, 'prm.invite.make')).toBeUndefined();
  await user.click(screen.getByRole('combobox', { name: 'Project' }));
  await user.click(await screen.findByRole('option', { name: /^shop/ }));
  expect(await screen.findByText('With it come 2 applications, 1 database, 2 containers, and 3 secrets.')).toBeTruthy();
  await click('Create invitation');
  await confirm('Alex Example', 'Create invitation');
  expect((await screen.findByRole('region', { name: 'Invitation link' })).textContent).toMatch(/#\/invite\/token-/);
  expect(last(server, 'prm.invite.make')?.input).toEqual({ name: 'Alex Example', role: 'Developer', scope: { kind: 'project', id: 'shop', name: 'shop' }, except: [], account: { how: 'new' }, hours: 72 });
});

it('PRM-01-E2: offers the nearest free name', async () => {
  await open({ invite: true });
  await user.type(await screen.findByLabelText('Name'), 'Alex');
  await user.click(screen.getByRole('combobox', { name: 'Project' }));
  await user.click(await screen.findByRole('option', { name: /^shop/ }));
  await user.type(screen.getByLabelText(/^Name of the account/), 'kim');
  await click('Create invitation');
  expect(await screen.findByText('An account with this name already exists on the server.')).toBeTruthy();
  await click('Use kim2');
  expect(screen.getByLabelText<HTMLInputElement>(/^Name of the account/).value).toBe('kim2');
});

it('PRM-01: sends a new link for an expired invitation and withdraws an open one', async () => {
  const { server } = await open({ view: 'invitations' });
  await click('Actions for Alex Example');
  await click('Create new link', 'menuitem');
  await confirm('Alex Example', 'Create new link');
  await screen.findByRole('region', { name: 'Invitation link' });
  expect(last(server, 'prm.invite.again')?.input).toEqual({ id: 'i1', name: 'Alex Example' });
  await user.click((await screen.findAllByRole('button', { name: 'Close' })).at(-1)!);
  await click('Actions for Alex Example');
  await click('Withdraw invitation', 'menuitem');
  await screen.findByText('The invitation for Alex Example is withdrawn.');
});

it('PRM-02: links a person to an account and names full control', async () => {
  const { server } = await open({ person: 'p2' });
  await click('Link to account');
  await choose('Account', /^robin/);
  expect(await screen.findByText('The account robin has full control of the server.')).toBeTruthy();
  await click('Link account');
  await confirm('Sam Example', 'Link account');
  expect(await screen.findByText('Robin Example already uses this account.')).toBeTruthy();
  await choose('Account', /^sam/);
  await click('Link account');
  await confirm('Sam Example', 'Link account', true);
  expect(await screen.findByText('Sam Example now works as sam.')).toBeTruthy();
  expect(last(server, 'prm.account.link')?.input).toEqual({ person: 'p2', name: 'Sam Example', account: 'sam' });
  await click('Change groups');
  await user.type(await screen.findByLabelText(/^Further groups/), 'www-data');
  await click('Save groups');
  await confirm('Sam Example', 'Save groups', true);
  await screen.findByText('The groups of sam are changed.');
  expect(last(server, 'prm.account.groups')?.input).toEqual({ person: 'p2', name: 'Sam Example', groups: ['www-data'] });
});

it('PRM-03: shows gains and losses, greys out what is above, and replaces the role', async () => {
  const { server } = await open({ person: 'p2' });
  await click('Change Developer for the project shop');
  await click('Change role', 'menuitem');
  await user.click(await screen.findByRole('combobox', { name: 'Role' }));
  const owner = await screen.findByRole('option', { name: /Owner/ });
  expect(owner.getAttribute('aria-disabled')).toBe('true');
  expect(within(owner).getByText(/given on the page Ownership/)).toBeTruthy();
  await user.click(screen.getByRole('option', { name: /Viewer/ }));
  const effect = within(await screen.findByRole('region', { name: 'What changes' }));
  await waitFor(() => expect(effect.getByText('Change files.')).toBeTruthy());
  await click('Give role');
  await confirm('Sam Example', 'Give role');
  expect(await screen.findByText('Sam Example now has the role Viewer.')).toBeTruthy();
  expect(last(server, 'prm.access.give')?.input).toMatchObject({ person: 'p2', role: 'Viewer', replaces: 'a2', scope: { kind: 'project', id: 'shop' } });
});

it('PRM-03: gives an earlier role back from the history', async () => {
  const { server } = await open({ person: 'p2' });
  await click('Give Operator for the project shop again');
  await click('Give role');
  await confirm('Sam Example', 'Give role');
  await screen.findByText('Sam Example now has the role Operator.');
  expect(last(server, 'prm.access.give')?.input).toMatchObject({ role: 'Operator', scope: { id: 'shop' } });
});

it('PRM-03-E1: keeps the last Owner', async () => {
  await open({ person: 'p1' }, ({ handle, server }) => {
    const p = { id: 'p1', name: 'Lee Example', login: 'lee', state: 'active', account: '', roles: ['Owner'], fullControl: [], strong: true, seenAt: '', self: false, may: true, onlyOwner: true, access: [{ id: 'a1', role: 'Owner', scope: { kind: 'everything' }, except: [], since: '2026-01-01T00:00:00Z', remind: 'offer', by: server.me.person.name }] };
    handle('prm.person.get', () => ({ person: p, history: [], sessions: 0 }));
  });
  expect((await screen.findByRole('button', { name: 'Remove' })).getAttribute('aria-disabled')).toBe('true');
});

it('PRM-05: changes the scope with an exception, and offers undo', async () => {
  const { server } = await open({ person: 'p2' });
  await click('Change Developer for the project shop');
  await click('Change what it covers', 'menuitem');
  await click('Leave something out');
  await user.click(await screen.findByRole('combobox', { name: /^Container/ }));
  await user.click(await screen.findByRole('option', { name: /shop-web/ }));
  await click('Leave out');
  await click('Save');
  await screen.findByText('Developer of Sam Example now covers the project shop.');
  expect(last(server, 'prm.access.scope')?.input).toMatchObject({ except: [{ kind: 'container', id: 'c1' }] });
  expect(await screen.findByText('Except: Container shop-web')).toBeTruthy();
  await click('Undo');
  await waitFor(() => expect(last(server, 'prm.access.scope')?.input).toMatchObject({ except: [], access: 'a2' }));
});

it('PRM-06: a guest always gets an end, a past day is refused before sending', async () => {
  const { server } = await open({ person: 'p2' });
  await click('Give access');
  await choose('Role', /^Guest/);
  await user.click(screen.getByRole('combobox', { name: 'Covers' }));
  expect(screen.getAllByRole('option').map((x) => x.textContent)).toEqual([expect.stringContaining('A project')]);
  await user.keyboard('{Escape}');
  expect(screen.getByRole('combobox', { name: 'Ends' }).textContent).toContain('After 7 days');
  await user.click(screen.getByRole('combobox', { name: 'Ends' }));
  expect(screen.queryByRole('option', { name: 'No end' })).toBeNull();
  await user.click(screen.getByRole('option', { name: 'On a certain day' }));
  const day = screen.getByLabelText('Last day');
  await user.clear(day);
  await user.type(day, '2020-01-01');
  await click('Give role');
  expect(await screen.findByText('This date has already passed.')).toBeTruthy();
  expect(last(server, 'prm.access.give')).toBeUndefined();
});

it('PRM-07: offers the shorter time first and never more than was asked', () => {
  expect(spans(24)).toEqual([1, 4, 24]);
  expect(spans(0)).toEqual([1, 4, 24, 72, 168, 720, 0]);
  const object = { kind: 'database', id: 'd1', project: 'shop', projectName: 'shop' };
  expect(places({ object, covers: { kind: 'database', id: 'd1' } }).map((x) => [x.value, !!x.more])).toEqual([['asked', false], ['project', true]]);
  // A right that cannot be held for one thing already covers the project.
  expect(places({ object, covers: { kind: 'project', id: 'shop' } }).map((x) => x.scope.kind)).toEqual(['project']);
});

it('PRM-07: approves a small request at once, a strong one with the name, and declines with a note', async () => {
  const { server } = await open({ tab: 'requests' });
  const sam = within(await screen.findByRole('region', { name: 'Sam Example' }));
  await user.click(sam.getAllByRole('button', { name: 'Approve' })[0]!);
  await choose('For how long', '4 hours');
  await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Approve' }));
  await screen.findByText('Sam Example has the right now.');
  expect(last(server, 'prm.request.answer')?.input).toEqual({ id: 'r1', decision: 'grant', hours: 4 });
  await user.click(await screen.findByRole('button', { name: 'Approve' }));
  await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Approve' }));
  await confirm('Sam Example', 'Approve');
  await waitFor(() => expect(last(server, 'prm.request.grant')?.confirm).toEqual({ object: 'Sam Example' }));
  expect(await screen.findByText('No request matches this filter.')).toBeTruthy();
  await click('Show all requests');
  expect(await screen.findByText('Note: Please use the test server.')).toBeTruthy();
});

it('PRM-07: more than was asked for needs the name of the person', async () => {
  const { server } = await open({ tab: 'requests' });
  await user.click((await screen.findAllByRole('button', { name: 'Approve' }))[0]!);
  await choose('Covers', /^Project shop/);
  await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Approve' }));
  await confirm('Sam Example', 'Approve');
  await waitFor(() => expect(last(server, 'prm.request.grant')?.input).toEqual({ id: 'r1', name: 'Sam Example', hours: 24, scope: { kind: 'project', id: 'shop', name: 'shop' } }));
  expect(last(server, 'prm.request.answer')).toBeUndefined();
});

it('PRM-05: shows rights that the update could not limit, until somebody keeps them', async () => {
  const r = await open();
  expect(await screen.findByText('The rights of 1 person need a look')).toBeTruthy();
  r.unmount();
  const { server } = await open({ person: 'p3' });
  expect(await screen.findByText(/NOVA found no project of Kim Example/)).toBeTruthy();
  await click('Keep it as it is');
  await waitFor(() => expect(screen.queryByText(/NOVA found no project/)).toBeNull());
  expect(last(server, 'prm.access.keep')?.input).toEqual({ person: 'p3', name: 'Kim Example', access: 'a3' });
});

it('PRM-05: names an exception for all other projects', async () => {
  await open({ person: 'p2' }, ({ handle }) => handle('prm.person.get', () => ({
    person: { id: 'p2', name: 'Sam Example', login: 'sam', state: 'active', account: '', roles: ['Viewer'], fullControl: [], strong: true, seenAt: '', self: false, may: true, onlyOwner: false, access: [{ id: 'a9', role: 'Viewer', scope: { kind: 'everything' }, except: [{ kind: 'project', id: '*' }], since: '2026-01-01T00:00:00Z', remind: 'offer', by: 'NOVA' }] }, history: [], sessions: 0,
  })));
  expect(await screen.findByText('Except: All projects')).toBeTruthy();
});

it('PRM-07: declines with a note', async () => {
  const { server } = await open({ tab: 'requests' });
  await user.click((await screen.findAllByRole('button', { name: 'Decline' }))[0]!);
  const d = within(await screen.findByRole('dialog'));
  await user.type(d.getByLabelText(/^Note/), 'Not today');
  await user.click(d.getByRole('button', { name: 'Decline' }));
  await waitFor(() => expect(last(server, 'prm.request.answer')?.input).toEqual({ id: 'r1', decision: 'decline', note: 'Not today' }));
});

it('PRM-09: suspends by default, shows what depends on the person and what still runs', async () => {
  const { server } = await open({ person: 'p3', leave: 'suspend' });
  expect((await screen.findByRole('radio', { name: 'Suspend' })).getAttribute('data-state')).toBe('checked');
  expect(screen.getByText('Files are never deleted here.')).toBeTruthy();
  expect(screen.getByText('node server.js in blog')).toBeTruthy();
  await click('Suspend Kim Example');
  await confirm('Kim Example', 'Suspend');
  expect(await screen.findByText('1 program is still running')).toBeTruthy();
  expect(last(server, 'prm.person.suspend')?.input).toEqual({ person: 'p3', name: 'Kim Example', programs: 'leave' });
  await click('Finish');
  await click('Let return');
  await confirm('Kim Example', 'Let return', true);
  await screen.findByText('Kim Example can sign in again.');
});

it('PRM-09-E1: removing needs somebody who takes over the work', async () => {
  const { server } = await open({ person: 'p3', leave: 'remove' });
  await click('Remove Kim Example');
  expect(last(server, 'prm.person.remove')).toBeUndefined();
  await choose('Hand the work over to', /Robin Example/);
  await click('Remove Kim Example');
  await confirm('Kim Example', 'Remove');
  expect(await screen.findByText('Handed over: blog and nightly.')).toBeTruthy();
  expect(screen.getByText('This person could read 1 secret.')).toBeTruthy();
});

it('PRM-10: names the rule that decided, and Linux', async () => {
  const { server } = await open({ person: 'p2' });
  await click('Check access');
  await user.type(await screen.findByRole('combobox', { name: 'Action' }), 'Change files');
  await user.click(await screen.findByRole('option', { name: /Change files/ }));
  await user.type(screen.getByLabelText(/^File or folder/), '/etc/hosts');
  await click('Check');
  const a = within(await screen.findByRole('region', { name: 'Answer' }));
  expect(await a.findByText('Refused')).toBeTruthy();
  expect(a.getByText('This concerns the whole server, and the role Developer of Sam Example covers only the project shop.')).toBeTruthy();
  expect(a.getByText('Linux would refuse it as well')).toBeTruthy();
  expect(a.getByText('This can be given by Robin Example.')).toBeTruthy();
  expect(last(server, 'prm.why')?.input).toEqual({ person: 'p2', permission: 'files.write', path: '/etc/hosts' });
});

it('PRM-13: offers ownership only to people with a strong sign-in, and shows both sides', async () => {
  const { server } = await open({ tab: 'ownership' });
  await click('Offer ownership');
  await user.click(await screen.findByRole('combobox', { name: 'New Owner' }));
  expect((await screen.findByRole('option', { name: /Sam Example/ })).getAttribute('aria-disabled')).toBe('true');
  await user.click(screen.getByRole('option', { name: /Kim Example/ }));
  await user.click(screen.getByRole('radio', { name: 'Replace me' }));
  expect(screen.getByRole('combobox', { name: 'My new role' }).textContent).toContain('Administrator');
  await click('Send offer');
  await confirm('Kim Example', 'Send offer');
  expect(await screen.findByText('Robin Example becomes Administrator.')).toBeTruthy();
  expect(last(server, 'prm.ownership.offer')?.input).toEqual({ person: 'p3', name: 'Kim Example', how: 'replace', role: 'Administrator' });
  await click('Withdraw offer');
  expect(await screen.findByText('The offer is withdrawn. Nothing has changed.')).toBeTruthy();
});

it('PRM-13: accepting needs the name of the server', async () => {
  const offer = { id: 'o1', from: { id: 'p9', name: 'Lee Example' }, to: { id: 'p1', name: 'Robin Example' }, how: 'add', at: '2026-01-01T00:00:00Z', until: '2026-01-04T00:00:00Z', state: 'open', toMe: true, fromMe: false };
  const { server } = await open({ tab: 'ownership' }, ({ handle }) => {
    handle('prm.ownership.get', () => ({ owners: [offer.from], offers: [offer], notIncluded: ['cloud', 'ssh'] }));
    handle('prm.ownership.accept', (_, c) => { c.confirm('Critical', 'web-1'); c.fresh(); return offer; });
  });
  expect(await screen.findByText('Lee Example stays Owner.')).toBeTruthy();
  expect(screen.getByText('Root access through SSH')).toBeTruthy();
  await click('Accept ownership');
  await confirm('web-1', 'Accept ownership');
  await screen.findByText('You are now Owner of web-1.');
  expect(last(server, 'prm.ownership.accept')).toMatchObject({ input: { id: 'o1', server: 'web-1' }, confirm: { object: 'web-1' } });
});

it('PRM-05: a right that ends while a page is open takes the page away', async () => {
  let may = true;
  const { server } = await open({ person: 'p2' }, ({ handle }) => {
    handle('prm.person.get', () => { if (!may) throw fault('NO-PERMISSION', 'You may not see this.', { status: 403, data: { permission: 'people.manage', action: 'prm.person.get' } }); return { person: { id: 'p2', name: 'Sam Example', login: 'sam', state: 'active', account: '', roles: [], fullControl: [], strong: true, seenAt: '', access: [], self: false, may: false, onlyOwner: false }, history: [], sessions: 0 }; });
  });
  expect(await screen.findByText('sam')).toBeTruthy();
  may = false;
  act(() => server.emit('person.role-changed', { kind: 'person', id: 'p1', name: 'Robin Example' }));
  expect(await screen.findByText('You may not see this.')).toBeTruthy();
  expect(screen.queryByText('sam')).toBeNull();
  // And from there it can be asked for.
  await click('Ask for access');
  await user.type(await screen.findByLabelText('Reason'), 'short');
  await click('Send request');
  expect(last(server, 'prm.request.make')).toBeUndefined();
  await user.type(screen.getByLabelText('Reason'), ' but now long enough');
  await click('Send request');
  await screen.findByText('Your request was sent.');
  expect(last(server, 'prm.request.make')?.input).toMatchObject({ permission: 'people.manage', action: 'prm.person.get', hours: 24, reason: 'short but now long enough' });
});
