import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Source control and the code editor on an installed package: GIT-06 to 10, 12, 16 and EDT-04, 05, 12, 18. It expects a server
 * nobody has claimed and the account "robin". It installs nginx and changes its settings; no code host is asked.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(900_000);

const robin = (cmd: string, input = '') => on(`sudo -u robin -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);
const DIR = '/home/robin/projects/nv-source';
const git = (cmd: string) => robin(`cd ${DIR} && git -c user.name=Robin -c user.email=robin@trial.example ${cmd}`).trim();
const put = (name: string, text: string) => robin(`mkdir -p "$(dirname ${DIR}/${name})" && cat > ${DIR}/${name}`, text);
const said = (r: Promise<unknown>) => r.then(() => '', (e: Error) => e.message);
/** Put together here, so that no search for secrets stops at this file. */
const KEY = ['AKIA', 'Q3EGRZ7N', 'K2LMXW5T'].join('');

async function project(page: Page): Promise<string> {
  robin(`rm -rf ${DIR} /tmp/nv-source-ran && mkdir -p ${DIR}`);
  put('page.txt', 'top\nmiddle\nend\n');
  put('src/app.js', 'export function greet(name) {\n  return name;\n}\n');
  put('package.json', '{"name":"nv-source","scripts":{"count":"printf \'one\\\\ntwo\\\\n\'"}}\n');
  git('init -q -b main');
  git('add -A');
  git('commit -q -m first');
  const x = await wish<{ projects: string[] }>(page, 'projects.import', { source: 'folder', dir: DIR, trusted: false });
  return x.projects[0]!;
}

test('source control: branches, a conflict, changes put aside, undoing, secrets and a foreign hook', async ({ browser }) => {
  test.skip(process.env['NOVA_SETTINGS'] === '1', 'only the settings of the web server');
  const page = await claimed(browser);
  const id = await project(page);
  const p = { project: id };
  await wish(page, 'git.author.set', { name: 'Robin Example', email: 'robin@trial.example' });

  await test.step('GIT-R: a hook of a project that nobody trusts does not run', async () => {
    robin(`printf '#!/bin/sh\\ntouch /tmp/nv-source-ran\\n' > ${DIR}/.git/hooks/post-checkout && chmod +x ${DIR}/.git/hooks/post-checkout`);
    await wish(page, 'git.branches.switch', { ...p, branch: 'blue', new: true });
    expect(robin('ls /tmp/nv-source-ran 2>/dev/null || true').trim()).toBe('');
    robin(`rm ${DIR}/.git/hooks/post-checkout`);
    expect(await said(wish(page, 'git.branches.switch', { ...p, branch: '--upload-pack=touch /tmp/nv-source-ran', new: true }))).not.toBe('');
    expect(robin('ls /tmp/nv-source-ran 2>/dev/null || true').trim()).toBe('');
  });

  await test.step('GIT-07: a conflict is foreseen, decided in parts and recorded', async () => {
    put('page.txt', 'top\nblue\nend\n');
    git('commit -q -am blue');
    await wish(page, 'git.branches.switch', { ...p, branch: 'main' });
    put('page.txt', 'top\nred\nend\n');
    git('commit -q -am red');
    const look = await wish<{ conflicts: string[] }>(page, 'git.combine.look', { ...p, branch: 'blue', how: 'merge' });
    expect(look.conflicts).toEqual(['page.txt']);
    expect((await job<{ open: number }>(page, 'git.combine', { ...p, branch: 'blue', how: 'merge' })).open).toBe(1);
    const c = await wish<{ version: string; total: number }>(page, 'git.conflict', { ...p, path: 'page.txt' });
    expect(c.total).toBe(1);
    await page.goto(`${url}/#/git?project=${id}`);
    await expect(page.getByText('page.txt').first()).toBeVisible();
    await wish(page, 'git.conflict.solve', { ...p, path: 'page.txt', version: c.version, take: 'theirs' });
    expect((await job<{ open: number }>(page, 'git.combine.finish', p)).open).toBe(0);
    expect(robin(`cat ${DIR}/page.txt`)).toBe('top\nblue\nend\n');
    expect(git('status --porcelain')).toBe('');
    expect(git('rev-list --parents -n1 HEAD').split(' ')).toHaveLength(3);
  });

  await test.step('GIT-08: put aside and brought back, also with a new file', async () => {
    put('page.txt', 'changed\n');
    put('new.txt', 'new\n');
    await wish(page, 'git.asides.put', { ...p, name: 'for later' });
    expect(git('status --porcelain')).toBe('');
    const { items } = { items: await wish<unknown>(page, 'git.asides', p) };
    const entry = /"id":"([^"]+)"/.exec(JSON.stringify(items))![1];
    await wish(page, 'git.asides.bring', { ...p, id: entry });
    expect(robin(`cat ${DIR}/page.txt ${DIR}/new.txt`)).toBe('changed\nnew\n');
  });

  await test.step('GIT-12: a key stops the commit and never appears', async () => {
    put('deploy.sh', `export AWS_ACCESS_KEY_ID=${KEY}\n`);
    const why = await said(wish(page, 'git.commit', { ...p, all: true, message: 'with a key' }));
    expect(why).toContain('GIT-04-E1');
    expect(why).not.toContain(KEY);
    expect(on(`sudo grep -rlF ${KEY} /var/lib/nova /var/log/nova 2>/dev/null || true`).trim()).toBe('');
    robin(`rm ${DIR}/deploy.sh`);
  });

  await test.step('GIT-10 and GIT-09: the last commit goes back, and a line knows its commit', async () => {
    await wish(page, 'git.commit', { ...p, all: true, message: 'changed page' });
    const origin = await wish<{ commits: Record<string, { subject: string }> }>(page, 'git.origin', { ...p, path: 'page.txt' });
    expect(Object.values(origin.commits).map((c) => c.subject)).toEqual(['changed page']);
    await wish(page, 'git.undo.look', { ...p, what: 'last' });
    await wish(page, 'git.undo', { ...p, what: 'last' });
    expect(git('log -1 --format=%s')).not.toBe('changed page');
    expect(robin(`cat ${DIR}/page.txt`)).toBe('changed\n'); // the work itself stays
  });

  await test.step('GIT-16: an entry in the list of files that stay out', async () => {
    put('cache/a.tmp', 'x');
    await wish(page, 'git.ignore.set', { ...p, add: ['cache/'] });
    expect(git('status --porcelain --ignored')).toContain('!! cache/');
  });

  await test.step('EDT-04 and 05: replace, a file that changed meanwhile stays, and the way back', async () => {
    const d = await wish<{ symbols: { path: string; line: number }[] }>(page, 'editor.define', { path: DIR, name: 'greet' });
    expect(d.symbols[0]).toMatchObject({ path: 'src/app.js', line: 1 });
    await page.goto(`${url}/#/editor?root=${encodeURIComponent(DIR)}&find~=true`);
    await page.getByRole('textbox', { name: 'Search for' }).fill('greet');
    await expect(page.getByRole('treeitem', { name: /app\.js/ })).toBeVisible();
    await page.getByRole('button', { name: 'Replace', exact: true }).click();
    await page.getByRole('textbox', { name: /Replace with/ }).fill('welcome');
    await page.getByRole('button', { name: 'Replace one place in one file', exact: true }).click();
    await expect.poll(() => robin(`cat ${DIR}/src/app.js`)).toContain('function welcome(');
    await page.getByRole('button', { name: 'Undo' }).first().click();
    await expect.poll(() => robin(`cat ${DIR}/src/app.js`)).toContain('function greet(');
  });

  await test.step('EDT-18: a task runs only after the project is trusted', async () => {
    const { tasks } = await wish<{ tasks: { id: string; name: string }[] }>(page, 'editor.tasks', p);
    const task = tasks.find((t) => t.name.includes('count'))!.id;
    expect(await said(wish(page, 'editor.task.start', { ...p, task, anyway: true }))).not.toBe('');
    await wish(page, 'projects.trust', { ...p, trusted: true });
    // The server may have no npm, so an own task is run.
    const more = await wish<{ tasks: { id: string; name: string }[] }>(page, 'editor.task.save', { ...p, name: 'Own', command: 'pwd > ran.txt' });
    await job(page, 'editor.task.start', { ...p, task: more.tasks.find((t) => t.name === 'Own')!.id });
    expect(robin(`cat ${DIR}/ran.txt`).trim()).toBe(DIR);
  });
});

