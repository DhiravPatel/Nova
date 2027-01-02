import { defineMock, fault, type MockStream } from '@/mock';
import type { ShellInfo } from '@/shared/terminal';
import type { Entry } from './History.tsx';

interface Shell {
  info: ShellInfo;
  out: number[];
  views: Map<string, { s: MockStream; taken: number }>;
  line: string;
}
const enc = new TextEncoder();
const dec = new TextDecoder();

/** An invented shell that repeats what is typed. It speaks the real language of the keeper. */
const WORD = 'w0rd';
const mark = (x: string) => `\x1b]7733;${WORD};${x}\x07`;
export default defineMock(({ handle, stream, emit }) => {
  const shells = new Map<string, Shell>();
  let last = 0;
  let remembers = true;
  const prefs = { askBeforePasting: 'several-lines', copyOnSelect: false, fontSize: 14 };
  let arrangements: { name: string; tabs: unknown[] }[] = [];
  const past: Entry[] = [
    { ids: ['p1', 'p0'], command: 'docker compose up -d', folder: '/srv/shop', at: Date.now() - 86_400_000, ms: 8200, code: 0, times: 2 },
    { ids: ['p2'], command: 'npm run bild', folder: '/srv/shop', at: Date.now() - 90_000_000, ms: 300, code: 1, times: 1 },
  ];
  const taken = new Map<string, number>();
  const need = (id: string): Shell => {
    const s = shells.get(id);
    if (!s) throw fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404 });
    return s;
  };
  const json = (v: MockStream, m: unknown) => {
    const b = enc.encode(JSON.stringify(m));
    v.bytes(Uint8Array.from([1, ...b]));
  };
  const piece = (v: MockStream, at: number, b: number[]) => {
    const f = new Uint8Array(9 + b.length);
    new DataView(f.buffer).setBigUint64(1, BigInt(at));
    f.set(b, 9);
    v.bytes(f);
  };
  const print = (s: Shell, text: string) => {
    const b = [...enc.encode(text)];
    const at = s.out.length;
    s.out.push(...b);
    s.views.forEach((v) => piece(v.s, at, b));
  };
  const tell = (s: Shell) => s.views.forEach((v) => json(v.s, { info: s.info }));
  const end = (s: Shell, reason: string, exitCode?: number) => {
    s.info = { ...s.info, state: 'ended', reason, exitCode, endedAt: new Date().toISOString(), busy: false, viewers: 0 };
    tell(s);
    s.views.forEach((v) => v.s.end());
    s.views.clear();
    emit('terminal.closed', { kind: 'shell', id: s.info.id, name: s.info.program }, { reason });
  };
  const prompt = (s: Shell) => `${mark(`P;${s.info.folder}`)}\x1b[32mrobin@web-1\x1b[0m:\x1b[34m${s.info.folder.replace('/home/robin', '~')}\x1b[0m${mark('B')}$ `;
  const type = (s: Shell, b: Uint8Array) => {
    for (const c of dec.decode(b)) {
      if (c === '\r') {
        const cmd = s.line.trim();
        s.line = '';
        print(s, `\r\n${cmd ? mark(`C;+;${cmd}`) : ''}`);
        if (cmd && !past.some((e) => e.command === cmd)) past.unshift({ ids: [`c${++last}`], command: cmd, folder: s.info.folder, at: Date.now(), ms: 40, code: cmd === 'false' ? 1 : 0, times: 1 });
        if (cmd.startsWith('cd ')) s.info = { ...s.info, folder: cmd.slice(3) };
        if (cmd === 'exit') return end(s, 'exit', 0);
        if (cmd === 'bell') print(s, '\x07');
        if (cmd.startsWith('osc ')) print(s, `\x1b]52;c;${btoa(cmd.slice(4))}\x07`);
        if (cmd === 'link') print(s, '\x1b]8;;https://example.org/real\x1b\\click me\x1b]8;;\x1b\\\r\n');
        if (cmd === 'npm test') print(s, 'src/app.ts:12:5 - error TS2304: Cannot find name \x1b[31mport\x1b[0m.\r\n');
        if (cmd === 'ls') print(s, 'README.md  \x1b[34msrc\x1b[0m  package.json\r\n');
        if (cmd) print(s, mark(`D;${cmd === 'false' ? 1 : 0}`));
        print(s, prompt(s));
        tell(s);
      } else {
        s.line = c === '\x7f' ? s.line.slice(0, -1) : s.line + c;
        print(s, c === '\x7f' ? '\b \b' : c);
      }
    }
  };

  handle('terminal.choices', () => ({ home: '/home/robin', shells: ['/bin/bash', '/usr/bin/zsh'], shell: '/bin/bash', root: true, savedLines: 10000, keepMs: 86_400_000, limit: 32, prefs, history: remembers }));
  handle('terminal.setPrefs', (p) => Object.assign(prefs, p));
  handle('terminal.open', ({ folder, name, profile, seen }) => {
    const p = profiles.find((x) => x.id === profile);
    if (p && !p.mine && seen !== 'm1') throw fault('TRM-13-LOOK', `“${p.by}” has written what this profile does.`, { next: 'Look at it before it runs under your account.', status: 409, data: { seen: 'm1', start: p.start, env: p.env, shell: '', by: p.by, name: p.name } });
    return start({ folder: folder || p?.folder, name: name || p?.name, ...(p ? { profile: p.id } : {}) });
  });
  const start = ({ folder, name, ...more }: Partial<ShellInfo>) => {
    if ([...shells.values()].filter((s) => s.info.state === 'running').length >= 32) throw fault('TRM-01-E2', 'You have 32 shells open, which is the limit.');
    const at = new Date().toISOString();
    const s: Shell = {
      info: { id: `shell${++last}`, account: 'robin', shell: '/bin/bash', folder: folder || '/home/robin', name, program: 'bash', busy: false, cols: 80, rows: 24, viewers: 0, startedAt: at, activeAt: at, state: 'running', marks: true, word: WORD, memory: 9_400_000, ...more },
      out: [], views: new Map(), line: '',
    };
    shells.set(s.info.id, s);
    print(s, prompt(s));
    emit('terminal.opened', { kind: 'shell', id: s.info.id, name: 'bash' });
    return s.info;
  };
  handle('terminal.list', () => ({ shells: [...shells.values()].map((s) => ({ ...s.info, viewers: s.views.size })), limit: 32 }));
  handle('terminal.rename', ({ id, name }) => {
    const s = need(id);
    s.info = { ...s.info, name };
    tell(s);
    return s.info;
  });
  handle('terminal.close', ({ id }) => need(id).info);
  handle('terminal.end', ({ id, name, how }, call) => {
    call.confirm('Disrupt', name);
    const s = need(id);
    if (s.info.program === 'stubborn' && how !== 'now') throw fault('TRM-16-E1', 'This program did not stop within ten seconds.', { status: 409 });
    end(s, 'person');
    return s.info;
  });
  handle('terminal.picture', ({ id }) => ({ path: `${need(id).info.folder}/picture.png`, insert: `${need(id).info.folder}/picture.png`, size: 10 }));
  handle('terminal.arrangements', () => arrangements);
  handle('terminal.arrangement.save', (a) => {
    arrangements = [...arrangements.filter((x) => x.name !== a.name), { name: a.name, tabs: a.tabs }];
    return a;
  });
  handle('terminal.arrangement.remove', ({ name }) => {
    const a = arrangements.find((x) => x.name === name);
    arrangements = arrangements.filter((x) => x.name !== name);
    return a;
  });

  handle('terminal.preview', ({ id }) => ({ lines: dec.decode(Uint8Array.from(need(id).out)).replace(/\x1b\][^\x07]*\x07|\x1b\[[\d;]*m/g, '').split('\r\n').slice(-12), screen: false }));
  // ---- output
  const shares: Record<string, unknown>[] = [];
  const cover = (text: string) => ({ text: text.replace(/(password=)\S+/g, '$1••••••'), covered: text.split('\n').filter((l) => /password=\S/.test(l)).length });
  handle('terminal.save', ({ id, name, folder }) => ({ path: `${folder || need(id).info.folder}/${name}`, size: 120 }));
  handle('terminal.cover', ({ text }) => cover(text));
  handle('terminal.share', ({ title, text, hours, project }) => {
    const s = { id: `share${shares.length + 1}`, title, project, by: 'Robin', mine: true, madeAt: new Date().toISOString(), until: new Date(Date.now() + hours * 3_600_000).toISOString(), text: cover(text).text };
    shares.unshift(s);
    return { ...s, text: undefined };
  });
  handle('terminal.shares', () => shares.map((s) => ({ ...s, text: undefined })));
  handle('terminal.shared', ({ id }) => {
    const s = shares.find((x) => x['id'] === id);
    if (!s) throw fault('TRM-SHARE-GONE', 'This part of an output is no longer shared.', { next: 'Ask the person who sent the link.', status: 404 });
    return s;
  });
  handle('terminal.unshare', ({ id }) => void shares.splice(shares.findIndex((x) => x['id'] === id), 1));
  handle('terminal.paths', ({ folder, paths }: { folder: string; paths: string[] }) => ({ found: paths.filter((x) => /app\.ts|README/.test(x)).map((x) => ({ text: x, path: x.startsWith('/') ? x : `${folder}/${x}`, kind: 'file' })), commits: [] }));
  // ---- history
  handle('terminal.history', ({ search = '', good, scope, folder }) => {
    if (!remembers) throw fault('TRM-08-E1', 'History is off for this server.', { status: 409 });
    return { entries: past.filter((e) => e.command.includes(search) && (!good || e.code === 0) && (scope !== 'folder' || e.folder === folder)), more: false };
  });
  handle('terminal.history.remember', ({ on }) => { remembers = on; return { on }; });
  handle('terminal.history.forget', ({ ids, all }) => {
    const had = past.length;
    past.splice(0, past.length, ...(all ? [] : past.filter((e) => !e.ids.some((i) => ids?.includes(i)))));
    return { gone: had - past.length };
  });
  // ---- elevated shells
  const until = (min: number) => new Date(Date.now() + min * 60_000).toISOString();
  const tapes: { id: string; person: string; account: string; reason: string; startedAt: string; size: number; cut: boolean }[] = [];
  const open = () => [...shells.values()].find((s) => s.info.raised && s.info.state === 'running');
  handle('terminal.elevate.look', () => ({ reasonNeeded: true, production: true, record: true, fixed: false, open: open()?.info.id }));
  handle('terminal.elevate', ({ minutes, reason, record }, call) => {
    call.confirm('Critical', 'root');
    call.fresh();
    if ((reason ?? '').length < 3) throw fault('INVALID', 'Write in a few words what you need it for.', { status: 400, data: { field: 'reason' } });
    const i = start({ account: 'root', folder: '/root', raised: { until: until(minutes), last: until(minutes + 5), recorded: record } });
    if (record) tapes.unshift({ id: i.id, person: 'Robin', account: 'robin', reason, startedAt: i.startedAt, size: 2048, cut: false });
    return i;
  });
  handle('terminal.elevate.extend', ({ id, minutes }, call) => {
    call.fresh();
    const s = need(id);
    s.info = { ...s.info, raised: { ...s.info.raised!, until: until(minutes), last: until(minutes + 5), over: false } };
    tell(s);
    return s.info;
  });
  handle('terminal.elevate.continue', (_, call) => { call.fresh(); return {}; });
  handle('terminal.recordings', () => tapes);
  stream('terminal.recording', (_: { id: string }, v) => { v.bytes(enc.encode('root@web-1:~# id\nuid=0(root)\n')); v.end(); });
  // ---- other machines
  const far = {
    connections: [{ id: 'x1', name: 'Database', host: 'db.internal', port: 22, user: 'robin', key: 'kept:k1' }] as Record<string, unknown>[],
    keys: [{ id: 'kept:k1', name: 'Servers', type: 'ssh-ed25519', public: 'ssh-ed25519 AAAAC3Nza Servers' }, { id: 'file:id_rsa', name: 'id_rsa', type: '', locked: true }],
  };
  const trusted = new Set(['db.internal']);
  handle('terminal.remotes', () => ({ ...far, recent: 'kept:k1' }));
  handle('terminal.remote.save', (c) => {
    const x = { ...c, id: c.id ?? `x${far.connections.length + 5}` };
    far.connections = [...far.connections.filter((y) => y['id'] !== x.id), x];
    return x;
  });
  handle('terminal.remote.remove', ({ id }) => {
    const x = far.connections.find((y) => y['id'] === id);
    far.connections = far.connections.filter((y) => y !== x);
    return x;
  });
  handle('terminal.remote.import', () => ({ found: [{ name: 'backup', host: '10.0.0.9', port: 2222, user: 'store', key: 'file:id_rsa', left: ['ForwardAgent'] }] }));
  handle('terminal.remote.key.make', ({ name }) => { const k = { id: `kept:k${far.keys.length + 1}`, name, type: 'ssh-ed25519', public: `ssh-ed25519 AAAAC3New ${name}` }; far.keys.push(k); return k; });
  handle('terminal.remote.key.bring', ({ name }) => { const k = { id: `kept:k${far.keys.length + 1}`, name, type: 'ssh-ed25519', public: `ssh-ed25519 AAAAC3Own ${name}` }; far.keys.push(k); return k; });
  handle('terminal.remote.key.remove', ({ id, name }, call) => { call.confirm('Destroy', name); far.keys = far.keys.filter((k) => k.id !== id); });
  handle('terminal.remote.trust', ({ host, print }) => {
    if (print !== 'SHA256:now') throw fault('INVALID', 'This is not the fingerprint that the machine shows now. Do not connect before you know why.', { status: 400, data: { field: 'print' } });
    trusted.add(host);
  });
  handle('terminal.remote.open', ({ id, to }) => {
    const c = (id ? far.connections.find((y) => y['id'] === id) : to) as { host: string; port: number; user: string; name?: string };
    const identity = { host: c.host, port: c.port, type: 'ssh-ed25519', print: 'SHA256:now', key: 'AAAA' };
    if (!trusted.has(c.host)) {
      throw c.host === 'moved.internal'
        ? fault('TRM-10-E1', 'This machine identifies itself differently than before. This can mean an attack or a reinstallation.', { status: 409, data: { identity: { ...identity, state: 'changed', before: ['SHA256:old'] } } })
        : fault('TRM-10-NEW', 'This server meets this machine for the first time.', { status: 409, data: { identity: { ...identity, state: 'new', before: [] } } });
    }
    return start({ name: c.name, remote: c.name ?? c.host, program: 'ssh' });
  });
  // ---- profiles
  type Profile = { id: string; name: string; project?: string; mine: boolean; by: string; version: number; at: string; folder?: string; start?: string; env: { name: string; value: string }[]; look: Record<string, unknown> };
  let profiles: Profile[] = [
    { id: 'pr1', name: 'Shop logs', mine: true, by: 'Robin', version: 2, at: new Date().toISOString(), folder: '/srv/shop', env: [], look: { colours: 'warm' } },
    { id: 'pr2', name: 'Test data', project: 'p1', mine: false, by: 'Kim', version: 1, at: new Date().toISOString(), folder: '/srv/shop', start: 'python3 -i data.py', env: [{ name: 'MODE', value: 'test' }], look: {} },
  ];
  let removed: Profile[] = [];
  const profile = (id: string) => profiles.find((p) => p.id === id)!;
  handle('terminal.profiles', () => profiles);
  handle('terminal.profile.save', (p) => {
    const old = profiles.find((x) => x.id === p.id);
    const x = { ...p, id: p.id ?? `pr${profiles.length + 3}`, mine: true, by: 'Robin', version: (old?.version ?? 0) + 1, at: new Date().toISOString() };
    profiles = [...profiles.filter((y) => y.id !== x.id), x];
    return x;
  });
  handle('terminal.profile.look', ({ id, look }) => Object.assign(profile(id), { look }));
  handle('terminal.profile.remove', ({ id }) => { removed = [...removed, profile(id)]; profiles = profiles.filter((p) => p.id !== id); });
  handle('terminal.profile.return', ({ id }) => { profiles = [...profiles, removed.find((p) => p.id === id)!]; return profile(id); });
  handle('terminal.profile.versions', ({ id }) => [2, 1].map((version) => ({ ...profile(id), version, folder: version === 1 ? '/srv' : profile(id).folder })));
  handle('terminal.profile.restore', ({ id, version }) => Object.assign(profile(id), { version: 3, folder: version === 1 ? '/srv' : profile(id).folder }));
  // ---- bell and tidying up
  handle('terminal.bell', ({ id, finished, failed, silent, text, where }) => {
    const s = need(id);
    s.info = { ...s.info, bell: finished || failed || silent || text ? { finished, failed, silentMs: silent ? silent * 1000 : undefined, text, outside: where === 'channels' } : undefined };
    tell(s);
    return s.info;
  });
  const at = new Date(Date.now() - 9 * 86_400_000).toISOString();
  let others = [{ id: 'o1', account: 'kim', program: 'node', busy: true, raised: false, remote: false, startedAt: at, activeAt: at, viewers: 0, memory: 310_000_000 }];
  handle('terminal.everyone', () => ({ people: [{ id: 'kim', name: 'Kim', state: 'suspended', shells: others }] }));
  handle('terminal.endOther', ({ id, name }, call) => { call.confirm('Disrupt', name); others = others.filter((o) => o.id !== id); return { id, program: name, account: 'kim' }; });

  stream('terminal.attach', (input: { id: string; client: string; from?: number; cols: number; rows: number; take?: boolean }, v) => {
    const s = shells.get(input.id);
    if (!s) return v.end({ code: 'NOT-FOUND', message: 'This does not exist, or you do not have access to it.', status: 404 });
    s.views.get(input.client)?.s.end();
    if (input.take) for (const [c, o] of s.views) { if (c === input.client) continue; s.views.delete(c); json(o.s, { taken: true }); o.s.end(); }
    const me = { s: v, taken: taken.get(input.client) ?? 0 };
    s.views.set(input.client, me);
    s.info = { ...s.info, cols: input.cols, rows: input.rows, viewers: s.views.size };
    v.onBytes((b) => {
      const at = Number(new DataView(b.buffer, b.byteOffset).getBigUint64(1));
      const fresh = b.subarray(9 + Math.max(0, me.taken - at));
      if (at > me.taken || !fresh.length) return;
      me.taken += fresh.length;
      taken.set(input.client, me.taken);
      type(s, fresh);
      json(v, { inputAt: me.taken });
    });
    v.onIn((d) => {
      const r = (d as { resize?: { cols: number; rows: number } }).resize;
      if (!r) return;
      s.info = { ...s.info, ...r };
      tell(s);
    });
    // The answer comes last: the browser reacts to it at once.
    const from = input.from ?? 0;
    json(v, { attached: { from, live: s.out.length, inputAt: me.taken, reset: input.from === undefined, info: s.info } });
    if (from < s.out.length) piece(v, from, s.out.slice(from));
    if (s.info.state === 'ended') v.end();
    return () => {
      if (s.views.get(input.client) === me) s.views.delete(input.client);
      s.info = { ...s.info, viewers: s.views.size };
    };
  });
});
