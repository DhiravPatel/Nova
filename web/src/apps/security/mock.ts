import { defineMock, fault } from '@/mock';
import { center } from './center.fixture.ts';
import type { Blocks, Change, Choice, Consent, Door, DoorIn, Firewall, KeyIn, Keys, Outside, Past, Plan, Reach, Ssh } from './types.ts';

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const reach = (who: Reach['who'], from: string[] = []): Reach => ({ who, from, except: [], v4: who === 'everyone' ? 'open' : who === 'unknown' ? 'unknown' : 'closed', v6: who === 'everyone' ? 'open' : who === 'unknown' ? 'unknown' : 'closed' });
const door = (port: number, program: string, kind: string, cls: string, r: Reach, x: Partial<Door> = {}): Door => ({
  proto: 'tcp', port, program, unit: '', account: 'root', addresses: ['0.0.0.0'], listens: true, container: false, inside: false, reach: r, before: r, kind: { id: kind, class: cls }, danger: cls === 'database' && r.who === 'everyone', ...x,
});
const PRINT = (c: string) => `SHA256:${c.repeat(43)}`;
const private4 = /^(10\.|192\.168\.|127\.)/;

export default defineMock((api) => {
  const { handle, emit } = api;
  center(api);
  const wall: Firewall = {
    manager: 'ufw', name: 'ufw', usable: true, loaded: true, own: { basis: false, doors: [] }, rest: reach('everyone'), unread: 0, cut: false, ssh: [22], peers: ['203.0.113.9'], mine: '203.0.113.9',
    shared: [{ port: 3000, kind: 'node', audience: 'link', may: 'use', password: true, by: 'Robin', until: ago(-10800) }],
    doors: [
      door(22, 'sshd', 'ssh', 'remote', reach('everyone')), door(80, 'caddy', 'web-server', 'web', reach('everyone')), door(443, 'caddy', 'web-server', 'web', reach('everyone')),
      door(5432, 'postgres', 'postgres', 'database', reach('everyone'), { container: true }), door(9090, 'prometheus', 'prometheus', 'web', reach('private')),
      door(6379, 'redis-server', 'redis', 'database', reach('nobody'), { inside: true, addresses: ['127.0.0.1'] }),
    ],
  };
  let changes: Change[] = [];
  const past: Past[] = [];
  let undo = () => {};
  const begin = (kind: Change['kind'], back: () => void): Change => {
    const c: Change = { id: `c${changes.length + 1}`, kind, began: ago(0), until: ago(-120), left: 120, state: 'waiting', trouble: [] };
    if (changes.some((x) => x.state === 'waiting')) throw fault('SAFETY-BUSY', 'Another change is waiting for its confirmation.', { next: 'Confirm it or take it back first.' });
    changes = [c, ...changes];
    undo = back;
    return c;
  };
  handle('security.changes', () => ({ changes: changes.map((c) => ({ ...c, left: Math.max(0, Math.round((Date.parse(c.until) - Date.now()) / 1000)) })), minutes: 2 }));
  const settle = (state: Change['state']) => ({ id }: { id: string }) => {
    const c = changes.find((x) => x.id === id && x.state === 'waiting');
    if (!c) throw fault('NOT-FOUND', 'This does not exist any more.');
    if (state === 'returned') undo();
    Object.assign(c, { state, reason: state === 'returned' ? 'person' : undefined, settled: ago(0) });
    const p = past.find((x) => x.id === id);
    if (p) p.state = state;
    emit(c.kind === 'ssh' ? 'ssh.settings-changed' : 'firewall.changed', { kind: c.kind, id: c.kind, name: c.kind });
    return c;
  };
  handle('security.confirm', settle('confirmed'));
  handle('security.take-back', settle('returned'));

  let consent = { on: true, by: 'Robin', at: ago(86400) } as Consent;
  handle('security.consent.get', () => consent);
  handle('security.consent.withdraw', () => (consent = { on: false }));
  handle('security.firewall.get', () => structuredClone(wall));
  handle('security.history', ({ kind }) => (kind === 'firewall' ? past : []));
  const plan = (in_: DoorIn): Plan => {
    const d = wall.doors.find((x) => x.port === in_.port && x.proto === in_.proto);
    const was = d?.reach.who === 'everyone', will = in_.who === 'everyone';
    const shut = in_.port === 22 && !will && !in_.except && !in_.from.some((n) => n.startsWith('203.0.113.'));
    const k = [{ proto: in_.proto, port: in_.port }];
    return { lost: shut ? [{ address: '203.0.113.9', port: 22 }] : [], blocked: [], closes: was && !will ? k : [], opens: !was && will && d ? k : [], tool: !was && will ? 'ufw' : '', before: wall.own, after: wall.own };
  };
  handle('security.firewall.plan', plan);
  handle('security.firewall.set', (in_: DoorIn, call) => {
    call.confirm('Critical', `${in_.port}/${in_.proto}`);
    call.fresh();
    if (plan(in_).lost.length) throw fault('SEC-02-E1', 'You would lose your own SSH connection.', { next: 'An exception for the own address is added.' });
    const old = structuredClone(wall);
    const c = begin('firewall', () => Object.assign(wall, old));
    let d = wall.doors.find((x) => x.port === in_.port && x.proto === in_.proto);
    if (!d) wall.doors.push(d = door(in_.port, '', 'program', 'other', reach('nobody'), { listens: false, proto: in_.proto as 'tcp' }));
    const from = [...in_.from, ...(in_.except ? ['203.0.113.9/32'] : [])];
    const who = in_.who === 'others' ? d.before.who : in_.who;
    d.reach = reach(who, from);
    d.danger = d.kind.class === 'database' && who === 'everyone';
    d.wish = in_.who === 'others' ? undefined : { ...in_, who: in_.who, from, by: 'Robin', at: ago(0) };
    wall.own.doors = wall.doors.flatMap((x) => x.wish ?? []);
    past.unshift({ id: c.id, at: ago(0), name: 'Robin', reason: in_.reason, state: 'waiting', doors: [{ door: `${in_.port}/${in_.proto}`, who: in_.who, from }] });
    emit('firewall.changed', { kind: 'firewall', id: 'firewall', name: 'firewall' });
    return { id: c.id, until: c.until, left: 120, plan: plan(in_) };
  });
  const basisPlan = ({ on, open }: { on: boolean; open: { port: number; proto: string }[] }): Plan => ({
    lost: [], blocked: [], opens: [], tool: '', before: wall.own, after: wall.own,
    closes: on ? wall.doors.filter((d) => d.reach.who === 'everyone' && !open.some((o) => o.port === d.port)).map((d) => ({ proto: d.proto, port: d.port })) : [],
  });
  handle('security.firewall.basis-plan', basisPlan);
  handle('security.firewall.basis', (in_, call) => {
    call.confirm('Critical', 'firewall');
    call.fresh();
    const old = structuredClone(wall), p = basisPlan(in_);
    const c = begin('firewall', () => Object.assign(wall, old));
    wall.own.basis = in_.on;
    wall.rest = reach(in_.on ? 'private' : 'everyone');
    for (const d of wall.doors) if (p.closes.some((k) => k.port === d.port)) Object.assign(d, { reach: reach('private'), danger: false });
    past.unshift({ id: c.id, at: ago(0), name: 'Robin', reason: '', state: 'waiting', doors: [{ door: 'all others', who: in_.on ? 'private' : 'others', from: [] }] });
    emit('firewall.changed', { kind: 'firewall', id: 'firewall', name: 'firewall' });
    return { id: c.id, until: c.until, left: 120, plan: p };
  });
  handle('security.firewall.restore', (_, call) => { call.confirm('Critical', 'firewall'); call.fresh(); const c = begin('firewall', () => {}); return { id: c.id, until: c.until, left: 120, plan: basisPlan({ on: false, open: [] }) }; });

  const outside: Outside = { addresses: ['203.0.113.5', '2001:db8::5'] };
  handle('security.outside.get', () => structuredClone(outside));
  handle('security.outside.begin', ({ range, address }) => ({ command: `sh <<'NOVA'\n# ${address ?? outside.addresses.join(' ')}\necho "nova 0123456789abcdef end"\nNOVA`, addresses: outside.addresses, ports: range === 'all' ? 65535 : 42, until: ago(-7200) }));
  handle('security.outside.finish', ({ text }) => {
    if (!String(text).includes('end')) throw fault('INVALID', 'The last line is missing. Wait until the command has ended, and copy everything.', { data: { field: 'text' } });
    if (!String(text).includes('open')) throw fault('SEC-03-E1', 'The outside check could not run.', { next: 'Instructions for a check from the phone are shown.' });
    const f = (port: number, program: string, cls: string, verdict: string, expected: string, open = true) => ({ address: '203.0.113.5', port, open, program, kind: { id: program, class: cls }, expected, verdict });
    outside.result = { at: ago(0), range: 'usual', addresses: [{ address: '203.0.113.5', answered: true }, { address: '2001:db8::5', answered: false }],
      doors: [f(22, 'sshd', 'remote', 'fine', 'open'), f(5432, 'postgres', 'database', 'danger', 'open'), f(9090, 'prometheus', 'web', 'unexpected', 'closed'), f(443, 'caddy', 'web', 'shielded', 'open', false)] as never };
    return outside.result;
  });

  const ssh: Ssh = {
    present: true, ports: [22], passwords: 'allow', root: 'key', methods: 'compatible', agents: ['cloud-init'], since: ago(86_400 * 60),
    accounts: [
      { name: 'robin', full: true, secret: true, mayPassword: true, mayEnter: true, keys: 1, byKey: ago(600) }, { name: 'backup', full: false, secret: true, mayPassword: true, mayEnter: true, keys: 0, byWord: ago(40_000) },
      { name: 'root', full: true, secret: false, mayPassword: false, mayEnter: true, keys: 1 },
    ],
    files: [{ path: '/etc/ssh/sshd_config.d/50-cloud-init.conf', by: 'cloud-init', sets: ['PasswordAuthentication yes'] }],
  };
  handle('security.ssh.get', () => structuredClone(ssh));
  const sshPlan = (c: Choice) => ({ noKey: c.passwords === 'refuse' && !c.except.includes('backup') ? ['backup'] : [], silent: [], ways: ['robin'], overruled: [], rootUsed: false });
  handle('security.ssh.plan', sshPlan);
  handle('security.ssh.set', (c: Choice, call) => {
    call.confirm('Critical', 'SSH');
    call.fresh();
    if (sshPlan(c).noKey.length) throw fault('SEC-04-E1', '"backup" signs in with a password and has no key.');
    const old = structuredClone(ssh);
    const w = begin('ssh', () => Object.assign(ssh, old));
    Object.assign(ssh, { passwords: c.passwords, root: c.root, methods: c.methods, own: c });
    emit('ssh.settings-changed', { kind: 'ssh', id: 'ssh', name: 'SSH' });
    return w;
  });

  const keys: Keys = {
    unread: [], agents: ['cloud-init'], since: ago(86_400 * 60), cut: false, gone: [], people: [{ id: 'p1', name: 'Robin', account: 'robin' }], accounts: ['backup', 'robin', 'root'], account: 'robin',
    keys: [
      { fingerprint: PRINT('A'), kind: 'ssh-ed25519', bits: 256, weak: false, authority: false, refused: false, owner: 'Robin', person: 'p1', gone: false, since: ago(1000), removable: true, uses: [{ account: 'robin', method: 'publickey', from: '203.0.113.9', count: 12, last: ago(600) }],
        places: [{ account: 'robin', file: '/home/robin/.ssh/authorized_keys', line: 3, comment: 'Robin', options: [], own: true, over: false }] },
      { fingerprint: PRINT('B'), kind: 'ssh-rsa', bits: 2048, weak: true, authority: false, refused: false, owner: '', gone: false, removable: false, uses: [],
        places: [{ account: 'root', file: '/root/.ssh/authorized_keys', line: 1, comment: 'old-laptop', options: [], own: false, over: false, by: 'cloud-init' }, { account: 'robin', file: '/home/robin/.ssh/authorized_keys', line: 1, comment: 'old-laptop', options: [], own: false, over: false }] },
    ],
  };
  handle('security.keys.list', () => structuredClone(keys));
  handle('security.keys.fetch', ({ user }) => { if (user === 'nobody') throw fault('SEC-HOST-NOBODY', 'The code host shows no keys for this name.', { next: 'Check the spelling.' }); return [{ key: 'ssh-ed25519 AAAAhost', kind: 'ssh-ed25519', fingerprint: PRINT('C') }]; });
  const tell = () => emit('ssh.key-changed', { kind: 'ssh-key', id: 'x', name: 'x' });
  handle('security.keys.add', (k: KeyIn, call) => {
    call.confirm('Critical', k.account);
    call.fresh();
    const owner = keys.people.find((p) => p.id === k.person)?.name ?? k.owner;
    keys.keys.push({ fingerprint: PRINT('D'), kind: 'ssh-ed25519', bits: 256, weak: false, authority: false, refused: false, owner, person: k.person, gone: false, since: ago(0), removable: true, uses: [], places: [{ account: k.account, file: 'x', line: 9, comment: owner, options: [], own: true, over: false }] });
    tell();
    return { fingerprint: PRINT('D'), kind: 'ssh-ed25519', bits: 256 };
  });
  handle('security.keys.owner', ({ fingerprint, person, owner }) => { const k = keys.keys.find((x) => x.fingerprint === fingerprint)!; k.owner = keys.people.find((p) => p.id === person)?.name ?? owner; k.person = person; tell(); return {}; });
  handle('security.keys.remove', ({ fingerprint, account }, call) => {
    call.confirm('Critical', account || 'SSH');
    call.fresh();
    const k = keys.keys.find((x) => x.fingerprint === fingerprint)!;
    if (keys.keys.filter((x) => !x.refused && x.uses.length).length === 1 && k.uses.length) throw fault('SEC-05-E1', 'This is the last key for this server.', { next: 'Removal is refused until another way in is proven.' });
    keys.gone.unshift({ id: `g${keys.gone.length}`, fingerprint, way: account ? 'removed' : 'refused', accounts: k.places.map((p) => p.account), owner: k.owner, at: ago(0), by: 'Robin', until: ago(-86_400 * 30) });
    if (account) keys.keys = keys.keys.filter((x) => x !== k); else k.refused = true;
    tell();
    return {};
  });
  handle('security.keys.back', ({ id }, call) => {
    call.confirm('Critical', 'SSH');
    call.fresh();
    const g = keys.gone.find((x) => x.id === id);
    const k = keys.keys.find((x) => x.fingerprint === g?.fingerprint);
    if (k) k.refused = false;
    keys.gone = keys.gone.filter((x) => x !== g);
    tell();
    return {};
  });

  const b: Blocks = {
    total: 0, after: 10, minutes: 60, watching: { ssh: true, nova: true }, doormen: [], usable: true, failures: 84, networks: 12, mine: '203.0.113.9',
    blocks: [
      { net: '198.51.100.23/32', service: 'ssh', at: ago(300), until: ago(-3300), times: 1, failures: 14, accounts: 6 },
      { net: '2001:db8:66:1::/64', service: 'nova', at: ago(900), until: ago(-13_500), times: 3, failures: 31, accounts: 1 },
    ],
    spared: [{ net: '203.0.113.40/32', service: 'ssh', at: ago(5000), failures: 22, accounts: 1, why: 'person' }],
    never: [{ net: '10.0.0.0/8', note: '', fixed: true }],
  };
  handle('security.blocks.list', ({ search = '' }) => { const l = b.blocks.filter((x) => x.net.includes(String(search))); return structuredClone({ ...b, blocks: l, total: l.length }); });
  handle('security.blocks.add', ({ net, minutes, reason }) => {
    if (private4.test(net)) throw fault('INVALID', 'Private addresses are never blocked. Enter an address of the internet.', { data: { field: 'net' } });
    if (net === b.mine) throw fault('SEC-06-E1', 'Your office network was about to be blocked.', { next: 'It is left out, and the failing device is named.' });
    const x = { net: `${net}/32`, service: 'hand' as const, at: ago(0), until: ago(-minutes * 60), times: 1, by: 'Robin', reason, failures: 0, accounts: 0 };
    b.blocks.unshift(x);
    return x;
  });
  handle('security.blocks.release', ({ net }) => { b.blocks = b.blocks.filter((x) => x.net !== net); return {}; });
  handle('security.blocks.never', ({ net, note, on }) => { b.never = b.never.filter((n) => n.net !== net); if (on) b.never.unshift({ net, note, by: 'Robin', fixed: false }); return {}; });
  handle('security.blocks.watch', (w) => (b.watching = w));
});
