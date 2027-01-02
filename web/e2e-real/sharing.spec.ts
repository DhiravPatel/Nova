import { execFileSync } from 'node:child_process';
import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * PRV-03 and PRV-08 on an installed package, with the internet of domains.spec.ts (test/linux/outside/outside.sh): visitors come from a
 * network namespace, and the certificate from a stand-in. It expects a server nobody has claimed and the account "robin".
 * NOVA_WEB chooses the web server: "caddy" is installed by NOVA, "present:nginx" is there before.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.describe.configure({ mode: 'serial', timeout: 600_000 });

const self = '44.55.66.77';
const name = 'preview.trial.example';
const port = 7301;
interface Share { id: string; port: number; visits: number; ended?: string; why?: string }

/** A visitor from outside, with the cookies of one browser. Returns the status and the page. */
function visit(jar: string, path: string, ...more: string[]): { code: number; body: string } {
  const args = ['-b', `/tmp/trial-${jar}`, '-c', `/tmp/trial-${jar}`, ...more, `https://${name}${path}`].map((x) => `'${x.replaceAll("'", `'\\''`)}'`).join(' ');
  const out = on(`sudo ip netns exec outside curl -s -L --post303 --max-redirs 5 -w '\\n%{http_code}' --max-time 15 --cacert /run/nova-outside/issued.pem ${args} || true`);
  const at = out.lastIndexOf('\n');
  return { code: Number(out.slice(at + 1)), body: out.slice(0, at) };
}
/** The secret goes through the input, because sudo writes every command line into the log of the system. */
const follow = (jar: string, link: string) => on(`sudo ip netns exec outside curl -s -L -b /tmp/trial-${jar} -c /tmp/trial-${jar} -w '\\n%{http_code}' --max-time 15 --cacert /run/nova-outside/issued.pem -H 'Origin: https://${name}' --data-binary @- 'https://${name}/.nova-share/s' || true`, `token=${link.split('#')[1]}`);
const app = (on_: boolean) => on(on_
  ? `sudo systemctl reset-failed trial-share 2>/dev/null; sudo -u robin mkdir -p /tmp/trial-site; echo 'the trial page' | sudo -u robin tee /tmp/trial-site/index.html >/dev/null; sudo systemd-run -q --unit trial-share --uid robin python3 -m http.server ${port} --bind 127.0.0.1 --directory /tmp/trial-site`
  : 'sudo systemctl stop trial-share; true');

let page: Page;
test.beforeAll(async ({ browser }) => {
  on('sudo tee /run/nova-outside/records >/dev/null', `ca.host.example A 44.55.66.5\n${name} A ${self}\n`);
  app(true);
  page = await claimed(browser);
  const web = process.env['NOVA_WEB'] ?? 'caddy';
  if (web === 'present:nginx') {
    on('sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -q nginx >/dev/null 2>&1; sudo rm -f /etc/nginx/sites-enabled/default; sudo systemctl reload-or-restart nginx');
    await wish(page, 'domains.entrance.role', { kind: 'nginx', role: 'add' }, 'Web server');
  } else await job(page, 'domains.entrance.install', { kind: web }, 'Web server');
  await wish(page, 'domains.authority.set', { authority: 'own', directory: 'https://ca.host.example/dir', root: on('cat /run/nova-outside/root.pem'), contact: 'admin@trial.example' });
});
test.afterAll(() => {
  if (!url || !ssh.length) return;
  app(false);
  on('sudo rm -rf /opt/redis-server /tmp/trial-site /tmp/trial-one /tmp/trial-two /tmp/trial-three');
});

test('PRV-01 and 02: a program started in a terminal of NOVA is the person\'s own and may be previewed', async () => {
  const p = await wish<{ id: string }>(page, 'terminal.profile.save', { name: 'nv', folder: '/usr/share', start: 'python3 -m http.server 7302 --bind 127.0.0.1', env: [], look: {} });
  const shell = await wish<{ id: string; program: string }>(page, 'terminal.open', { profile: p.id });
  interface Seen { port: number; program?: string; closed?: string; unit: { kind: string } }
  const seen = async () => (await wish<{ ports: Seen[] }>(page, 'ports.list', { show: 'own' })).ports.find((x) => x.port === 7302);
  await expect.poll(seen, { timeout: 20_000 }).toBeTruthy();
  const it = await seen();
  expect(it, JSON.stringify(it)).toMatchObject({ unit: { kind: 'session' } });
  expect(it!.closed ?? '').toBe('');
  await wish(page, 'terminal.end', { id: shell.id, name: shell.program }, shell.program);
});

test('PRV-03-E1: without a name nothing is shared', async () => {
  await expect(wish(page, 'previews.share', { port }, String(port))).rejects.toThrow('PRV-03-E1');
});

test('PRV-03-T01: a link leads through the real web server to the application, and ends at once', async () => {
  await wish(page, 'previews.name.set', { name }, 'previews');
  await expect.poll(async () => (await wish<{ ready: boolean }>(page, 'previews.name.get', {})).ready, { timeout: 120_000 }).toBe(true);
  // The web server listens since it has this first name. Sharing itself opens nothing more.
  const ports = on('sudo ss -Hltn | sort');
  const { share, link } = await wish<{ share: Share; link: string }>(page, 'previews.share', { port, audience: 'link', minutes: 60 }, String(port));
  expect(on('sudo ss -Hltn | sort'), 'PRV-R4: no port was opened').toBe(ports);

  expect(visit('one', '/').code, 'without the link').toBe(401);
  expect(visit('one', '/.nova-share/s').body).toContain('Open the preview');
  const got = follow('one', link);
  expect(got).toContain('the trial page');
  expect(got.trim().endsWith('200')).toBe(true);
  expect(visit('one', '/').body).toContain('the trial page');
  expect(visit('two', '/').code, 'another browser').toBe(401);
  // Nothing of NOVA answers at this name.
  expect(visit('one', '/api/v1/hello').body).not.toContain('serverName');
  expect((await wish<{ shares: Share[] }>(page, 'previews.shares', {})).shares[0]).toMatchObject({ id: share.id, visits: 1 });
  // The secret is in no log.
  expect(on('cat > /tmp/trial-secret; sudo grep -rlFf /tmp/trial-secret /var/log /var/lib/nova 2>/dev/null; sudo journalctl --since -10min | grep -cFf /tmp/trial-secret; rm /tmp/trial-secret', link.split('#')[1]).trim()).toBe('0');

  await wish(page, 'previews.share.end', { id: share.id });
  await expect.poll(() => visit('one', '/').code, { timeout: 5_000 }).toBeGreaterThanOrEqual(400);
  expect(follow('three', link).trim().endsWith('410')).toBe(true);
});

test('PRV-03-T05: only looking, and a program that stops', async () => {
  const { link } = await wish<{ link: string }>(page, 'previews.share', { port, audience: 'link', minutes: 60, may: 'look' }, String(port));
  follow('two', link);
  expect(visit('two', '/').body).toContain('the trial page');
  expect(visit('two', '/', '-H', `Origin: https://${name}`, '--data-raw', 'a=1').code).toBe(403);
  app(false);
  await expect.poll(() => visit('two', '/').code, { timeout: 10_000 }).toBe(503);
  app(true);
  await expect.poll(() => visit('two', '/').code, { timeout: 15_000 }).toBe(200);
});

