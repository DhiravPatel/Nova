import { defineMock, fault } from '@/mock';
import type { Access, Invitation, Leaving, Offer, Permission, Person, Role, RoleInfo, Scope, Wanted } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const DAY = 1440;
const picture = Array.from({ length: 29 }, (_, y) => Array.from({ length: 29 }, (_, x) => ((x * 7 + y * 13 + x * y) % 3 ? '0' : '1')).join(''));
const has = (x: Permission, ...names: string[]) => names.includes(x.name);

const all: Permission[] = [
  { name: 'server.ownership', allows: 'Hand over the ownership of the server.', risky: true },
  { name: 'people.manage', allows: 'Invite people and change their rights.', risky: true },
  { name: 'server.settings', allows: 'Change the settings of the server.', risky: true },
  { name: 'access.elevate', allows: 'Raise rights for a short time.', risky: true },
  { name: 'terminal.use', allows: 'Use a terminal.', risky: true },
  { name: 'projects.read', allows: 'See projects.', risky: false },
  { name: 'projects.run', allows: 'Start and stop projects.', risky: false },
  { name: 'files.read', allows: 'Read files.', risky: false },
  { name: 'files.write', allows: 'Change files.', risky: false },
  { name: 'databases.read', allows: 'See databases.', risky: false },
  { name: 'databases.write', allows: 'Change rows in databases.', risky: true },
  { name: 'containers.logs', allows: 'Read the logs of containers.', risky: false },
];
const rights: Record<Role, Permission[]> = {
  Owner: all, Administrator: all.filter((x) => !has(x, 'server.ownership')), Developer: all.filter((x) => !has(x, 'server.ownership', 'people.manage', 'server.settings', 'databases.write')),
  Operator: all.filter((x) => has(x, 'projects.read', 'projects.run', 'files.read', 'databases.read', 'containers.logs')),
  Viewer: all.filter((x) => has(x, 'projects.read', 'databases.read', 'containers.logs')), Guest: all.filter((x) => has(x, 'projects.read')),
};
const shop: Scope = { kind: 'project', id: 'shop', name: 'shop' };
const right = (id: string, role: Role, scope: Scope, more: Partial<Access> = {}): Access => ({ id, role, scope, except: [], since: ago(40 * DAY), remind: 'offer', by: 'Robin Example', ...more });

