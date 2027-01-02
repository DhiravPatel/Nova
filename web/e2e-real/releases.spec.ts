import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Releases on an installed package: a program and a static site, with visitors from the outside (test/linux/outside/outside.sh).
 * It expects a server nobody has claimed and the account "robin". NOVA_WEB chooses: "caddy" is installed by NOVA, "present:nginx" is there before.
 */
const wanted = process.env['NOVA_WEB'] ?? 'caddy';
const present = wanted.startsWith('present:');
const kind = wanted.replace('present:', '');
const self = '44.55.66.77';
const health = [{ kind: 'address', path: '/health', word: 'fine', seconds: 5 }];
const none = { runtimes: [], kept: [], assets: [], store: false };

interface Run { id: string; state: string; error?: { code: string; message: string; detail?: string }; release: { id: string; commit?: string }; steps?: { id: string; state: string; ms?: number }[] }
interface App { id: string; name: string; envs: { name: string; live?: { id: string }; frozen?: { why: string } }[] }

const page_ = (word: string, bad = false) => `import http.server, os, signal, sys, threading
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = 'HTTP/1.1'
    def do_GET(self):
        ok = ${bad ? 'False' : 'True'}
        b = (('fine' if ok else 'broken') if self.path == '/health' else '${word} ' + os.environ.get('GREETING', '-') + ' ' + open('built.txt').read()).encode()
        self.send_response(200 if ok else 500); self.send_header('Content-Length', str(len(b))); self.end_headers(); self.wfile.write(b)
    def log_message(self, *a): pass
print('${word} begins', flush=True)
s = http.server.ThreadingHTTPServer(('127.0.0.1', int(os.environ['PORT'])), H)
signal.signal(signal.SIGTERM, lambda *a: threading.Thread(target=s.shutdown).start())
s.serve_forever()
`;
const robin = (cmd: string, input = '') => on(`sudo -u robin -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);
/** Writes files into a project and commits them. */
function commit(dir: string, files: Record<string, string>, title: string): string {
  for (const [name, text] of Object.entries(files)) robin(`mkdir -p ~/projects/${dir} && cat > ~/projects/${dir}/${name}`, text);
  return robin(`cd ~/projects/${dir} && { [ -d .git ] || git init -q -b main; } && git add -A && git -c user.name=Robin -c user.email=robin@trial.example commit -q -m "${title}" && git rev-parse HEAD`).trim();
}
const visit = (name: string, path = '/') => on(`sudo ip netns exec outside curl -s --max-time 10 --cacert /run/nova-outside/issued.pem 'https://${name}${path}' -w ' %{http_code}' || true`);

/** Starts a release and waits for its end; the run says what happened. */
async function release(page: Page, app: App, env: string, commit: string, more: object = {}): Promise<Run> {
  const since = Date.now();
  const { run } = await wish<{ run: string }>(page, 'releases.start', { app: app.id, name: app.name, env, version: { kind: 'commit', value: commit }, ...more }, app.name);
  const r = await ended(page, run);
  console.log(`${app.name}: ${r.state} after ${((Date.now() - since) / 1000).toFixed(1)} s: ${(r.steps ?? []).filter((s) => s.ms).map((s) => `${s.id} ${s.ms}`).join(', ')}`);
  return r;
}
async function ended(page: Page, id: string): Promise<Run> {
  for (const end = Date.now() + 240_000; Date.now() < end; await page.waitForTimeout(300)) {
    const r = await wish<Run>(page, 'releases.get', { run: id });
    if (!['waiting', 'running'].includes(r.state)) return r;
  }
  throw new Error('the run did not end');
}
const said = (r: Run) => JSON.stringify({ state: r.state, error: r.error, steps: r.steps });
async function imported(page: Page, dir: string): Promise<string> {
  const x = await wish<{ projects: string[] }>(page, 'projects.import', { source: 'folder', dir: `/home/robin/projects/${dir}`, trusted: true });
  return x.projects[0]!;
}
async function connected(page: Page, name: string, project: string, app: App, env: string) {
  const { address } = await wish<{ address: { id: string } }>(page, 'domains.connect', { name, target: { kind: 'release', project, app: app.id, env } });
  let last: unknown;
  for (const end = Date.now() + 120_000; Date.now() < end; await page.waitForTimeout(300)) {
    const a = (await wish<{ address: { state: string } }>(page, 'domains.get', { id: address.id })).address;
    if (a.state === 'works') return;
    last = a;
  }
  throw new Error(`the address stays ${JSON.stringify(last)}`);
}

test('releases: a program goes live, changes without a gap, refuses a bad version and goes back', async ({ browser }) => {
  test.skip(!url || !ssh.length, 'needs an installed server');
  test.setTimeout(900_000);
  on('sudo tee /run/nova-outside/records >/dev/null', ['ca.host.example A 44.55.66.5', `shop.trial.example A ${self}`, `site.trial.example A ${self}`, `box.trial.example A ${self}`, ''].join('\n'));
  robin('rm -rf ~/projects/shop ~/projects/site ~/projects/box');
  const one = commit('shop', { 'app.py': page_('one'), 'made.sh': 'echo made > built.txt\n' }, 'First version');
  const site = commit('site', { 'index.html': '<h1>first page</h1>\n' }, 'First page');
  const page = await claimed(browser);
  page.setDefaultTimeout(30_000);
  const bad: string[] = [];
  page.on('pageerror', (e) => bad.push(e.message));

  await test.step('a web server', async () => {
    if (present) {
      on('sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -q nginx >/dev/null 2>&1; sudo rm -f /etc/nginx/sites-enabled/default; sudo systemctl reload-or-restart nginx');
      await wish(page, 'domains.entrance.role', { kind, role: 'add' }, 'Web server');
    } else await job(page, 'domains.entrance.install', { kind }, 'Web server');
    await wish(page, 'domains.authority.set', { authority: 'own', directory: 'https://ca.host.example/dir', root: on('cat /run/nova-outside/root.pem'), contact: 'admin@trial.example' });
  });

  const project = await imported(page, 'shop');
  const plan = { ...none, style: 'folder', method: 'commands', steps: [{ id: 'make', title: 'Make it', command: 'sh made.sh' }], start: 'exec python3 app.py' };
  const app = await wish<App>(page, 'apps.create', { project, name: 'Shop', plan, checks: health, health: { row: 2, withinSec: 20 }, env: { name: 'production', label: 'Production' } });
  await wish(page, 'projects.variables.set', { project, name: 'GREETING', value: 'hello', envs: ['production'] });

  await test.step('the first release', async () => {
    const r = await release(page, app, 'production', one);
    expect(['done', 'watching'], said(r)).toContain(r.state);
    await connected(page, 'shop.trial.example', project, app, 'production');
    expect(visit('shop.trial.example')).toBe('one hello made\n 200');
    // It lives in the account's own systemd and not beside the worker of NOVA, although "robin" has never signed in.
    expect(on(`cat /proc/$(pgrep -u robin -xo python3)/cgroup`)).toMatch(/user@\d+\.service\/.*nova-part-/);
  });

  let first = '';
  await test.step('a second one, while visitors come', async () => {
    first = (await wish<App>(page, 'apps.get', { app: app.id })).envs[0]!.live!.id;
    const two = commit('shop', { 'app.py': page_('two') }, 'Second version');
    on(`sudo sh -c 'cat > /tmp/visitors.sh'`, `while [ ! -e /tmp/visitors.stop ]; do curl -s -o /dev/null --max-time 10 --cacert /run/nova-outside/issued.pem https://shop.trial.example/ -w '%{http_code}\\n' || echo "curl $?"; done\n`);
    on('sudo rm -f /tmp/visitors.stop /tmp/visitors.txt; sudo systemd-run -q --unit trial-visitors sh -c "ip netns exec outside sh /tmp/visitors.sh > /tmp/visitors.txt 2>&1"');
    const r = await release(page, app, 'production', two);
    on('sudo touch /tmp/visitors.stop; sleep 1');
    expect(['done', 'watching'], said(r)).toContain(r.state);
    expect(visit('shop.trial.example')).toBe('two hello made\n 200');
    const seen = on('sort /tmp/visitors.txt | uniq -c').trim();
    console.log(`visitors during the release: ${seen}`);
    const lost = seen.split('\n').filter((l) => !/ 200$/.test(l));
    if (kind !== 'caddy') expect(lost).toEqual([]);
    // Caddy ends a few connections that begin in the moment of a switch (docs/INTEGRATION.md). Nobody sees an error page.
    expect(lost.every((l) => /curl (52|56|35)$/.test(l)), seen).toBe(true);
    expect(lost.reduce((n, l) => n + parseInt(l, 10), 0), seen).toBeLessThan(5);
  });

  await test.step('a bad version never reaches visitors', async () => {
    const r = await release(page, app, 'production', commit('shop', { 'app.py': page_('three', true) }, 'A bad version'));
    expect(r.state, said(r)).toBe('failed');
    expect(visit('shop.trial.example')).toBe('two hello made\n 200');
  });

  await test.step('it outlives NOVA itself', async () => {
    on('sudo systemctl restart nova-core nova-web nova-helper nova-preview; sudo systemctl restart "nova-worker@*.service"');
    expect(visit('shop.trial.example')).toBe('two hello made\n 200');
    await page.waitForTimeout(4000);
    await page.goto(url!);
    await expect.poll(async () => (await wish<App>(page, 'apps.get', { app: app.id })).envs[0]!.live?.id, { timeout: 40_000 }).toBeTruthy();
    expect(visit('shop.trial.example')).toBe('two hello made\n 200');
  });

  await test.step('back in one step', async () => {
    const since = Date.now();
    const { run } = await wish<{ run: string }>(page, 'releases.back', { app: app.id, name: app.name, env: 'production', settings: 'then' }, app.name);
    const r = await ended(page, run);
    console.log(`went back in ${((Date.now() - since) / 1000).toFixed(1)} s`);
    expect(['done', 'watching'], said(r)).toContain(r.state);
    expect(visit('shop.trial.example')).toBe('one hello made\n 200');
    expect((await wish<App>(page, 'apps.get', { app: app.id })).envs[0]!.live!.id).toBe(first);
  });

  await test.step('a crash is repaired', async () => {
    on(`sudo pkill -KILL -u robin -f 'python3 app.py'`);
    await expect.poll(() => visit('shop.trial.example'), { timeout: 30_000 }).toBe('one hello made\n 200');
  });

  await test.step('a static site', async () => {
    const p = await imported(page, 'site');
    const s = await wish<App>(page, 'apps.create', { project: p, name: 'Site', plan: { ...none, style: 'static', method: 'plain', steps: [] }, checks: [], env: { name: 'production', label: 'Production' } });
    const r = await release(page, s, 'production', site);
    expect(['done', 'watching'], said(r)).toContain(r.state);
    await connected(page, 'site.trial.example', p, s, 'production');
    expect(visit('site.trial.example')).toBe('<h1>first page</h1>\n 200');
    const again = await release(page, s, 'production', commit('site', { 'index.html': '<h1>second page</h1>\n' }, 'Second page'));
    expect(['done', 'watching'], said(again)).toContain(again.state);
    expect(visit('site.trial.example')).toBe('<h1>second page</h1>\n 200');
    expect(visit('site.trial.example', '/.git/HEAD')).toMatch(/ 404$/);
  });

  await test.step('a container', async () => {
    if (!on('sudo docker version >/dev/null 2>&1 && echo yes || true').includes('yes')) return;
    await wish(page, 'containers.connect', { engine: 'docker', use: 'full' }, 'Docker');
    const files = (word: string) => ({ Dockerfile: 'FROM busybox:1.37\nCOPY index.html /www/\nEXPOSE 8080\nUSER 1000\nCMD ["httpd", "-f", "-p", "8080", "-h", "/www"]\n', 'index.html': `<h1>${word}</h1>\n` });
    const v1 = commit('box', files('box one'), 'A container');
    const p = await imported(page, 'box');
    const b = await wish<App>(page, 'apps.create', { project: p, name: 'Box', plan: { ...none, style: 'container', method: 'file', file: 'Dockerfile', steps: [], port: 8080 }, checks: [{ ...health[0], path: '/', word: 'box' }], env: { name: 'production', label: 'Production' } });
    const r = await release(page, b, 'production', v1);
    expect(['done', 'watching'], said(r)).toContain(r.state);
    await connected(page, 'box.trial.example', p, b, 'production');
    expect(visit('box.trial.example')).toBe('<h1>box one</h1>\n 200');
    const again = await release(page, b, 'production', commit('box', files('box two'), 'Second container'));
    expect(['done', 'watching'], said(again)).toContain(again.state);
    expect(visit('box.trial.example')).toBe('<h1>box two</h1>\n 200');
    const { run } = await wish<{ run: string }>(page, 'releases.back', { app: b.id, name: b.name, env: 'production', settings: 'then' }, b.name);
    const back = await ended(page, run);
    expect(['done', 'watching'], said(back)).toContain(back.state);
    expect(visit('box.trial.example')).toBe('<h1>box one</h1>\n 200');
  });

  await test.step('the page shows it', async () => {
    await page.goto(url!);
    await page.getByRole('button', { name: 'All applications' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Deployment Center', exact: true }).first().click();
    const win = page.locator('[data-window]').last();
    await expect(win.getByText('Shop').first()).toBeVisible();
    await expect(win.getByText('Site').first()).toBeVisible();
    if (process.env['NOVA_SHOTS']) await page.screenshot({ path: `${process.env['NOVA_SHOTS']}/releases.png` });
    expect(bad).toEqual([]);
  });
});