/**
 * NOVA tells a database by the name of its program, and warns about databases and tools for management only, unless it
 * is told otherwise. So this web server runs under the name of one.
 */
const store = (unit: string, at: number) => on(`sudo cp "$(readlink -f /usr/bin/python3)" /opt/redis-server; sudo systemctl reset-failed ${unit} 2>/dev/null; sudo systemd-run -q --unit ${unit} -p DynamicUser=yes /opt/redis-server -m http.server ${at} --bind 0.0.0.0`);
const outside = (at: number) => on(`sudo ip netns exec outside curl -s -o /dev/null --max-time 3 -w '%{http_code}' http://${self}:${at}/ || true`).trim();

test('PRV-08-T01: a database that listens to everybody is noticed within ten seconds', async () => {
  store('trial-db', 6379);
  try {
    const since = Date.now();
    await expect.poll(async () => (await wish<{ ports: { port: number }[] }>(page, 'ports.exposed', {})).ports.map((p) => p.port), { timeout: 10_000, intervals: [500] }).toContain(6379);
    console.log(`noticed after ${((Date.now() - since) / 1000).toFixed(1)} s`);
    expect(outside(6379)).toBe('200'); // it is only told, because nobody has agreed to more
    await wish(page, 'ports.expected.set', { port: 6379, on: true, reason: 'The trial' });
    expect((await wish<{ ports: { port: number; expected?: object }[] }>(page, 'ports.exposed', {})).ports.find((p) => p.port === 6379)?.expected).toBeTruthy();
  } finally {
    on('sudo systemctl stop trial-db; true');
  }
});

test('PRV-08: with a consent a new port is closed at once, and opens again without a yes', async () => {
  test.setTimeout(900_000); // such a closing waits ten minutes for its yes
  const doors = async () => (await wish<{ doors: { port: number; proto: string; reach: { who: string } }[] }>(page, 'security.firewall.get', {})).doors;
  const who = async () => (await doors()).find((d) => d.port === 6380 && d.proto === 'tcp')?.reach.who;
  await wish(page, 'security.consent.give', {}, 'new ports');
  store('trial-db2', 6380);
  try {
    const since = Date.now();
    await expect.poll(who, { timeout: 60_000 }).toBe('private');
    console.log(`closed after ${((Date.now() - since) / 1000).toFixed(1)} s`);
    expect(outside(6380)).toBe('000');
    // The way in for administrators and visitors stays.
    expect(execFileSync(ssh[0]!, [...ssh.slice(1, -1), '-S', 'none', ssh.at(-1)!, 'echo in'], { timeout: 30_000 }).toString().trim()).toBe('in');
    expect(visit('two', '/').code).toBe(200);
    // Nobody confirms: the safety timer opens it again, and it stays so, because it is not closed twice.
    const changes = (await wish<{ changes: { left: number }[] }>(page, 'security.changes', {})).changes.filter((c) => c.left > 0);
    expect(changes).toHaveLength(1);
    await expect.poll(() => outside(6380), { timeout: (changes[0]!.left + 30) * 1000, intervals: [3000] }).toBe('200');
    await page.waitForTimeout(15_000);
    expect(outside(6380)).toBe('200');
    expect(await who()).toBe('everyone');
  } finally {
    on('sudo systemctl stop trial-db2; true');
    await wish(page, 'security.consent.withdraw', {});
  }
  expect(await wish<{ on: boolean }>(page, 'security.consent.get', {})).toMatchObject({ on: false });
});
