import { defineMock, fault } from '@/mock';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const picture = Array.from({ length: 29 }, (_, y) => Array.from({ length: 29 }, (_, x) => ((x * 7 + y * 13 + x * y) % 3 ? '0' : '1')).join(''));

export default defineMock(({ handle, emit }) => {
  const account = {
    person: { id: 'p1', name: 'Robin Example', login: 'robin', account: 'robin', fullControl: ['sudo', 'group:docker'] },
    passkeys: [
      { id: 'k1', name: 'Work laptop', host: 'localhost', here: true, blocked: false, createdAt: ago(90_000), usedAt: ago(30) },
      { id: 'k2', name: 'Old phone', host: 'nova.example.com', here: false, blocked: true, createdAt: ago(190_000), usedAt: ago(40_000) },
    ],
    apps: [{ id: 'a1', name: 'Authenticator', createdAt: ago(80_000), usedAt: ago(5000) }],
    password: { set: true, changedAt: ago(70_000), shortest: 12 },
    recovery: { left: 2, saved: true },
    passkeysPossible: true, onlyOwner: true,
  };
  const changed = () => emit('identity.factor-changed', { kind: 'person', id: 'p1', name: 'Robin Example' });
  handle('iam.account.get', () => structuredClone(account));
  handle('iam.passkey.rename', ({ id, name }) => {
    account.passkeys.find((k) => k.id === id)!.name = name;
    changed();
    return { name };
  });
  handle('iam.passkey.remove', ({ id }, c) => {
    c.fresh();
    const k = account.passkeys.find((x) => x.id === id)!;
    account.passkeys = account.passkeys.filter((x) => x !== k);
    changed();
    return { name: k.name };
  });
  handle('iam.app.begin', (_, c) => {
    c.fresh();
    return { id: 'a2', secret: 'JBSW Y3DP EHPK 3PXP JBSW Y3DP EHPK 3PXP', uri: 'otpauth://totp/x', picture, expiresAt: ago(-10) };
  });
  handle('iam.app.finish', ({ code }) => {
    if (code.replace(/\s/g, '') !== '123456') throw fault('IAM-03-E1', 'That code does not match. Check that your phone sets its clock automatically.', { data: { clockOffsetSeconds: -120 } });
    account.apps.push({ id: 'a2', name: 'Phone', createdAt: ago(0), usedAt: '' });
    changed();
    return { name: 'Phone' };
  });
  handle('iam.app.remove', () => {
    throw fault('IAM-LAST-METHOD', 'This is your last strong way to sign in, so it stays.', { status: 409, next: 'Add another passkey or an authenticator app first, then remove this one.' });
  });
  handle('iam.recovery.create', (_, c) => {
    c.fresh();
    account.recovery = { left: 10, saved: false };
    changed();
    return { codes: Array.from({ length: 10 }, (_, i) => `AB${i}C-DEFG-HJK${i}`) };
  });
  handle('iam.recovery.saved', ({ code }) => {
    if (!/^AB\dC-DEFG-HJK\d$/i.test(code.trim())) throw fault('IAM-04-E2', 'That is not one of the new codes. Check the list again.');
    account.recovery.saved = true;
    changed();
    return account.recovery;
  });
  handle('iam.password.set', ({ password, repeat }, c) => {
    c.fresh();
    if (password !== repeat) throw fault('IAM-11-E2', 'The two passwords are not the same.', { data: { field: 'repeat' } });
    if (/^password/.test(password)) throw fault('IAM-11-E1', 'This password has appeared in data leaks, so attackers try it first.', { data: { field: 'password' } });
    return { ended: 1 };
  });
  handle('iam.password.remove', (_, c) => {
    c.fresh();
    account.password.set = false;
    changed();
    return {};
  });
  let sessions = [
    { id: 's1', device: 'Firefox on Linux', method: 'passkey', ip: '127.0.0.1', mode: 'tunnel', startedAt: ago(600), seenAt: ago(0), endsAt: ago(-700), current: true, locked: false },
    { id: 's2', device: 'Chrome on Android', method: 'app', ip: '198.51.100.7', mode: 'public', startedAt: ago(3000), seenAt: ago(90), endsAt: ago(-30), current: false, locked: false },
    { id: 's3', device: 'Safari on macOS', method: 'passkey', ip: '127.0.0.1', mode: 'tunnel', startedAt: ago(5000), seenAt: ago(400), endsAt: ago(-300), current: false, locked: true },
  ];
  handle('iam.sessions.list', () => sessions);
  handle('iam.sessions.end', ({ what, id, name }, c) => {
    c.confirm('Disrupt', what === 'one' ? name : what === 'others' ? 'all other sessions' : 'all sessions');
    const before = sessions.length;
    sessions = sessions.filter((s) => (what === 'one' ? s.id !== id : what === 'others' && s.current));
    emit('session.ended', { kind: 'session', id: id ?? '', name: name ?? '' });
    if (!sessions.some((s) => s.current)) c.server.endSession();
    return { ended: before - sessions.length };
  });
  const people = [
    { id: 'p1', name: 'Robin Example', login: 'robin', state: 'active', account: 'robin', roles: ['Owner'], fullControl: ['sudo'], strong: true, seenAt: ago(0) },
    { id: 'p2', name: 'Sam Example', login: 'sam', state: 'active', account: '', roles: ['Developer'], fullControl: [], strong: false, seenAt: '' },
  ];
  handle('prm.people.list', () => structuredClone(people));
  handle('prm.accounts.list', () => [
    { name: 'robin', fullName: 'Robin Example', home: '/home/robin', shell: '/bin/bash', fullControl: ['sudo'], usedBy: 'Robin Example' },
    { name: 'sam', fullName: '', home: '/home/sam', shell: '/bin/bash', fullControl: [], usedBy: '' },
  ]);
  handle('prm.account.link', ({ person, name, account: to }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    const p = people.find((x) => x.id === person)!;
    if (to === 'robin' && p.id !== 'p1') throw fault('PRM-02-E3', 'Robin Example already uses this account.', { data: { field: 'account' } });
    const previous = p.account;
    p.account = to;
    emit('person.account-linked', { kind: 'person', id: person, name });
    return { account: to, previous, fullControl: [] };
  });
  let blocks = [{ network: '203.0.113.7/32', at: ago(20), until: ago(-40), accounts: 9, failures: 44 }];
  handle('iam.blocks.list', () => blocks);
  handle('iam.blocks.remove', ({ network }, c) => {
    c.confirm('Disrupt', network);
    blocks = blocks.filter((b) => b.network !== network);
    return {};
  });
});
