import { defineMock, fault } from '@/mock';
import { placesOf, type Blank, type FillOut, type Place, type Run, type Snippet, type Suggestion } from './types.ts';

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const judge = (c: string): Pick<Snippet, 'risk' | 'why'> => (/\brm\b/.test(c) ? { risk: 'Destroy', why: ['delete'] } : /restart|stop/.test(c) ? { risk: 'Disrupt', why: ['interrupts'] } : /^(df|ls|tail|docker logs)\b/.test(c) ? { risk: 'View', why: [] } : { risk: 'Change', why: ['changes'] });
const make = (id: string, name: string, command: string, x: Partial<Snippet> = {}): Snippet => ({ id, name, command, purpose: '', blanks: [], visible: 'me', mine: true, by: 'Robin', released: false, version: 1, at: ago(86_400), kept: [], ...judge(command), ...x });
const secret = /(password=)(\S+)/;

export default defineMock(({ handle, stream, emit, job, server }) => {
  const all = new Map([
    make('logs', 'Last lines of a container', 'docker logs --tail {{lines}} {{container}}', { purpose: 'Shows what a container wrote last.', used: ago(7200), blanks: [{ name: 'lines', kind: 'number', default: '100' }, { name: 'container', kind: 'container', label: 'Container' }] }),
    make('restart', 'Restart the worker', 'systemctl restart {{service}}', { visible: 'team', mine: false, by: 'Kim', released: true, blanks: [{ name: 'service', kind: 'choice', options: ['shop-worker', 'mail-worker'], default: 'shop-worker' }] }),
    make('import', 'Import prices', './import --key {{key}}', { blanks: [{ name: 'key', kind: 'secret' }], project: 'shop' }),
    make('space', 'Free space', 'df -h', { version: 2 }),
    make('apk', 'Update packages', 'apk upgrade', { elsewhere: true, system: 'alpine' }),
  ].map((s) => [s.id, s]));
  const versions = new Map<string, Snippet[]>([['space', [all.get('space')!, { ...all.get('space')!, command: 'df', version: 1, at: ago(9e5) }]]]);
  const removed = new Map<string, Snippet>();
  const runs: Run[] = [
    { id: 'run1', snippet: 'space', name: 'Free space', place: 'background', at: ago(4000), state: 'good', code: 0, ms: 40 },
    { id: 'run2', snippet: 'restart', name: 'Restart the worker', place: 'background', at: ago(9000), state: 'failed', code: 5, ms: 900 },
  ];
  const watchers = new Set<() => void>();
  let n = 0;
  const tell = () => watchers.forEach((f) => f());
  const find = (id: unknown) => server.need(all.get(String(id)));
  handle('snippets.list', ({ elsewhere }) => {
    const l = [...all.values()].sort((a, b) => a.name.localeCompare(b.name));
    return { snippets: l.filter((s) => elsewhere || !s.elsewhere), hidden: elsewhere ? 0 : l.filter((s) => s.elsewhere).length, system: 'debian', label: 'Debian', most: 500, terminal: true, release: true };
  });
  handle('snippets.get', ({ id }) => find(id));
  stream('snippets.watch', (_, s) => {
    let i = 0;
    const send = () => s.send({ n: ++i });
    watchers.add(send);
    send();
    return () => watchers.delete(send);
  });
  handle('snippets.suggest', ({ command }): Suggestion => {
    const path = /\s(\/srv\/\S+)/.exec(command)?.[1];
    return { name: command.split(' ').slice(0, 2).join(' '), command: path ? command.replace(path, '{{folder}}') : command, blanks: path ? [{ name: 'folder', kind: 'folder', default: path }] : [], ...judge(command), secret: secret.test(command), similar: [...all.values()].filter((s) => s.command.split(' ')[0] === command.split(' ')[0]).map((s) => ({ id: s.id, name: s.name })) };
  });
  handle('snippets.save', (i) => {
    const old = i.id ? find(i.id) : undefined;
    if (old && old.version !== i.version) throw fault('RBK-CHANGED', 'Somebody changed this snippet in the meantime.', { next: 'Load it again.', status: 409 });
    let command: string = i.command;
    const blanks: Blank[] = [...i.blanks];
    if (secret.test(command)) {
      if (!i.keep) throw fault('RBK-01-E1', 'This command contains a password.', { next: 'Move it to the secret store.', status: 409, data: { command: command.replace(secret, '$1{{password}}'), blanks, moves: true } });
      command = command.replace(secret, '$1{{password}}');
      blanks.push({ name: 'password', kind: 'secret' });
    }
    const bad = blanks.find((b) => b.kind === 'choice' && !b.options?.some((o) => o.trim()));
    if (bad) throw fault('RBK-BLANK', `“${bad.name}” has no values to choose from.`, { status: 422, data: { field: 'blanks' } });
    const s = make(old?.id ?? `s${++n}`, i.name, command, { ...old, purpose: i.purpose, command, blanks, visible: i.visible, project: i.project, version: (old?.version ?? 0) + 1, at: ago(0), released: false, kept: i.keep ? ['password'] : old?.kept ?? [], ...judge(command), ...(i.risk ? { risk: i.risk } : {}) });
    all.set(s.id, s);
    versions.set(s.id, [s, ...(versions.get(s.id) ?? (old ? [old] : []))]);
    tell();
    return s;
  });
  handle('snippets.remove', ({ id }) => { const s = find(id); all.delete(s.id); removed.set(s.id, s); tell(); return s; });
  handle('snippets.return', ({ id }) => { const s = server.need(removed.get(String(id))); removed.delete(s.id); all.set(s.id, s); tell(); return s; });
  handle('snippets.versions', ({ id }) => versions.get(find(id).id) ?? [find(id)]);
  handle('snippets.restore', ({ id, version }) => {
    const was = server.need(versions.get(String(id))?.find((v) => v.version === version));
    const s = { ...was, version: find(id).version + 1, at: ago(0), released: false };
    all.set(s.id, s);
    versions.get(s.id)!.unshift(s);
    tell();
    return s;
  });
  handle('snippets.release', ({ id, on }) => {
    const s = { ...find(id), released: !!on };
    if (on && s.visible === 'me') throw fault('RBK-PRIVATE', 'Nobody else can see this snippet.', { status: 409 });
    all.set(s.id, s);
    tell();
    return s;
  });
  const quoted = (v: string) => (/^[\w./:@%+=,-]+$/.test(v) ? v : `'${v.replace(/'/g, `'\\''`)}'`);
  const fill = (s: Snippet, given: Record<string, string>): FillOut => {
    const values = Object.fromEntries(s.blanks.filter((b) => b.kind !== 'secret').map((b) => [b.name, given[b.name] ?? b.default ?? '']));
    const empty = placesOf(s.command).find((x) => x in values && !values[x]);
    const line = s.command.replace(/\{\{(\w+)\}\}/g, (_, x: string) => (x in values ? quoted(values[x]!) : '••••••'));
    const special = Object.keys(values).filter((x) => /[;$`|&]/.test(values[x]!));
    const places: Place[] = s.blanks.some((b) => b.kind === 'secret') ? ['new', 'background'] : ['current', 'new', 'background'];
    return {
      snippet: s, values, secrets: s.blanks.filter((b) => b.kind === 'secret' && !s.kept.includes(b.name)).map((b) => b.name), places, place: places[0]!, production: s.id === 'restart',
      ...(empty ? { error: { code: 'RBK-VALUE', message: 'This value is missing.', status: 422, data: { field: `values.${empty}` } } } : { filled: { line, special, quotes: [] }, mark: `m:${line}` }),
      ...(special.length ? { notice: { code: 'RBK-SPECIAL', message: 'A value has characters that mean something to the shell. They are passed on as plain text.', status: 200 } } : {}),
    };
  };
  handle('snippets.fill', ({ id, values }) => fill(find(id), values ?? {}));
  handle('snippets.run', ({ id, values, mark, place }) => {
    const s = find(id);
    const f = fill(s, values ?? {});
    if (f.mark !== mark) throw fault('RBK-LOOK', 'The line is another one now.', { next: 'Look at it again.', status: 409 });
    const r: Run = { id: `n${++n}`, snippet: s.id, name: s.name, place, at: ago(0), state: 'running', code: 0, ms: 0 };
    runs.unshift(r);
    all.set(s.id, { ...s, used: ago(0) });
    const over = () => { Object.assign(r, { state: 'good', ms: 60 }); tell(); emit('snippet.run', { kind: 'snippet', id: s.id, name: s.name }); };
    if (place === 'background') {
      const j = job({ id: `snip-${r.id}`, kind: 'snippets.run', title: `“${s.name}”`, object: { kind: 'snippet', id: s.id, name: s.name }, step: 'Running the command', canStop: true, stopEffect: 'The command is ended. What it has done stays.' });
      setTimeout(() => { over(); job({ id: j.id, state: 'succeeded', step: 'Done', result: { code: 0 } }); }, server.delayMs * 4);
      return { run: r.id, result: true, job: j };
    }
    over();
    return { run: r.id, shell: 'shell1', result: false };
  });
  handle('snippets.runs', () => runs);
});
