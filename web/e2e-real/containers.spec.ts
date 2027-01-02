import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Containers on an installed package: CTR-02, 05, 08 to 14, 16 to 22, 24 and 25.
 * It expects a server nobody has claimed, without a container engine, with a way to the registries, and the account "robin".
 * NOVA_ENGINE chooses docker (standard) or podman, which needs a system that brings version 5 (Debian 13, not Ubuntu 24.04). The engine is installed first and removed last.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.describe.configure({ mode: 'serial', timeout: 900_000 });

const kind = process.env['NOVA_ENGINE'] ?? 'docker';
const name = kind === 'docker' ? 'Docker' : 'Podman';
const image = 'docker.io/library/nginx:1.29-alpine';
interface Ref { engine: string; id: string; name: string }
interface Row extends Ref { state: string; status: string; memoryLimit?: number; ports: { port?: number; inside: number }[] }

const rows = async (page: Page) => (await wish<{ rows: Row[] }>(page, 'containers.list', {})).rows;
const plan = (more: object = {}) => ({
  name: 'ctr-test-web', image, variables: [{ name: 'GREETING', value: 'hello' }], ports: [{ inside: 80, protocol: 'tcp', reach: 'server', port: 47980 }], mounts: [{ kind: 'volume', source: 'ctr-test-html', target: '/usr/share/nginx/html' }],
  networks: [], memory: 64 * 2 ** 20, cpus: 0.5, restart: 'unless-stopped', check: { kind: 'web', port: 80, path: '/', everySec: 5, timeoutSec: 3, failures: 3, graceSec: 5 }, ...more,
});
const visit = (port: number) => on(`curl -s -o /dev/null -w '%{http_code}' --max-time 5 http://127.0.0.1:${port}/ || true`).trim();

let page: Page;
test.beforeAll(async ({ browser }) => { page = await claimed(browser); });

