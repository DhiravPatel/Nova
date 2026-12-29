import { defineMock, fault, type MockStream } from '@/mock';
import type { ShellInfo } from '@/shared/terminal';

interface Shell {
  info: ShellInfo;
  out: number[];
  views: Map<string, { s: MockStream; taken: number }>;
  line: string;
}
const enc = new TextEncoder();
const dec = new TextDecoder();

/** An invented shell that repeats what is typed. It speaks the real language of the keeper. */
export default defineMock(({ handle, stream, emit }) => {
  const shells = new Map<string, Shell>();
  let last = 0;
  const prefs = { askBeforePasting: 'several-lines', copyOnSelect: false, fontSize: 14 };
  let arrangements: { name: string; tabs: unknown[] }[] = [];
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
  const prompt = (s: Shell) => `\x1b[32mrobin@web-1\x1b[0m:\x1b[34m${s.info.folder.replace('/home/robin', '~')}\x1b[0m$ `;
  const type = (s: Shell, b: Uint8Array) => {
    for (const c of dec.decode(b)) {
      if (c === '\r') {
        const cmd = s.line.trim();
        s.line = '';
        print(s, '\r\n');
        if (cmd.startsWith('cd ')) s.info = { ...s.info, folder: cmd.slice(3) };
        if (cmd === 'exit') return end(s, 'exit', 0);
        if (cmd === 'bell') print(s, '\x07');
        if (cmd.startsWith('osc ')) print(s, `\x1b]52;c;${btoa(cmd.slice(4))}\x07`);
        if (cmd === 'link') print(s, '\x1b]8;;https://example.org/real\x1b\\click me\x1b]8;;\x1b\\\r\n');
        if (cmd === 'npm test') print(s, 'src/app.ts:12:5 - error TS2304: Cannot find name \x1b[31mport\x1b[0m.\r\n');
        if (cmd === 'ls') print(s, 'README.md  \x1b[34msrc\x1b[0m  package.json\r\n');
        print(s, prompt(s));
        tell(s);
      } else {
        s.line = c === '\x7f' ? s.line.slice(0, -1) : s.line + c;
        print(s, c === '\x7f' ? '\b \b' : c);
      }
    }
  };

  handle('terminal.choices', () => ({ home: '/home/robin', shells: ['/bin/bash', '/usr/bin/zsh'], shell: '/bin/bash', root: true, savedLines: 10000, keepMs: 86_400_000, limit: 32, prefs }));
  handle('terminal.setPrefs', (p) => Object.assign(prefs, p));
  handle('terminal.open', ({ folder, name }) => {
    if ([...shells.values()].filter((s) => s.info.state === 'running').length >= 32) throw fault('TRM-01-E2', 'You have 32 shells open, which is the limit.');
    const at = new Date().toISOString();
    const s: Shell = {
      info: { id: `shell${++last}`, account: 'robin', shell: '/bin/bash', folder: folder || '/home/robin', name, program: 'bash', busy: false, cols: 80, rows: 24, viewers: 0, startedAt: at, activeAt: at, state: 'running' },
      out: [], views: new Map(), line: '',
    };
    shells.set(s.info.id, s);
    print(s, prompt(s));
    emit('terminal.opened', { kind: 'shell', id: s.info.id, name: 'bash' });
    return s.info;
  });
  handle('terminal.list', () => ({ shells: [...shells.values()].map((s) => ({ ...s.info, viewers: s.views.size })), limit: 32 }));
  handle('terminal.rename', ({ id, name }) => {
    const s = need(id);
    s.info = { ...s.info, name };
    tell(s);
    return s.info;
  });
  handle('terminal.close', ({ id }) => need(id).info);
  handle('terminal.end', ({ id, name }, call) => {
    call.confirm('Disrupt', name);
    const s = need(id);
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

  stream('terminal.attach', (input: { id: string; client: string; from?: number; cols: number; rows: number }, v) => {
    const s = shells.get(input.id);
    if (!s) return v.end({ code: 'NOT-FOUND', message: 'This does not exist, or you do not have access to it.', status: 404 });
    s.views.get(input.client)?.s.end();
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
