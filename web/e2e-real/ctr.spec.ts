import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * CTR-02, 05, 08, 09, 10, 11 and 25 on an installed package.
 * It expects a server nobody has claimed, without a container engine, and the account "robin". NOVA_ENGINE chooses docker (standard) or podman.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(900_000);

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
const visit = () => on('curl -s -o /dev/null -w "%{http_code}" --max-time 5 http://127.0.0.1:47980/ || true').trim();

test(`an engine is installed, and a container is made, limited, changed, put back and removed (${kind})`, async ({ browser }) => {
  const page = await claimed(browser);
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
  expect(visit()).toBe('200');
  const ref = { engine: made.engine, id: made.id, name: made.name };

  // CTR-09: the program goes on.
  const started = on(`sudo ${kind} inspect -f '{{.State.StartedAt}}' ctr-test-web`);
  await wish(page, 'containers.limits', { ...ref, memory: 96 * 2 ** 20 }, 'ctr-test-web');
  expect(on(`sudo ${kind} inspect -f '{{.State.StartedAt}}' ctr-test-web`)).toBe(started);
  expect(on(`sudo ${kind} inspect -f '{{.HostConfig.Memory}}' ctr-test-web`).trim()).toBe(String(96 * 2 ** 20));

  // CTR-10: a bad version goes back by itself, a good one can be put back.
  const { plan: now } = await wish<{ plan: object }>(page, 'containers.plan', ref);
  await expect(job(page, 'containers.change', { ...ref, plan: { ...now, command: ['false'] } }, 'ctr-test-web')).rejects.toThrow('CTR-10-E1');
  expect(visit()).toBe('200');
  const back = (await rows(page)).find((r) => r.name === 'ctr-test-web')!;
  const old = { engine: back.engine, id: back.id, name: back.name };
  const next = await job<Ref>(page, 'containers.change', { ...old, plan: { ...now, variables: [{ name: 'GREETING', value: 'changed' }] } }, 'ctr-test-web');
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
  await page.locator('.xterm-helper-textarea').focus();
  await page.keyboard.type('echo in-$((40+2))\n');
  await expect(page.locator('.xterm-screen')).toBeVisible();

  // CTR-11: the volume stays, and the settings can be read again.
  const live = (await rows(page)).find((x) => x.name === 'ctr-test-web')!;
  await job(page, 'containers.remove', { targets: [{ engine: live.engine, id: live.id, name: live.name }], stop: true, lose: true }, 'ctr-test-web');
  expect(on(`sudo ${kind} volume ls -q`)).toContain('ctr-test-html');
  expect((await wish<{ name: string }[]>(page, 'containers.removed', {})).map((x) => x.name)).toContain('ctr-test-web');

  // The way back of CTR-02: packages go, data stay.
  await job(page, 'containers.engine.remove', { kind }, name);
  expect(on(`test -e /usr/bin/${kind} && echo there || echo gone`).trim()).toBe('gone');
  expect(on(`sudo test -d /var/lib/${kind === 'docker' ? 'docker' : 'containers'} && echo there`).trim()).toBe('there');
});