test(`an engine is installed, and a container is made, limited, changed, put back and removed (${kind})`, async () => {
  const look = await wish<{ choices: { kind: string; why?: string }[]; range: string }>(page, 'containers.engine.look', {});
  expect(look.choices.find((c) => c.kind === kind)?.why ?? '').toBe('');

  // CTR-02: less than three minutes, with a container that ran, and NOVA may use it at once.
  const begin = Date.now();
  const done = await job<{ version: string; untested?: boolean }>(page, 'containers.engine.install', { kind }, name);
  console.log(`${name} ${done.version} after ${((Date.now() - begin) / 1000).toFixed(0)} s`);
  expect(done.untested ?? false).toBe(false);
  expect(Date.now() - begin).toBeLessThan(180_000);

  // CTR-05
  const made = await job<Ref>(page, 'containers.create', { engine: kind, plan: plan() }, 'ctr-test-web');
  expect(visit(47980)).toBe('200');
  const ref = { engine: made.engine, id: made.id, name: made.name };

  // CTR-09: the program goes on.
  const started = on(`sudo ${kind} inspect -f '{{.State.StartedAt}}' ctr-test-web`);
  await wish(page, 'containers.limits', { ...ref, memory: 96 * 2 ** 20 }, 'ctr-test-web');
  expect(on(`sudo ${kind} inspect -f '{{.State.StartedAt}}' ctr-test-web`)).toBe(started);
  expect(on(`sudo ${kind} inspect -f '{{.HostConfig.Memory}}' ctr-test-web`).trim()).toBe(String(96 * 2 ** 20));

  // CTR-10: a bad version goes back by itself, a good one can be put back.
  const { plan: now } = await wish<{ plan: object }>(page, 'containers.plan', ref);
  // The start script of nginx has rewritten a file of its settings inside, so the change says first what would be lost.
  await expect(job(page, 'containers.change', { ...ref, plan: { ...now, command: ['false'] } }, 'ctr-test-web')).rejects.toThrow('CTR-10-E2');
  await expect(job(page, 'containers.change', { ...ref, plan: { ...now, command: ['false'] }, lose: true }, 'ctr-test-web')).rejects.toThrow('CTR-10-E1');
  expect(visit(47980)).toBe('200');
  const back = (await rows(page)).find((r) => r.name === 'ctr-test-web')!;
  const old = { engine: back.engine, id: back.id, name: back.name };
  const next = await job<Ref>(page, 'containers.change', { ...old, plan: { ...now, variables: [{ name: 'GREETING', value: 'changed' }] }, lose: true }, 'ctr-test-web');
  expect(on(`sudo ${kind} exec ctr-test-web printenv GREETING`).trim()).toBe('changed');
  const again = await job<Ref>(page, 'containers.change.back', { engine: next.engine, id: next.id, name: next.name }, 'ctr-test-web');
  expect(on(`sudo ${kind} exec ctr-test-web printenv GREETING`).trim()).toBe('hello');

  // CTR-25: the rule restarts it when its check fails.
  const r = { engine: again.engine, id: again.id, name: again.name };
  await wish(page, 'containers.health.set', { ...r, rule: { do: 'limited', times: 3, minutes: 10 } }, 'ctr-test-web');
  on(`sudo ${kind} exec ctr-test-web sh -c 'mv /usr/share/nginx/html/index.html /usr/share/nginx/html/gone'`);
  await expect.poll(async () => (await wish<{ restarts: number }>(page, 'containers.health', r)).restarts, { timeout: 120_000 }).toBeGreaterThan(0);
  on(`sudo ${kind} exec ctr-test-web sh -c 'mv /usr/share/nginx/html/gone /usr/share/nginx/html/index.html'`);

  // CTR-08, in the page.
  await page.goto(`${url}/#/containers?container=${r.id}&tab=shell`);
  await page.getByRole('button', { name: 'Open shell' }).click();
  await page.getByLabel(/Type ctr-test-web to confirm/).fill('ctr-test-web');
  await page.getByRole('button', { name: 'Open a shell in ctr-test-web' }).last().click();
  // The question for the passkey comes only if the last one is too old, and a moment after the yes.
  const key = page.getByRole('button', { name: 'Use passkey' });
  if (await key.waitFor({ timeout: 5_000 }).then(() => true, () => false)) await key.click();
  await page.locator('.xterm-helper-textarea').focus();
  await expect(page.locator('.xterm-screen')).toBeVisible();
  await page.keyboard.type('echo in-$((40+2)) > /tmp/typed\n');
  await expect.poll(() => on(`sudo ${kind} exec ctr-test-web sh -c 'cat /tmp/typed 2>/dev/null || true'`).trim()).toBe('in-42');

  // CTR-11: the volume stays, and the settings can be read again.
  const live = (await rows(page)).find((x) => x.name === 'ctr-test-web')!;
  await job(page, 'containers.remove', { targets: [{ engine: live.engine, id: live.id, name: live.name }], stop: true, lose: true }, 'ctr-test-web');
  expect(on(`sudo ${kind} volume ls -q`)).toContain('ctr-test-html');
  expect((await wish<{ name: string }[]>(page, 'containers.removed', {})).map((x) => x.name)).toContain('ctr-test-web');
});

const stack = 'ctr-test-shop';
const file = (greeting: string) => [{ name: 'compose.yaml', text: `services:
  web:
    image: nginx:1.29-alpine
    ports: ["47981:80"]
    environment:
      GREETING: ${greeting}
      TOKEN: \${TOKEN}
    volumes: ["html:/usr/share/nginx/html"]
volumes:
  html:
` }];
interface Image { id: string; names: string[]; users: unknown[] }

