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
  let blocks = [{ network: '203.0.113.7/32', at: ago(20), until: ago(-40), accounts: 9, failures: 44 }];
  handle('iam.blocks.list', () => blocks);
  handle('iam.blocks.remove', ({ network }, c) => {
    c.confirm('Disrupt', network);
    blocks = blocks.filter((b) => b.network !== network);
    return {};
  });
  type Right = { permission: string; scope: { kind: string; id?: string; name?: string } };
  const token = (id: string, name: string, more: object = {}) => ({
    id, name, rights: [{ permission: 'apps.deploy', scope: { kind: 'project', id: 'shop', name: 'shop' }, allows: 'Deploy applications', held: true }], networks: [] as string[], days: 90,
    createdAt: ago(20_000), until: ago(-100_000), state: 'active', pausedFor: '', usedAt: ago(12), usedFrom: '203.0.113.9', usedBy: 'nova-companion/1.0', unused: false, ...more,
  });
  let tokens = [token('tb', 'Build system'), token('tn', 'Night check', { state: 'paused', pausedFor: 'limits', networks: ['203.0.113.0/24'] }), token('to', 'Old script', { unused: true, usedAt: ago(100_000) })];
  const allowed: Record<string, string> = { 'apps.read': 'See applications', 'apps.deploy': 'Deploy applications', 'metrics.read': 'See measurements and history', 'alerts.read': 'See alerts', 'backups.read': 'See backups', 'backups.run': 'Start backups' };
  handle('iam.tokens.list', () => structuredClone(tokens));
  handle('iam.tokens.choices', () => ({
    rights: Object.entries(allowed).map(([permission, allows]) => ({ permission, allows, risk: 'Change', scopes: permission.startsWith('apps') ? ['everything', 'project', 'environment'] : ['everything'] })),
    places: [{ scope: { kind: 'project', id: 'shop', name: 'shop' }, project: 'shop' }, { scope: { kind: 'project', id: 'blog', name: 'blog' }, project: 'blog' }], longestDays: 365, here: '198.51.100.7/32',
  }));
  handle('iam.tokens.check', ({ rights }: { rights: Right[] }) => ({ tooWide: [], risk: rights.length ? 'Disrupt' : 'View', danger: rights.length ? `Whoever finds this token can: ${rights.map((r) => `${allowed[r.permission]?.toLowerCase()} on ${r.scope.name ?? 'the whole server'}`).join('; ')}.` : 'This token can do nothing yet.' }));
  handle('iam.tokens.create', ({ name, rights, days, networks }: { name: string; rights: Right[]; days: number; networks: string[] }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    if (tokens.some((x) => x.name === name)) throw fault('IAM-12-E2', 'You already have a token with this name.', { data: { field: 'name', suggested: `${name} 2` } });
    const made = token(`t${tokens.length + 1}`, name, { days, networks, usedAt: '', usedFrom: '', usedBy: '', createdAt: ago(0), until: ago(-days * 1440), rights: rights.map((r) => ({ ...r, allows: allowed[r.permission] ?? r.permission, held: true })) });
    tokens = [made, ...tokens];
    emit('token.created', { kind: 'token', id: made.id, name });
    return { token: made, secret: `nova_${'abcdefghijkl'.repeat(2)}_${'x7'.repeat(21)}y` };
  });
  handle('iam.tokens.replace', ({ id, name }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    return { token: tokens.find((x) => x.id === id), secret: `nova_${'mnopqrstuvwx'.repeat(2)}_${'z3'.repeat(21)}y` };
  });
  handle('iam.tokens.revoke', ({ id, name }, c) => {
    c.confirm('Disrupt', name);
    tokens = tokens.filter((x) => x.id !== id);
    emit('token.revoked', { kind: 'token', id, name });
    return {};
  });
  handle('iam.tokens.release', ({ id }, c) => {
    c.fresh();
    Object.assign(tokens.find((x) => x.id === id)!, { state: 'active', pausedFor: '' });
    emit('token.released', { kind: 'token', id });
    return {};
  });

  // ---- The command-line companion (API-02). BCDF-GHJK waits near by, XWVT-ZZZZ somewhere else.
  const waiting: Record<string, { device: string; ip: string; agent: string; here: boolean }> = {
    'BCDF-GHJK': { device: 'laptop', ip: '198.51.100.7', agent: 'nova-companion/1.0', here: true },
    'XWVT-ZZZZ': { device: 'unknown-host', ip: '203.0.113.66', agent: '', here: false },
  };
  const waits = (code: string) => {
    const c = code.toUpperCase().replace(/[^A-Z]/g, '').replace(/^(.{4})/, '$1-');
    if (!waiting[c]) throw fault('IAM-COMPANION-GONE', 'Nobody is waiting with this code.', { status: 404, next: 'Codes work for ten minutes. Start “nova sign-in” again and type the new code.' });
    return c;
  };
  handle('iam.companion.look', ({ code }) => { const c = waits(code); return { code: c, ...waiting[c], days: 365 }; });
  handle('iam.companion.allow', ({ code, days }, c) => {
    const w = waiting[waits(code)]!;
    if (days < 1 || days > 365) throw fault('INVALID', 'Choose a shorter time.', { status: 422, data: { field: 'days', most: 365 } });
    c.fresh();
    delete waiting[waits(code)];
    const made = token(`t${tokens.length + 1}`, `Companion on ${w.device}`, { days, usedAt: '', usedFrom: '', usedBy: '', createdAt: ago(0), until: ago(-days * 1440) });
    tokens = [made, ...tokens];
    emit('token.created', { kind: 'token', id: made.id, name: made.name });
    return made;
  });
  handle('iam.companion.refuse', ({ code }) => { delete waiting[waits(code)]; return {}; });

  // ---- New devices (IAM-15)
  let news = [
    { id: 'n1', device: 'Chrome, Windows', ip: '203.0.113.50', mode: 'public', method: 'password', at: ago(30), strong: true, state: 'open', sent: 'sent', here: false, active: true },
    { id: 'n2', device: 'Safari, iPhone', ip: '127.0.0.1', mode: 'tunnel', method: 'passkey', at: ago(9000), strong: false, state: 'mine', sent: 'failed', here: false, active: false },
  ];
  let devices = [{ id: 'd1', name: 'Firefox, Linux', usedAt: ago(600), here: true }, { id: 'd2', name: 'Safari, iPhone', usedAt: ago(9000), here: false }];
  let when = 'device';
  handle('iam.devices.list', () => structuredClone({ news, devices, channel: false, missing: { code: 'IAM-15-E1', message: 'You will not be told about new devices until you add a channel.' }, when, suggest: news.filter((n) => n.state === 'mine').length >= 2 }));
  handle('iam.devices.mine', ({ id }) => { news = news.map((n) => (n.id === id ? { ...n, state: 'mine' } : n)); return {}; });
  handle('iam.devices.other', ({ id }, c) => {
    c.fresh();
    news = news.map((n) => (n.id === id ? { ...n, state: 'other', active: false } : n));
    emit('session.ended', { kind: 'session', id: 's2', name: '' });
    return { ended: 1, blocked: ['password'] };
  });
  handle('iam.devices.forget', ({ id }) => { const d = devices.find((x) => x.id === id)!; devices = devices.filter((x) => x !== d); return { name: d.name }; });
  // ---- Screen lock (IAM-07)
  const lock = { minutes: 15, most: 0, shows: 'clock', never: false, known: true };
  handle('iam.lock.options', () => ({ ...lock }));
  handle('iam.lock.never', ({ never }) => { lock.never = never; return {}; });
  handle('iam.display.start', () => ({}));
  handle('settings.personal.set', ({ key, value }) => {
    if (key === 'iam.lock-the-screen-after') lock.minutes = value;
    if (key === 'iam.on-the-lock-screen') lock.shows = value;
    if (key === 'iam.new-device-notices') when = value;
    return { value, before: null };
  });
  // ---- Session limits (IAM-08)
  const good = { tunnel: { idle: 720, absolute: 720 }, public: { idle: 120, absolute: 168 }, roles: [] as { role: string; idle: number; absolute: number }[], display: 90, lock: 0 };
  let limits = structuredClone({ ...good, tunnel: { idle: 1440, absolute: 720 } });
  handle('iam.limits.get', () => structuredClone({ now: limits, recommended: good, mode: 'tunnel' }));
  handle('iam.limits.look', (l: typeof good) => ({ signsOut: l.tunnel.absolute < 12, minutes: 4, ends: l.tunnel.idle < 60 ? 2 : 0 }));
  handle('iam.limits.set', ({ anyway, reason: _, ...l }: typeof good & { anyway?: boolean; reason?: string }) => {
    for (const k of ['tunnel', 'public'] as const) if (l[k].absolute > 2160) throw fault('IAM-08-E2', 'Ninety days is the longest a session can last.', { status: 422, data: { field: k } });
    if (l.tunnel.absolute < 12 && !anyway) throw fault('IAM-08-E1', 'This change signs you out in 4 minutes.', { status: 409 });
    limits = l;
    emit('access.policy-changed', { kind: 'policy', id: 'sessions' });
    return { now: l, recommended: good, mode: 'tunnel' };
  });
  // ---- Emergency (IAM-17)
  let now: object | null = null;
  let paused: { kind: string; id: string; name: string; of?: string; at: string; usedAt?: string; triedAt?: string }[] = [];
  const would = { sessions: 3, people: 2, tokens: 2, others: 1 };
  handle('iam.emergency.get', () => structuredClone({ now, paused, would, mayEnd: true, stopped: paused.some((p) => p.triedAt) ? { code: 'IAM-17-E1', message: 'One integration stopped because its token is paused.' } : undefined }));
  handle('iam.emergency.start', ({ reason, keep, tokens: how }, c) => {
    c.confirm('Critical', 'everyone');
    c.fresh();
    now = { id: 'e1', reason, by: 'Robin Example', at: ago(0), keep, tokens: how, numbers: would, undoUntil: ago(-10) };
    paused = how === 'pause' ? [{ kind: 'token', id: 'tb', name: 'Build system', of: 'Robin Example', at: ago(0), triedAt: ago(0) }, { kind: 'webhook', id: 'w1', name: 'shop, live', at: ago(0) }] : [];
    c.server.me.emergency = true;
    emit('access.emergency-started', { kind: 'emergency', id: 'e1' });
    if (keep === 'nothing') c.server.endSession();
    return { numbers: would, signedOut: keep === 'nothing', left: [] };
  });
  handle('iam.emergency.release', ({ id }, c) => { c.fresh(); paused = paused.filter((p) => p.id !== id); return {}; });
  handle('iam.emergency.release-all', (_, c) => { c.fresh(); const n = paused.length; paused = []; return { ended: n }; });
  handle('iam.emergency.end', (_, c) => { c.fresh(); now = null; c.server.me.emergency = false; return {}; });
  // ---- Move to another address (IAM-16)
  handle('iam.move.get', () => ({ move: null }));
  const link = (name: string) => ({ url: `https://nova.example.com/#/move/${'m'.repeat(43)}`, until: ago(-1440), name });
  handle('iam.move.mine', (_, c) => { c.fresh(); return link('Robin Example'); });
  handle('iam.move.invite', (_, c) => { c.fresh(); return link('Noor Example'); });
});
