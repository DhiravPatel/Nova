import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * RUN-04, 05, 06 and 08 on an installed package. It expects a server nobody has claimed, the account "robin" and the internet:
 * Python comes from its official source, and osv.dev is asked about one public package.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(900_000);

const robin = (cmd: string, input = '') => on(`sudo -u robin -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);
interface Env { state: string; place: string; path: string }
interface Needs { needs: { lang: string; use?: string; get?: string }[]; env?: Env }
interface Usage { items: { kind: string; id: string; state: string; users: { kind: string; name: string }[] }[]; trash: { id: string; name: string }[] }
const code = (r: Promise<unknown>) => r.then(() => '', (e: Error) => e.message);

async function project(page: Page, dir: string, files: Record<string, string>): Promise<string> {
  robin(`mkdir -p ~/projects/${dir}`);
  for (const [name, text] of Object.entries(files)) robin(`cat > ~/projects/${dir}/${name}`, text);
  const { projects } = await wish<{ projects: string[] }>(page, 'projects.import', { source: 'folder', dir: `/home/robin/projects/${dir}`, trusted: true });
  return projects[0]!;
}

test('environments, unused versions, support and weaknesses', async ({ browser }) => {
  const page = await claimed(browser);
  const id = await project(page, 'nv-run', { 'requirements.txt': 'jinja2==2.10\n', 'main.py': 'print("hello")\n', '.python-version': '3.12\n' });
  let n = await wish<Needs>(page, 'projects.runtimes', { project: id });
  const need = n.needs.find((x) => x.lang === 'python')!;
  if (!need.use) await job(page, 'runtimes.install', { lang: 'python', version: need.get });

  // RUN-04: made, kept out of Git, and made anew after a copy.
  const began = Date.now();
  await job(page, 'projects.environment.make', { project: id });
  console.log(`environment with packages after ${Date.now() - began} ms`);
  n = await wish<Needs>(page, 'projects.runtimes', { project: id });
  expect(n.env).toMatchObject({ state: 'ok', place: 'inside', path: '/home/robin/projects/nv-run/.venv' });
  expect(robin('cd ~/projects/nv-run && git init -q . && git status --short --ignored').includes('!! .venv/')).toBe(true);
  expect(robin('cd ~/projects/nv-run && .venv/bin/python -c "from importlib.metadata import version; print(version(\'jinja2\'))"').trim()).toBe('2.10');
  robin('mv ~/projects/nv-run/.venv ~/projects/nv-run/x && mkdir ~/projects/nv-run/.venv && cp -r ~/projects/nv-run/x/. ~/projects/nv-run/.venv/ && sed -i "s#/home/robin#/home/other#" ~/projects/nv-run/.venv/pyvenv.cfg && rm -r ~/projects/nv-run/x');
  n = await wish<Needs>(page, 'projects.runtimes', { project: id });
  expect(['broken', 'foreign']).toContain(n.env!.state);
  await job(page, 'projects.environment.make', { project: id, place: 'central' });
  expect(robin('readlink ~/projects/nv-run/.venv')).toContain('/nova/envs/');

  // RUN-06: a version that a service names stays; an unused one goes to the trash and comes back.
  const use = (await wish<Needs>(page, 'projects.runtimes', { project: id })).needs.find((x) => x.lang === 'python')!.use!;
  const since = Date.now();
  const usage = await wish<Usage>(page, 'runtimes.unused', {});
  expect(Date.now() - since).toBeLessThan(10_000);
  expect(usage.items.find((i) => i.id === `python ${use}`)!.users[0]).toMatchObject({ kind: 'project', name: 'nv-run' });
  expect(await code(wish(page, 'runtimes.unused.remove', { items: [{ kind: 'version', id: `python ${use}` }] }))).toContain('RUN-06-E1');
  await job(page, 'runtimes.install', { lang: 'python', version: '3.13.9' }).catch(() => undefined); // may no longer be offered
  const spare = (await wish<Usage>(page, 'runtimes.unused', {})).items.find((i) => i.kind === 'version' && i.users.length === 0);
  if (spare) {
    const [, version] = spare.id.split(' ');
    robin(`mkdir -p ~/.config/systemd/user && cat > ~/.config/systemd/user/reports.service`, `[Service]\nExecStart=/home/robin/.local/share/nova/runtimes/python/${version}/bin/python3 -V\n`);
    expect(await code(wish(page, 'runtimes.unused.remove', { items: [spare] }))).toContain('reports');
    robin('rm ~/.config/systemd/user/reports.service');
    const { items } = await wish<{ items: { id: string }[] }>(page, 'runtimes.unused.remove', { items: [spare] });
    await wish(page, 'runtimes.trash.return', { id: items[0]!.id });
    expect((await wish<Usage>(page, 'runtimes.unused', {})).items.some((i) => i.id === spare.id)).toBe(true);
  }

  // RUN-05: the calendar that ships, then the official one.
  const shipped = await wish<{ origin: string; lines: { line: string; projects: { name: string }[] }[] }>(page, 'runtimes.support', {});
  expect(shipped.origin).toBe('nova');
  expect(shipped.lines.some((l) => l.projects.some((p) => p.name === 'nv-run'))).toBe(true);
  await wish(page, 'runtimes.calendar.update', {});
  expect((await wish<{ origin: string }>(page, 'runtimes.support', {})).origin).toBe('official');

  // RUN-08: jinja2 2.10 has known weaknesses; the branch leaves the folder as it is.
  await job(page, 'projects.weaknesses.check', { project: id });
  const r = await wish<{ list: { id: string; name: string; version: string; file: string; to?: string; branch: boolean }[] }>(page, 'projects.weaknesses', { project: id });
  const w = r.list.find((x) => x.name === 'jinja2' && x.to)!;
  expect(w.branch).toBe(true);
  robin('cd ~/projects/nv-run && git add -A && git -c user.name=Robin -c user.email=robin@trial.example commit -q -m first');
  const { branch } = await job<{ branch: string }>(page, 'projects.weaknesses.branch', { project: id, weakness: w.id, package: w.name, version: w.version, file: w.file });
  expect(robin(`cd ~/projects/nv-run && git show ${branch}:requirements.txt`).trim()).toBe(`jinja2==${w.to}`);
  expect(robin('cat ~/projects/nv-run/requirements.txt').trim()).toBe('jinja2==2.10');

  await page.goto(`${url}/#/projects?project=${id}&tab=dependencies`);
  await expect(page.getByText('Known weaknesses')).toBeVisible();
  await expect(page.getByText(/only the names and versions of packages/)).toBeVisible();
});
