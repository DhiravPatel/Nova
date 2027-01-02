import { defineMock, fault } from '@/mock';
import type { Aside, Author, Branch, Commit, Conflict, Diff, FileChange, Finds, Host, Pick, Point, Status } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();

/** One invented repository with three changes, and a provider that wants an access token. */
export default defineMock(({ handle, emit, job }) => {
  let author: Author = { name: '', email: '' };
  let repo = true;
  let files: FileChange[] = [
    { path: 'src/pages/index.astro', kind: 'modified', size: 2140 },
    { path: 'src/config.ts', kind: 'new', size: 310 },
    { path: 'public/old-logo.svg', kind: 'deleted' },
  ];
  let commits: Commit[] = ['Show opening hours', 'Add contact form', 'First version'].map((subject, i) => ({
    id: `${i}a4f0c1d2e3b4a5968778695a4b3c2d1e0f9a8b${i}`, short: `${i}a4f0c1`, parents: [], author: 'Robin Example', email: 'robin@example.org', at: ago(60 + i * 1500), subject, names: i === 0 ? ['main'] : i === 1 ? ['origin/main'] : [],
  }));
  let points: Point[] = [];
  let ahead = 1;
  let behind = 2;
  let n = 0;
  let current = 'main';
  let open = false;
  let asides: Aside[] = [{ id: 'a1', at: ago(90 * 1440), name: 'Half-finished menu', branch: 'menu', gone: true, old: true, files: ['src/menu.ts'], total: 1 }];
  const changed = () => emit('git.commit.created', { kind: 'repository', id: '/home/robin/projects/website', name: 'website' });
  const status = (): Status => ({
    branch: current, ...(open && { doing: 'merge', open: files.filter((f) => f.kind === 'conflict').length }), aside: asides.length, head: commits[0]?.id ?? '', subject: commits[0]?.subject, upstream: 'origin/main', remote: 'origin', ahead, behind, unsent: ahead, files, total: files.length, heaps: [], modeOnly: 0,
    shallow: false, trusted: true, checks: ['pre-commit'], version: String(files.length), dir: '/home/robin/projects/website', project: 'website', name: 'website', onTop: false, fetchMinutes: 0,
  });
  const diffs: Record<string, Diff> = {
    'src/pages/index.astro': { path: 'src/pages/index.astro', version: 'v1', hunks: [
      { old: 3, new: 3, about: 'const title', lines: [{ k: ' ', t: 'const title = "Bakery";', o: 3, n: 3 }, { k: '-', t: 'const open = "8 to 17";', o: 4 }, { k: '+', t: 'const open = "7 to 18";', n: 4 }, { k: ' ', t: '---', o: 5, n: 5 }] },
      { old: 20, new: 20, lines: [{ k: ' ', t: '<main>', o: 20, n: 20 }, { k: '+', t: '  <p>Closed on Mondays.</p>', n: 21 }] },
    ] },
    'src/config.ts': { path: 'src/config.ts', version: 'v1', hunks: [{ old: 0, new: 1, lines: [{ k: '+', t: 'export const key = "AKIA…";', n: 1 }] }] },
    'public/old-logo.svg': { path: 'public/old-logo.svg', version: 'v1', hunks: [{ old: 1, new: 0, lines: [{ k: '-', t: '<svg/>', o: 1 }] }] },
  };
  handle('git.status', () => {
    if (!repo) throw fault('GIT-NO-REPOSITORY', 'This folder is not under version control.', { status: 404 });
    return status();
  });
  handle('git.init', () => { repo = true; return { commit: '', short: '', subject: '', branch: 'main', files: 0, warnings: [] }; });
  handle('git.diff', (i) => diffs[String((i as { path: string }).path)] ?? { path: '', hunks: [], version: 'v1' });
  handle('git.history', (i) => {
    const q = String((i as { search?: string }).search ?? '').toLowerCase();
    return { commits: commits.filter((c) => c.subject.toLowerCase().includes(q)), more: false, short: false, released: commits[1] ? { [commits[1].id]: 'live' } : {} };
  });
  handle('git.commit.files', () => [{ path: 'src/pages/index.astro', kind: 'modified' }]);
  handle('git.author', () => author);
  handle('git.author.set', (i) => (author = { ...(i as Author), set: true }));
  handle('git.commit', (input) => {
    const i = input as { all?: boolean; files?: Pick[]; message: string; harmless?: string[]; reason?: string };
    if (!author.name) throw fault('GIT-04-E2', 'Git does not know yet who you are.', { next: 'Enter a name and an email address.' });
    const paths = i.all ? files.map((f) => f.path) : (i.files ?? []).map((f) => f.path);
    if (i.harmless?.length && !i.reason) throw fault('INVALID', 'Say why it is harmless.', { status: 400, data: { field: 'reason' } });
    if (paths.includes('src/config.ts') && !i.harmless?.includes('m1')) {
      throw fault('GIT-04-E1', 'These files seem to contain secrets.', { data: { findings: [{ path: 'src/config.ts', line: 1, kind: 'aws-key', mark: 'm1', sure: true }] } });
    }
    const part = new Set((i.files ?? []).filter((f) => f.part).map((f) => f.path));
    files = files.filter((f) => !paths.includes(f.path) || part.has(f.path));
    const id = `f${++n}b2c3d4e5f60718293a4b5c6d7e8f9012345678`;
    commits = [{ id, short: id.slice(0, 7), parents: [], author: author.name, email: author.email, at: ago(0), subject: i.message.split('\n')[0]!, names: ['main'] }, ...commits];
    ahead++;
    changed();
    return { commit: id, short: id.slice(0, 7), subject: i.message, branch: 'main', files: paths.length, warnings: [] };
  });
  handle('git.commit.undo', () => { const [c] = commits; commits = commits.slice(1); ahead--; changed(); return c; });
  handle('git.discard', (i) => {
    const gone = (i as { files: Pick[] }).files.map((f) => f.path);
    const back = files.filter((f) => gone.includes(f.path));
    files = files.filter((f) => !gone.includes(f.path));
    points = [{ id: `p${++n}`, at: ago(0), why: 'discard', branch: 'main', head: '', paths: back.map((f) => f.path) }, ...points];
    changed();
    return { point: points[0]!.id, files: gone.length };
  });
  handle('git.points', () => points);
  handle('git.restore', (i) => {
    const p = points.find((x) => x.id === (i as { point: string }).point);
    files = [...files, ...(p?.paths ?? []).map((path): FileChange => ({ path, kind: 'modified' }))];
    changed();
    return { files: p?.paths.length ?? 0 };
  });
  handle('git.ignore', (i) => { files = files.filter((f) => f.path !== (i as { path: string }).path); return {}; });
  handle('git.ignore.modes', () => ({}));
  handle('git.fetch', () => ({}));
  handle('git.keys', () => []);
  const need = (i: unknown) => {
    const a = (i as { access?: { secret?: string } }).access;
    if (a?.secret !== 'good') throw fault('GIT-01-E1', 'github.com asks who you are.', { data: { host: 'github.com', need: 'password', user: '', wrong: !!a } });
  };
  handle('git.receive', () => { const count = behind; behind = 0; return job({ id: `git${++n}`, kind: 'git.receive', title: 'Receive website', state: 'succeeded', result: { count, target: 'origin/main' } }); });
  handle('git.send', (i) => { need(i); const count = ahead; ahead = 0; return job({ id: `git${++n}`, kind: 'git.send', title: 'Send website', state: 'succeeded', result: { count, target: 'origin/main' } }); });
  handle('git.clone', (i) => {
    if (String((i as { address: string }).address).startsWith('git@') && !known) throw fault('GIT-01-E2', 'This server does not know github.com yet.', { data: { host: 'github.com', user: 'git' } });
    return job({ id: `git${++n}`, kind: 'git.clone', title: 'Fetch shop', state: 'succeeded', result: { path: '/home/robin/projects/shop', address: { url: '', kind: 'https', host: 'github.com', path: 'robin/shop', name: 'shop' }, branch: 'main', empty: false, modules: [], left: [], large: [], largeCount: 0, largeBytes: 0 } });
  });
  let known = false;
  handle('git.host', () => ({ host: 'github.com', keys: [{ type: 'ED25519', fingerprint: 'SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU' }] }));
  handle('git.host.trust', () => { known = true; return {}; });
  // Branches, and what happens when two of them meet.
  let branches: Branch[] = [
    { name: 'main', commit: commits[0]!.id, at: ago(60), author: 'Robin Example', subject: 'Show opening hours', current: true, main: true, upstream: 'origin/main', ahead: 0, behind: 0, counted: true },
    { name: 'contact-form', commit: commits[1]!.id, at: ago(300), author: 'Alex Example', subject: 'Check the email address', ahead: 2, behind: 1, counted: true },
    { name: 'old-footer', commit: commits[2]!.id, at: ago(9000), author: 'Robin Example', subject: 'New footer', ahead: 0, behind: 3, counted: true, merged: true },
    { name: 'origin/menu', commit: commits[2]!.id, at: ago(4000), author: 'Alex Example', subject: 'Menu with pictures', there: true, ahead: 1, behind: 3, counted: true },
  ];
  handle('git.branches', (i) => {
    const q = String((i as { search?: string }).search ?? '');
    const l = branches.filter((b) => b.name.includes(q)).map((b) => ({ ...b, current: b.name === current }));
    return { branches: l, total: l.length, all: branches.length, main: 'main', current, merged: branches.filter((b) => b.merged).map((b) => b.name) };
  });
  handle('git.branches.compare', (i) => ({ with: 'main', base: '', commit: '', ahead: 2, behind: 1, mine: commits.slice(0, 1), theirs: [], files: [{ path: 'src/pages/contact.astro', kind: 'added' }], ...(i as object) }));
  handle('git.branches.switch', (input) => {
    const i = input as { branch: string; new?: boolean; changes?: string; anyway?: boolean };
    if (i.new && /\s/.test(i.branch)) throw fault('GIT-06-E1', 'This name does not work for a branch.', { data: { suggestion: i.branch.trim().replaceAll(/\s+/g, '-').toLowerCase() } });
    if (!i.new && !i.anyway) throw fault('GIT-06-E2', '“website” is running from this folder.', { data: { programs: ['website'] } });
    const before = current;
    if (i.new) branches = [...branches, { name: i.branch, commit: commits[0]!.id, at: ago(0), author: 'Robin Example', subject: commits[0]!.subject, ahead: 0, behind: 0, counted: true }];
    current = i.branch;
    changed();
    return { before, branch: current, waiting: 0, lists: [], ...(i.changes === 'aside' && files.length && { aside: 'Before ' + i.branch }) };
  });
  handle('git.branches.rename', (i) => { const x = i as { branch: string; name: string }; branches = branches.map((b) => (b.name === x.branch ? { ...b, name: x.name } : b)); changed(); return {}; });
  handle('git.branches.remove', (i) => { const gone = (i as { branches: string[] }).branches; branches = branches.filter((b) => !gone.includes(b.name)); changed(); return { points: gone.map((g) => `p-${g}`) }; });
  handle('git.copies.create', (i) => ({ dir: `/home/robin/projects/website-${(i as { branch: string }).branch}`, branch: (i as { branch: string }).branch }));
  handle('git.copies.remove', () => ({}));
  handle('git.combine.look', (i) => { const branch = (i as { branch: string }).branch; return { branch, into: current, commits: commits.slice(0, 2), count: 2, mine: 1, conflicts: ['src/config.ts'], known: true, unsaved: 0, sent: false }; });
  handle('git.combine', () => {
    open = true;
    files = [{ path: 'src/config.ts', kind: 'conflict' }];
    changed();
    return job({ id: `git${++n}`, kind: 'git.combine', title: 'Combine website', state: 'succeeded', result: { before: '', commit: '', branch: current, count: 2, open: 1, solved: 0, locks: [] } });
  });
  handle('git.conflict', (): Conflict => ({
    path: 'src/config.ts', kind: 'text', version: 'c1', total: 1, left: 1, mine: { name: current, author: 'Robin Example', at: ago(60), subject: 'Show opening hours' }, theirs: { name: 'contact-form', author: 'Alex Example', at: ago(300), subject: 'Check the email address' },
    sections: [{ n: 0, same: 'export const name = "Bakery";\n' }, { n: 1, mine: 'export const open = 7;\n', base: 'export const open = 8;\n', theirs: 'export const open = 6;\n' }, { n: 0, same: 'export const close = 18;\n' }],
  }));
  handle('git.conflict.solve', () => { files = [{ path: 'src/config.ts', kind: 'modified' }]; changed(); return { left: [] }; });
  handle('git.conflict.reopen', () => { files = [{ path: 'src/config.ts', kind: 'conflict' }]; changed(); return {}; });
  handle('git.combine.finish', () => { open = false; files = []; changed(); return job({ id: `git${++n}`, kind: 'git.combine.finish', title: 'Finish website', state: 'succeeded', result: { before: '', commit: 'x', branch: current, count: 2, open: 0, solved: 1, locks: [], check: 'passed' } }); });
  handle('git.combine.cancel', () => { open = false; files = []; changed(); return { point: 'p1' }; });
  // Put aside
  handle('git.asides', () => asides);
  handle('git.asides.files', () => [{ path: 'src/menu.ts', kind: 'modified' }]);
  handle('git.asides.diff', () => diffs['src/config.ts']);
  handle('git.asides.put', (i) => { const a: Aside = { id: `a${++n}`, at: ago(0), name: (i as { name?: string }).name ?? '', branch: current, files: files.map((f) => f.path), total: files.length }; asides = [a, ...asides]; files = []; changed(); return a; });
  handle('git.asides.bring', (i) => {
    const x = i as { id: string; conflicts?: boolean };
    if (x.id === 'a1' && !x.conflicts) throw fault('GIT-08-E1', 'These changes do not fit the present files.', { data: { files: ['src/menu.ts'] } });
    const a = asides.find((y) => y.id === x.id);
    files = (a?.files ?? []).map((path) => ({ path, kind: x.conflicts ? 'conflict' : 'modified' }));
    if (!x.conflicts) asides = asides.filter((y) => y !== a);
    changed();
    return { files: a?.total ?? 0, conflicts: x.conflicts ? a?.files ?? [] : [], kept: !!x.conflicts };
  });
  handle('git.asides.remove', (i) => { asides = asides.filter((a) => a.id !== (i as { id: string }).id); changed(); return { point: 'p1', files: 1 }; });
  // The past
  handle('git.origin', () => ({ blocks: [{ line: 1, count: 2, commit: commits[1]!.id, was: 1, path: 'src/config.ts' }, { line: 3, count: 1, commit: '', was: 3, path: 'src/config.ts' }], commits: { [commits[1]!.id]: commits[1]! }, lines: ['export const name = "Bakery";', 'export const open = 8;', '// new'], skipped: 0, short: false, cut: false }));
  handle('git.origin.skip', () => ({}));
  handle('git.file.then', (i) => ({ path: (i as { path: string }).path, text: 'const open = 8;\n', size: 16, binary: false, cut: false }));
  handle('git.deepen', () => job({ id: `git${++n}`, kind: 'git.deepen', title: 'Older commits', state: 'succeeded', result: {} }));
  handle('git.undo.look', (i) => { const x = i as { what: string }; return { way: x.what === 'last' ? 'take-back' : x.what === 'file' ? 'file' : x.what === 'since' ? 'state' : 'reverse', commit: commits[0], count: 1, sent: x.what === 'commit', files: [{ path: 'src/pages/index.astro', kind: 'modified' }], message: 'Reverse “Show opening hours”', conflicts: [], known: true }; });
  handle('git.undo', () => { changed(); return { way: 'reverse', point: 'p1', files: 1, open: 0 }; });
  handle('git.formers', () => [{ ...commits[0]!, what: 'commit', when: ago(5), lost: true }]);
  // What stays out
  handle('git.ignore.look', (i) => {
    const own = (i as { entries?: string[] }).entries;
    const one = (entry: string, recorded = 0, important: string[] = []) => ({ entry, stack: 'node', matches: recorded || 3, some: ['dist/index.html'], recorded, in: recorded ? ['dist/index.html'] : [], important });
    return { stacks: ['node'], entries: own ? own.map((e) => one(e, 0, e === '*.json' ? ['package.json'] : [])) : [one('node_modules/'), one('dist/', 2)], list: '*.log\n', personal: '', lists: ['.gitignore'] };
  });
  handle('git.ignore.set', (i) => {
    const x = i as { add?: string[]; remove?: string[]; anyway?: boolean };
    if (x.add?.includes('*.json') && !x.anyway) throw fault('GIT-16-E1', '“*.json” would also ignore package.json.', { next: 'Use a narrower entry.' });
    return { added: x.add ?? [], removed: x.remove ?? [], dropped: 0 };
  });
  handle('git.ignore.why', () => ({ ignored: true, list: '.gitignore', line: 1, entry: '*.log', recorded: false }));
  // Secrets
  let finds: Finds = { at: '', findings: [], commits: 0, full: false, whole: true, harmless: [], strict: 'warn' };
  handle('git.finds', () => finds);
  handle('git.finds.scan', () => {
    finds = { ...finds, at: ago(0), commits: 3, full: true, findings: [{ path: 'src/config.ts', line: 1, kind: 'aws-key', mark: 'm1', sure: true, now: true, sent: true, commit: commits[1]!.id, at: ago(300) }] };
    return job({ id: `git${++n}`, kind: 'git.finds.scan', title: 'Look for secrets', state: 'succeeded', result: finds });
  });
  handle('git.finds.harmless', (input) => {
    const i = input as { marks: string[]; reason?: string; off?: boolean };
    finds = i.off ? { ...finds, harmless: [] } : { ...finds, findings: [], harmless: i.marks.map((mark) => ({ mark, path: 'src/config.ts', kind: 'aws-key', reason: i.reason ?? '', person: 'Robin Example', at: ago(0) })) };
    return finds;
  });
  handle('git.finds.move', (i) => { finds = { ...finds, findings: [] }; return { reference: `process.env.${(i as { name: string }).name}`, line: 1, secret: (i as { name: string }).name }; });
  // Connections
  let hosts: Host[] = [];
  handle('git.hosts', () => hosts);
  handle('git.hosts.begin', (input) => {
    const i = input as { kind: Host['kind']; write?: boolean };
    const h: Host = { id: `h${++n}`, host: 'github.com', kind: i.kind, state: 'pending', service: 'github', write: !!i.write, name: '', mine: true, repository: 'robin/website', ownCA: false, createdAt: ago(0), branches: 0, page: 'https://github.com/robin/website/settings/keys/new',
      ...(i.kind !== 'token' && i.kind !== 'app' && { public: 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample nova', fingerprint: 'SHA256:+DiY3wvvV6TuJJhbpZisF' }), ...(i.kind === 'app' && { code: 'WDJB-MJHT', everySeconds: 5 }) };
    hosts = [h, ...hosts];
    return h;
  });
  const upd = (i: unknown, p: Partial<Host>) => { hosts = hosts.map((h) => (h.id === (i as { id: string }).id ? { ...h, ...p } : h)); return hosts.find((h) => h.id === (i as { id: string }).id); };
  handle('git.hosts.test', (i) => upd(i, { state: 'ready', branches: 4, testedAt: ago(0) }));
  handle('git.hosts.remove', (i) => upd(i, { state: 'removed', removedAt: ago(0) }));
  const gone = (i: unknown) => { hosts = hosts.filter((h) => h.id !== (i as { id: string }).id); return {}; };
  handle('git.hosts.cancel', gone);
  handle('git.hosts.done', gone);
});