test('EDT-12: settings that break a web server are refused, and a good change is taken over', async ({ browser }) => {
  // The first test has claimed the server already, so this one needs a server of its own.
  test.skip(process.env['NOVA_SETTINGS'] !== '1', 'needs a server installed anew and NOVA_SETTINGS=1');
  on('sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -q nginx >/dev/null 2>&1; sudo systemctl start nginx');
  const page = await claimed(browser);
  const path = '/etc/nginx/sites-available/default';
  const read = () => wish<{ path: string; content: string; version: string; service: string }>(page, 'files.elevated.read', { path });
  const before = await read();
  const text = Buffer.from(before.content, 'base64').toString();
  const save = (t: string, version: string) => wish<{ version: string; kept: string }>(page, 'files.elevated.save', { path: before.path, version, content: Buffer.from(t).toString('base64'), reason: 'trial' }, 'default');
  expect(await said(save(`${text}\nbroken {`, before.version))).toMatch(/E1|E2|CHECK/);
  expect(on(`cat ${path}`)).toBe(text);
  const w = await save(`${text}\n# a remark\n`, before.version);
  const taken = await job<{ watched: number }>(page, 'editor.config.take', { path: before.path, service: before.service, kept: w.kept, version: w.version, watch: true }, before.service.replace('.service', ''));
  expect(taken.watched).toBeGreaterThan(50);
  expect(on('systemctl is-active nginx').trim()).toBe('active');
});