test(`a stack is started, changed, put back and removed, and its volume is looked into (${kind})`, async () => {
  const before = await wish<{ images: Image[] }>(page, 'images.list', { engine: kind });

  // CTR-21: an empty value stops it, a given one starts it.
  const at = { engine: kind, name: stack };
  const check = await wish<{ variables: { name: string; missing?: boolean }[] }>(page, 'stacks.check', { ...at, files: file('hello'), base: 0 });
  expect(check.variables).toMatchObject([{ name: 'TOKEN', missing: true }]);
  await job(page, 'stacks.apply', { ...at, files: file('hello'), secrets: { TOKEN: 'an-invented-token' }, base: 0 }, stack);
  await expect.poll(() => visit(47981), { timeout: 30_000 }).toBe('200');
  expect(JSON.stringify(await wish(page, 'stacks.get', at))).not.toContain('an-invented-token');
  expect(on('sudo grep -rl an-invented-token /var/lib/nova /var/log/nova 2>/dev/null || true').trim()).toBe('');

  // CTR-22: another setting, a change by hand, and the way back.
  await job(page, 'stacks.apply', { ...at, files: file('changed'), base: 1 }, stack);
  const greeting = () => on(`sudo ${kind} exec $(sudo ${kind} ps -q --filter label=com.docker.compose.project=${stack}) printenv GREETING`).trim();
  expect(greeting()).toBe('changed');
  await job(page, 'stacks.apply', { ...at, files: file('changed'), from: 1, base: 2 }, stack);
  expect(greeting()).toBe('hello');

  // CTR-19: this needs the program of the installed package.
  const volume = { engine: kind, name: `${stack}_html` };
  expect((await wish<{ entries: { name: string }[] }>(page, 'volumes.files', { ...volume, path: '' })).entries.map((e) => e.name)).toContain('index.html');
  const gone = await wish<{ undo: string }>(page, 'volumes.files.change', { ...volume, path: '50x.html', do: 'remove' });
  await wish(page, 'volumes.files.change', { ...volume, path: '50x.html', do: 'undo', to: gone.undo });
  const { text } = await wish<{ text: string; version: string }>(page, 'volumes.files.text', { ...volume, path: 'index.html' });
  expect(text).toContain('nginx');
  await page.goto(`${url}/#/containers?section=volumes&volume=${volume.name}`);
  await page.getByRole('row', { name: /index\.html/ }).click({ button: 'right' });
  await page.getByRole('menuitem', { name: 'Change the text' }).click();
  await page.getByLabel('Text of index.html').fill('changed in the browser\n');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect.poll(() => on('curl -s --max-time 5 http://127.0.0.1:47981/ || true').trim()).toBe('changed in the browser');
  await wish(page, 'volumes.close', volume);

  // CTR-20
  const { networks } = await wish<{ networks: { name: string; members: unknown[] }[] }>(page, 'networks.list', { engine: kind });
  expect(networks.find((n) => n.name === `${stack}_default`)?.members).toHaveLength(1);

  // In the page.
  await page.goto(`${url}/#/containers?section=stacks&stack=${kind}/${stack}`);
  await expect(page.getByText('1 of 1 running')).toBeVisible();

  // The volume stays, and goes only with a yes of its own.
  const { kept } = await job<{ kept: string[] }>(page, 'stacks.remove', at, stack);
  expect(kept).toEqual([volume.name]);
  await expect(wish(page, 'volumes.remove', volume, volume.name)).rejects.toThrow('CTR-18-E2');
  await wish(page, 'volumes.remove', { ...volume, data: true }, volume.name);

  // CTR-14: only an image that this trial fetched goes.
  const now = await wish<{ images: Image[] }>(page, 'images.list', { engine: kind });
  for (const i of now.images.filter((x) => !before.images.some((b) => b.id === x.id) && !x.users.length)) await wish(page, 'images.remove', { engine: kind, id: i.id, name: i.names[0], names: i.names }, i.names[0]);
});

