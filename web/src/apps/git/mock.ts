import { defineMock, fault } from '@/mock';
import type { Author, Commit, Diff, FileChange, Pick, Point, Status } from './types.ts';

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
  const changed = () => emit('git.commit.created', { kind: 'repository', id: '/home/robin/projects/website', name: 'website' });
  const status = (): Status => ({
    branch: 'main', head: commits[0]?.id ?? '', subject: commits[0]?.subject, upstream: 'origin/main', remote: 'origin', ahead, behind, unsent: ahead, files, total: files.length, heaps: [], modeOnly: 0,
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
    return { commits: commits.filter((c) => c.subject.toLowerCase().includes(q)), more: false };
  });
  handle('git.commit.files', () => [{ path: 'src/pages/index.astro', kind: 'modified' }]);
  handle('git.author', () => author);
  handle('git.author.set', (i) => (author = { ...(i as Author), set: true }));
  handle('git.commit', (input) => {
    const i = input as { all?: boolean; files?: Pick[]; message: string; harmless?: string[] };
    if (!author.name) throw fault('GIT-04-E2', 'Git does not know yet who you are.', { next: 'Enter a name and an email address.' });
    const paths = i.all ? files.map((f) => f.path) : (i.files ?? []).map((f) => f.path);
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
});