export default defineMock(({ handle, emit, server }) => {
  const person = (id: string, name: string, more: Partial<Person>): Person => ({
    id, name, login: name.split(' ')[0]!.toLowerCase(), state: 'active', account: '', roles: [], fullControl: [], strong: true, seenAt: ago(60), access: [], self: false, may: true, onlyOwner: false, ...more,
  });
  let people: Person[] = [
    person('p1', 'Robin Example', { account: 'robin', fullControl: ['sudo'], seenAt: ago(0), self: true, may: false, onlyOwner: true, access: [right('a1', 'Owner', { kind: 'everything' }, { by: 'NOVA' })] }),
    person('p2', 'Sam Example', { strong: false, seenAt: '', access: [right('a2', 'Developer', shop)] }),
    person('p3', 'Kim Example', { account: 'kim', fullControl: ['group:docker'], access: [right('a3', 'Viewer', { kind: 'everything' }, { until: ago(-5 * DAY), review: 'no-projects' }), { ...right('a4', 'Viewer', shop), role: undefined, permission: 'databases.write', until: ago(-300), reason: 'Repair the order of yesterday' }] }),
  ];
  const past: Record<string, Access[]> = { p2: [right('h1', 'Operator', shop, { since: ago(90 * DAY), endedAt: ago(40 * DAY), endedBy: 'Robin Example', endedWhy: 'replaced' })] };
  const sync = (p: Person) => {
    p.roles = [...new Set(p.access.flatMap((a) => a.role ?? []))];
    const ends = p.access.map((a) => a.until);
    p.endsAt = ends.length && ends.every(Boolean) ? (ends as string[]).toSorted().at(-1) : undefined;
  };
  people.forEach(sync);
  const find = (id: string) => server.need(people.find((p) => p.id === id));
  const changed = (p: Person, change: string) => {
    sync(p);
    emit('person.role-changed', { kind: 'person', id: p.id, name: p.name }, { person: p.id, change });
  };
  let count = 10;
  const next = (s: string) => `${s}${++count}`;

  handle('prm.people.list', () => structuredClone(people));
  handle('prm.person.get', ({ person: id }) => structuredClone({ person: id ? find(id) : people.find((p) => p.self), history: past[id ?? 'p1'] ?? [], sessions: id && id !== 'p1' ? 0 : 1 }));
  handle('prm.roles.list', (): RoleInfo[] => (Object.keys(rights) as Role[]).map((name) => ({
    name, people: people.filter((p) => p.roles.includes(name)).length, permissions: rights[name], whole: name === 'Owner' || name === 'Administrator', needsEnd: name === 'Guest', mayGive: name !== 'Owner', ...(name === 'Owner' && { why: 'owner' as const }),
  })));
  const things: { scope: Scope; includes: { kind: string; count: number }[]; projectName?: string }[] = [
    { scope: shop, includes: [{ kind: 'application', count: 2 }, { kind: 'database', count: 1 }, { kind: 'container', count: 2 }, { kind: 'secret', count: 3 }] }, { scope: { kind: 'project', id: 'blog', name: 'blog' }, includes: [] },
    { scope: { kind: 'environment', id: 'app1', env: 'production', name: 'shop-web' }, includes: [], projectName: 'shop' }, { scope: { kind: 'folder', id: '/srv/shop', name: '/srv/shop' }, includes: [] },
    { scope: { kind: 'container', id: 'c1', name: 'shop-web' }, includes: [], projectName: 'shop' }, { scope: { kind: 'database', id: 'd1', name: 'orders' }, includes: [], projectName: 'shop' },
    { scope: { kind: 'service', id: 'nginx.service', name: 'nginx' }, includes: [] },
  ];
  handle('prm.scopes.list', ({ kind, search = '' }) => things.filter((x) => x.scope.kind === kind && x.scope.name!.includes(search)));
  handle('prm.access.look', ({ person: id, role, scope, replaces }) => {
    const p = id ? find(id) : null;
    const kept = (p?.access ?? []).filter((a) => a.id !== replaces).flatMap((a) => (a.role ? rights[a.role] : []));
    const old = (p?.access ?? []).filter((a) => a.id === replaces).flatMap((a) => (a.role ? rights[a.role] : []));
    const now = rights[role as Role] ?? [];
    return { gains: now.filter((x) => !old.includes(x) && !kept.includes(x)), loses: old.filter((x) => !now.includes(x) && !kept.includes(x)), empty: scope.id === 'blog', outside: scope.id === 'shop' ? 'blog' : undefined, fullControl: !!p?.fullControl.length, terminal: now.some((x) => x.name === 'terminal.use') };
  });
  const gone = (p: Person, id: string, why: Access['endedWhy']) => {
    const a = server.need(p.access.find((x) => x.id === id));
    p.access = p.access.filter((x) => x !== a);
    (past[p.id] ??= []).unshift({ ...a, endedAt: ago(0), endedBy: 'Robin Example', endedWhy: why });
  };
  handle('prm.access.give', ({ person: id, name, role, scope, except = [], until, remind = 'offer', reason, replaces }, c) => {
    if (role === 'Guest' && scope.kind !== 'project') throw fault('PRM-GUEST-SCOPE', 'A guest sees one project.', { data: { field: 'scope' } });
    if (role === 'Owner') throw fault('PRM-OWNER-HANDOVER', 'Ownership is offered, not given.');
    c.confirm('Critical', name);
    c.fresh();
    const p = find(id);
    if (replaces) gone(p, replaces, 'replaced');
    const a = right(next('a'), role, scope, { except, until, remind, reason, since: ago(0) });
    p.access.push(a);
    changed(p, 'given');
    return a;
  });
  handle('prm.access.end', ({ person: id, name, access }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    gone(find(id), access, 'removed');
    changed(find(id), 'ended');
    return {};
  });
  handle('prm.access.scope', ({ person: id, access, scope, except = [] }) => {
    const a = server.need(find(id).access.find((x) => x.id === access));
    const before = { scope: a.scope, except: a.except };
    Object.assign(a, { scope, except });
    changed(find(id), 'scope');
    return { access: a, before };
  });
  handle('prm.access.until', ({ person: id, access, until, remind = 'offer' }) => {
    if (until && until < ago(0)) throw fault('PRM-06-E1', 'This date has already passed.', { data: { suggested: ago(-DAY) } });
    const a = server.need(find(id).access.find((x) => x.id === access));
    const before = { until: a.until, remind: a.remind };
    Object.assign(a, { until, remind });
    changed(find(id), 'until');
    return { access: a, before };
  });
  handle('prm.access.keep', ({ person: id, access }) => {
    server.need(find(id).access.find((x) => x.id === access)).review = undefined;
    return {};
  });
  handle('prm.account.groups', ({ person: id, name, groups }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    emit('person.account-linked', { kind: 'person', id, name });
    return { groups, fullControl: groups.includes('sudo') ? ['sudo'] : [] };
  });
  handle('prm.accounts.list', () => [
    { name: 'robin', fullName: 'Robin Example', home: '/home/robin', shell: '/bin/bash', fullControl: ['sudo'], usedBy: 'Robin Example', groups: ['sudo'] },
    { name: 'sam', fullName: '', home: '/home/sam', shell: '/bin/bash', fullControl: [], usedBy: people.find((p) => p.account === 'sam')?.name ?? '', groups: [] },
    { name: 'kim', fullName: 'Kim Example', home: '/home/kim', shell: '/bin/bash', fullControl: ['group:docker'], usedBy: 'Kim Example', groups: ['docker'] },
  ]);
  handle('prm.account.link', ({ person: id, name, account }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    if (account === 'robin' && id !== 'p1') throw fault('PRM-02-E3', 'Robin Example already uses this account.', { data: { field: 'account' } });
    const p = find(id);
    const previous = p.account;
    p.account = account;
    emit('person.account-linked', { kind: 'person', id, name });
    return { account, previous, fullControl: [] };
  });

  // Invitations
  let invitations: Invitation[] = [{ id: 'i1', name: 'Alex Example', by: 'Robin Example', role: 'Viewer', scope: shop, except: [], account: { how: 'none' }, createdAt: ago(5 * DAY), until: ago(2 * DAY), state: 'expired' }];
  const tokens = new Map([['demo-token', 'i0']]);
  invitations.push({ id: 'i0', name: 'Noor Example', by: 'Robin Example', role: 'Developer', scope: shop, except: [], account: { how: 'new', name: 'noor' }, createdAt: ago(60), until: ago(-2 * DAY), state: 'open' });
  const invited = (i: Invitation) => ({ kind: 'invitation', id: i.id, name: i.name });
  const token = (i: Invitation) => {
    for (const [k, v] of tokens) if (v === i.id) tokens.delete(k);
    const t = next('token-');
    tokens.set(t, i.id);
    return t;
  };
  handle('prm.invites.list', () => structuredClone({ invitations, tunnel: false, mail: false, standard: { role: 'Developer', hours: 72 } }));
  handle('prm.invite.make', ({ name, email, role, scope, except = [], accessUntil, account, hours }, c) => {
    if (account.how === 'new' && account.name === 'kim') throw fault('PRM-01-E2', 'An account with this name already exists on the server.', { data: { suggested: 'kim2' } });
    c.confirm('Critical', name);
    c.fresh();
    const old = email && invitations.find((i) => i.state === 'open' && i.email === email);
    const i: Invitation = { id: old ? old.id : next('i'), name, email, by: 'Robin Example', role, scope, except, accessUntil, account, createdAt: ago(0), until: ago(-60 * hours), state: 'open' };
    invitations = [i, ...invitations.filter((x) => x.id !== i.id)];
    emit('person.invited', invited(i), { role, scope, until: i.until });
    return { invitation: i, token: token(i), extended: !!old, tunnel: false };
  });
  handle('prm.invite.again', ({ id, name, hours = 72 }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    const i = server.need(invitations.find((x) => x.id === id));
    Object.assign(i, { state: 'open', until: ago(-60 * hours), openedAt: undefined });
    emit('person.invited', invited(i));
    return { invitation: i, token: token(i), extended: true, tunnel: false };
  });
  handle('prm.invite.withdraw', ({ id }) => {
    const i = server.need(invitations.find((x) => x.id === id));
    i.state = 'withdrawn';
    emit('person.invited', invited(i));
    return i;
  });
  const opened = (t: string) => {
    const i = invitations.find((x) => x.id === tokens.get(t) && x.state === 'open');
    if (!i) throw fault('PRM-01-E1', 'This invitation has expired. Ask for a new one.', { status: 410 });
    return i;
  };
  handle('prm.invite.open', ({ token: t }) => {
    const i = opened(t);
    i.openedAt ??= ago(0);
    return { by: i.by, serverName: server.hello.serverName, name: i.name, login: i.name.split(' ')[0]!.toLowerCase(), role: i.role, scope: i.scope, permissions: rights[i.role].map(({ name, allows }) => ({ name, allows })), accessUntil: i.accessUntil, until: i.until, account: i.account, passkeys: false, shortest: 12 };
  });
  handle('prm.invite.app', ({ token: t, login }) => {
    opened(t);
    if (login === 'robin') throw fault('PRM-LOGIN-TAKEN', 'Somebody else already uses this user name.');
    return { id: 'x1', secret: 'JBSW Y3DP EHPK 3PXP', uri: 'otpauth://totp/x', picture, expiresAt: ago(-10) };
  });
  handle('prm.invite.accept', ({ token: t, name, login, appCode }) => {
    const i = opened(t);
    if (String(appCode).replace(/\s/g, '') !== '123456') throw fault('IAM-03-E1', 'That code does not match.');
    i.state = 'accepted';
    const p = person(next('p'), name, { login, account: i.account.name ?? '', access: [right(next('a'), i.role, i.scope)] });
    sync(p);
    people.push(p);
    server.me = { ...server.me, person: { id: p.id, name, account: p.account, fullControl: false } };
    server.hello = { ...server.hello, signedIn: true };
    return { recoveryCodes: Array.from({ length: 10 }, (_, n) => `AB${n}C-DEFG-HJK${n}`), account: p.account, password: true };
  });
  handle('prm.invite.decline', ({ token: t }) => {
    opened(t).state = 'declined';
    return {};
  });

  // Requests
  const wanted = (id: string, more: Partial<Wanted>): Wanted => ({
    id, person: { id: 'p2', name: 'Sam Example' }, permission: 'databases.write', allows: 'Change rows in databases.', object: { kind: 'database', id: 'd1', name: 'orders', project: 'shop', projectName: 'shop' }, covers: { kind: 'database', id: 'd1', name: 'orders' },
    hours: 24, reason: 'An order has the wrong address.', at: ago(12), state: 'open', mine: false, mayAnswer: true, strong: false, wider: ['Administrator'], ...more,
  });
  let requests: Wanted[] = [
    wanted('r1', {}), wanted('r2', { permission: 'people.manage', allows: 'Invite people and change their rights.', object: { kind: '' }, covers: { kind: 'everything' }, strong: true, hours: 168, reason: 'I help with the new colleagues this week.', at: ago(30) }),
    wanted('r3', { person: { id: 'p3', name: 'Kim Example' }, state: 'declined', answeredBy: 'Robin Example', answeredAt: ago(2000), note: 'Please use the test server.', at: ago(2100), mayAnswer: false }),
  ];
  const named = (r: Wanted) => ({ kind: 'request', id: r.id, name: r.allows });
  handle('prm.requests.list', () => structuredClone({ requests, approvers: 1 }));
  handle('prm.request.make', ({ permission, object, hours, reason, action, back }) => {
    if (requests.some((r) => r.mine && r.state === 'open' && r.permission === permission)) throw fault('PRM-07-E2', 'You already asked for this. It is waiting for an answer.', { data: { request: 'r' } });
    const r = wanted(next('r'), { person: { id: 'p1', name: 'Robin Example' }, permission, allows: all.find((x) => x.name === permission)?.allows ?? permission, object: object ?? { kind: '' }, covers: { kind: 'everything' }, hours, reason, action, back, at: ago(0), mine: true, mayAnswer: false, wider: [] });
    requests = [r, ...requests];
    emit('access.requested', named(r));
    return r;
  });
  const mine = (id: string) => server.need(requests.find((r) => r.id === id));
  handle('prm.request.remind', ({ id }) => mine(id));
  handle('prm.request.withdraw', ({ id }) => {
    mine(id).state = 'withdrawn';
    emit('access.answered', named(mine(id)));
    return mine(id);
  });
  const answer = (id: string, state: Wanted['state'], hours?: number, note?: string) => {
    const r = mine(id);
    Object.assign(r, { state, note, answeredBy: 'Robin Example', answeredAt: ago(0), until: state === 'granted' && hours ? ago(-60 * hours) : undefined });
    emit('access.answered', named(r), { decision: state, by: 'Robin Example' });
    return r;
  };
  handle('prm.request.answer', ({ id, decision, hours, note }) => {
    if (decision === 'grant' && mine(id).strong) throw fault('NOT-ALLOWED', 'This right needs a confirmation.');
    return answer(id, decision === 'grant' ? 'granted' : 'declined', hours, note);
  });
  handle('prm.request.grant', ({ id, name, hours, note }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    return answer(id, 'granted', hours, note);
  });

  // Raised rights
  handle('prm.raise.get', () => ({ entitled: true, strong: true, longest: 60, reasonNeeded: server.me.server.production, raised: server.me.raised }));
  handle('prm.raise.start', ({ minutes, reason }, c) => {
    c.confirm('Critical', 'administrator rights');
    c.fresh();
    server.me.raised = { id: next('x'), since: ago(0), until: ago(-minutes), reason };
    emit('access.elevated', { kind: 'person', id: 'p1', name: 'Robin Example' }, { person: 'p1', minutes, reason });
    return server.me.raised;
  });
  handle('prm.raise.end', () => {
    server.me.raised = undefined;
    emit('grant.expired', { kind: 'person', id: 'p1', name: 'Robin Example' });
    return {};
  });

  // Leaving
  handle('prm.leave.look', ({ person: id }): Leaving => {
    const p = find(id);
    return id === 'p2'
      ? { sessions: 0, access: p.access.length, projects: [], apps: [], plans: [], schedules: [], secrets: [], programs: [], account: '', fullControl: [], others: [] }
      : { sessions: 2, access: p.access.length, projects: [{ id: 'blog', name: 'blog', account: 'kim' }], apps: [], plans: [{ id: 'n1', name: 'nightly' }], schedules: [{ id: 'r1', name: 'Weekly report' }], secrets: [{ id: 's1', name: 'STRIPE_KEY', project: 'blog' }], programs: [{ id: '812', start: '1', name: 'node server.js', project: 'blog' }], account: p.account, fullControl: p.fullControl, others: [] };
  });
  handle('prm.person.suspend', ({ person: id, name, programs }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    const p = find(id);
    p.state = 'suspended';
    changed(p, 'suspended');
    const some = id === 'p3';
    return { ended: some ? 2 : 0, locked: !!p.account, stopped: some && programs === 'stop' ? 1 : 0, left: some && programs !== 'stop' ? [{ name: 'node server.js' }] : [] };
  });
  handle('prm.person.back', ({ person: id, name }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    find(id).state = 'active';
    changed(find(id), 'back');
    return find(id);
  });
  handle('prm.person.remove', ({ person: id, name, to, programs }, c) => {
    if (id === 'p3' && !to) throw fault('PRM-09-E1', 'One project and one plan belong to this person.');
    c.confirm('Critical', name);
    c.fresh();
    const some = id === 'p3';
    people = people.filter((p) => p.id !== id);
    emit('person.removed', { kind: 'person', id, name }, { person: id });
    return { handedOver: some ? [{ kind: 'project', name: 'blog' }, { kind: 'plan', name: 'nightly' }] : [], ended: some ? 2 : 0, locked: some, stopped: programs === 'stop' ? 1 : 0, left: [], secrets: some ? 1 : 0 };
  });

  handle('prm.why', ({ person: id = 'p1', permission, object, path }) => {
    const p = find(id);
    const a = p.access.find((x) => (x.role ? rights[x.role].some((r) => r.name === permission) : x.permission === permission));
    const outside = !!a && a.scope.kind !== 'everything' && object?.id !== a.scope.id;
    return {
      allowed: !!a && !outside, rule: !a ? 'no-grant' : outside ? (object ? 'outside' : 'whole') : 'grant', permission, allows: all.find((x) => x.name === permission)?.allows ?? permission, access: a, place: object ? { ...object, name: object.name ?? object.id } : undefined,
      person: { id: p.id, name: p.name }, fullControl: !!p.fullControl.length, terminal: false, givers: ['Robin Example'],
      linux: path ? { path, owner: 'root', group: 'root', mode: '0640', needs: 'read', ok: false } : undefined,
    };
  });

  // Ownership
  let offers: Offer[] = [];
  let owners = [{ id: 'p1', name: 'Robin Example' }];
  handle('prm.ownership.get', () => structuredClone({ owners, offers, notIncluded: ['cloud', 'domain', 'code', 'backup-key', 'ssh'] }));
  handle('prm.ownership.offer', ({ person: id, name, how, role }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    if (!find(id).strong) throw fault('PRM-13-E2', 'This person needs a passkey or an authenticator app first.');
    const o: Offer = { id: next('o'), from: owners[0]!, to: { id, name }, how, role, at: ago(0), until: ago(-72 * 60), state: 'open', toMe: false, fromMe: true };
    offers = [o, ...offers];
    return o;
  });
  const settle = (id: string, state: Offer['state']) => {
    const o = server.need(offers.find((x) => x.id === id));
    o.state = state;
    emit('server.ownership-changed', { kind: 'ownership', id: o.id, name: server.hello.serverName });
    return o;
  };
  handle('prm.ownership.accept', ({ id, server: name }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    const o = settle(id, 'accepted');
    owners = o.how === 'add' ? [...owners, o.to] : [o.to];
    return o;
  });
  handle('prm.ownership.decline', ({ id }) => settle(id, 'declined'));
  handle('prm.ownership.withdraw', ({ id }) => settle(id, 'withdrawn'));
});