const robin = (cmd: string, input = '') => on(`sudo -u robin -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);

test(`a stack is built from its project, reads a file beside it and is written back (${kind})`, async () => {
  const dir = '~/projects/ctr-test';
  robin(`rm -rf ${dir} && mkdir -p ${dir}/web`);
  robin(`cat > ${dir}/web/Dockerfile`, 'FROM busybox:1.37\nARG WORD\nRUN mkdir /w && echo "$WORD" > /w/index.html\nCMD ["httpd", "-f", "-p", "80", "-h", "/w"]\n');
  robin(`cat > ${dir}/web.env`, 'GREETING=from-the-file\n');
  const text = 'services:\n  web:\n    build:\n      context: web\n      args: { WORD: first }\n    env_file: web.env\n    ports: ["47982:80"]\n';
  robin(`cat > ${dir}/compose.yaml`, text);
  robin(`cd ${dir} && git init -q -b main && git add -A && git -c user.name=Robin -c user.email=robin@trial.example commit -q -m First`);
  const { projects } = await wish<{ projects: string[] }>(page, 'projects.import', { source: 'folder', dir: '/home/robin/projects/ctr-test', trusted: true });
  const project = projects[0]!;
  const found = await wish<{ folders: { files: { name: string; text: string }[] }[]; repository: boolean }>(page, 'stacks.files', { project });
  expect(found).toMatchObject({ repository: true, folders: [{ folder: '', files: [{ name: 'compose.yaml', text }] }] });

  const at = { engine: kind, name: 'ctr-test-built', project, env: 'development' };
  const see = () => on('curl -s --max-time 5 http://127.0.0.1:47982/ || true').trim();
  await job(page, 'stacks.apply', { ...at, files: found.folders[0]!.files, base: 0 }, at.name);
  await expect.poll(see, { timeout: 30_000 }).toBe('first');
  expect(on(`sudo ${kind} exec $(sudo ${kind} ps -q --filter label=com.docker.compose.project=${at.name}) printenv GREETING`).trim()).toBe('from-the-file');

  const files = [{ name: 'compose.yaml', text: text.replace('first', 'second') }];
  const out = await job<{ written: string[]; repository: boolean }>(page, 'stacks.apply', { ...at, files, base: 1, write: true }, at.name);
  expect(out).toMatchObject({ written: ['compose.yaml'], repository: true });
  await expect.poll(see, { timeout: 30_000 }).toBe('second');
  expect(robin(`cat ${dir}/compose.yaml`)).toBe(files[0]!.text);
  expect(robin(`stat -c %U ${dir}/compose.yaml`).trim()).toBe('robin');
  await job(page, 'stacks.remove', { engine: kind, name: at.name }, at.name);
});

test('a password that a terminal left readable is taken over', async () => {
  // An invented one: the registry refuses it, and the file stays as it was.
  const file = JSON.stringify({ auths: { 'ghcr.io': { auth: Buffer.from('robin:an-invented-password').toString('base64') } } });
  robin('mkdir -p ~/.docker && cat > ~/.docker/config.json', file);
  const { found } = await wish<{ found: { file: string; entry: string }[] }>(page, 'registries.found', {});
  expect(found).toMatchObject([{ address: 'ghcr.io', user: 'robin' }]);
  expect(JSON.stringify(found)).not.toContain('an-invented-password');
  await expect(wish(page, 'registries.take', { engine: kind, file: found[0]!.file, entry: found[0]!.entry, forget: true })).rejects.toThrow('CTR-17-E1');
  expect(robin('cat ~/.docker/config.json')).toBe(file);
  robin('rm -rf ~/.docker');
});

test('CTR-24-T12: cleaning by a schedule, which Automation runs', async () => {
  const plan = { engine: kind, days: 1, images: true, networks: true, when: '0 3 * * 0', zone: 'UTC' };
  const made = await wish<{ id: string; name: string }>(page, 'clean.schedule', plan, name);
  // A stopped container with a volume, a volume alone and an empty network; images that were here before stay out of it.
  on(`sudo ${kind} volume create ctr-test-alone; sudo ${kind} run --name ctr-test-stopped -v ctr-test-held:/v docker.io/library/busybox:1.37 touch /v/here`);
  const { items } = await wish<{ items: { kind: string; id: string; name: string; keep?: string }[] }>(page, 'clean.look', { engine: kind, days: 1 });
  for (const i of items.filter((x) => x.kind === 'images' && !x.keep)) await wish(page, 'clean.keep', { engine: kind, kind: i.kind, id: i.id, name: i.name, keep: true });
  const volumes = on(`sudo ${kind} volume ls -q`);
  const containers = on(`sudo ${kind} ps -aq`);
  const { job: run } = await wish<{ job: { id: string } }>(page, 'automation.run', { id: made.id, name: made.name, as: 'real' }, made.name);
  await expect.poll(async () => (await wish<{ state: string }>(page, 'jobs.get', { id: run.id })).state, { timeout: 300_000 }).toBe('succeeded');
  expect(on(`sudo ${kind} volume ls -q`), 'volumes are never cleaned by a schedule').toBe(volumes);
  expect(on(`sudo ${kind} ps -aq`), 'containers are never cleaned by a schedule').toBe(containers);
  on(`sudo ${kind} rm ctr-test-stopped; sudo ${kind} volume rm ctr-test-alone ctr-test-held`);
  await wish(page, 'automation.remove', { id: made.id, name: made.name }, made.name);
});

test('CTR-18-T11: one volume is backed up and comes back as a new one', async () => {
  const box = (volume: string, command: string) => on(`sudo ${kind} run --rm -v ${volume}:/v docker.io/library/busybox:1.37 sh -c '${command}'`).trim();
  box('ctr-test-kept', 'mkdir -p /v/a && echo first > /v/a/one && chown 1234:1234 /v/a/one && chmod 640 /v/a/one && ln -s one /v/a/two');
  // A program goes on writing while the copy is made.
  on(`sudo ${kind} run -d --name ctr-test-writer -v ctr-test-kept:/v docker.io/library/busybox:1.37 sh -c 'i=0; while true; do i=$((i+1)); echo "line $i" >> /v/log; usleep 2000; done'`);
  const look = 'cd /v && find . | sort && cat a/one && stat -c %u:%g:%a a/one && readlink a/two';
  const before = box('ctr-test-kept', look);
  // A folder of this server is enough for the trial. It lies on the same disk, so it is only an additional place.
  on('sudo install -d -o nova -g nova /var/backups/ctr-test 2>/dev/null || sudo install -d -m 0777 /var/backups/ctr-test');
  await wish(page, 'backups.target.set', { name: 'Trial', place: { kind: 'folder', folder: '/var/backups/ctr-test' }, anyway: true }, 'Trial');
  const key = await wish<{ words: string[]; ask: number[] }>(page, 'backups.key.make', {}, 'Backup key');
  await wish(page, 'backups.key.confirm', { words: Object.fromEntries(key.ask.map((n) => [n, key.words[n - 1]])) });

  const ref = { engine: kind, name: 'ctr-test-kept' };
  const begun = on(`sudo ${kind} inspect -f '{{.State.StartedAt}}' ctr-test-writer`);
  await job(page, 'volumes.backup', ref);
  expect(on(`sudo ${kind} inspect -f '{{.State.Running}} {{.State.StartedAt}}' ctr-test-writer`), 'the program is not stopped for it').toBe(`true ${begun}`);
  const { copies } = await wish<{ copies: { copy: string; bytes: number }[] }>(page, 'volumes.copies', ref);
  expect(copies).toHaveLength(1);
  box('ctr-test-kept', 'echo changed > /v/a/one');
  await job(page, 'volumes.restore', { ...ref, copy: copies[0]!.copy, to: 'ctr-test-back' });
  expect(box('ctr-test-back', look)).toBe(before);
  const lines = Number(box('ctr-test-back', 'wc -l < /v/log'));
  expect(lines).toBeGreaterThan(0);
  expect(box('ctr-test-back', `head -n ${lines} /v/log | md5sum`), 'what was written before the copy is whole').toBe(box('ctr-test-kept', `head -n ${lines} /v/log | md5sum`));
  expect(box('ctr-test-kept', 'cat /v/a/one'), 'the present volume stays as it is').toBe('changed');
  on(`sudo ${kind} rm -f ctr-test-writer; sudo ${kind} volume rm ctr-test-kept ctr-test-back; sudo rm -rf /var/backups/ctr-test`);
});

test(`the engine goes, and the data stay (${kind})`, async () => {
  // The way back of CTR-02: packages go, data stay.
  await job(page, 'containers.engine.remove', { kind }, name);
  expect(on(`test -e /usr/bin/${kind} && echo there || echo gone`).trim()).toBe('gone');
  expect(on(`sudo test -d /var/lib/${kind === 'docker' ? 'docker' : 'containers'} && echo there`).trim()).toBe('there');
});
