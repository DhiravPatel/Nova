import { expect, test } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * CTR-12, 14, 18, 19, 20, 21, 22 and 24 on an installed package.
 * It expects a server nobody has claimed, and a container engine that runs and that NOVA may connect to. NOVA_ENGINE chooses docker (standard) or podman.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(900_000);

const engine = process.env['NOVA_ENGINE'] ?? 'docker';
const name = engine === 'docker' ? 'Docker' : 'Podman';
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
const visit = () => on('curl -s -o /dev/null -w "%{http_code}" --max-time 5 http://127.0.0.1:47981/ || true').trim();
interface Image { id: string; names: string[]; users: unknown[] }

test(`a stack is started, changed, put back and removed, and its volume is looked into (${engine})`, async ({ browser }) => {
  const page = await claimed(browser);
  await wish(page, 'containers.connect', { kind: engine, use: 'full' }, name);
  const before = await wish<{ images: Image[] }>(page, 'images.list', { engine });

  // CTR-21: an empty value stops it, a given one starts it.
  const at = { engine, name: stack };
  const check = await wish<{ variables: { name: string; missing?: boolean }[] }>(page, 'stacks.check', { ...at, files: file('hello'), base: 0 });
  expect(check.variables).toMatchObject([{ name: 'TOKEN', missing: true }]);
  await job(page, 'stacks.apply', { ...at, files: file('hello'), secrets: { TOKEN: 'an-invented-token' }, base: 0 }, stack);
  await expect.poll(visit, { timeout: 30_000 }).toBe('200');
  expect(JSON.stringify(await wish(page, 'stacks.get', at))).not.toContain('an-invented-token');
  expect(on('sudo grep -rl an-invented-token /var/lib/nova /var/log/nova 2>/dev/null || true').trim()).toBe('');

  // CTR-22: another setting, a change by hand, and the way back.
  await job(page, 'stacks.apply', { ...at, files: file('changed'), base: 1 }, stack);
  const greeting = () => on(`sudo ${engine} exec $(sudo ${engine} ps -q --filter label=com.docker.compose.project=${stack}) printenv GREETING`).trim();
  expect(greeting()).toBe('changed');
  await job(page, 'stacks.apply', { ...at, files: file('changed'), from: 1, base: 2 }, stack);
  expect(greeting()).toBe('hello');

  // CTR-19: this needs the program of the installed package.
  const volume = { engine, name: `${stack}_html` };
  expect((await wish<{ entries: { name: string }[] }>(page, 'volumes.files', { ...volume, path: '' })).entries.map((e) => e.name)).toContain('index.html');
  const gone = await wish<{ undo: string }>(page, 'volumes.files.change', { ...volume, path: '50x.html', do: 'remove' });
  await wish(page, 'volumes.files.change', { ...volume, path: '50x.html', do: 'undo', to: gone.undo });
  await wish(page, 'volumes.close', volume);

  // CTR-20
  const { networks } = await wish<{ networks: { name: string; members: unknown[] }[] }>(page, 'networks.list', { engine });
  expect(networks.find((n) => n.name === `${stack}_default`)?.members).toHaveLength(1);

  // In the page.
  await page.goto(`${url}/#/containers?section=stacks&stack=${engine}/${stack}`);
  await expect(page.getByText('1 of 1 running')).toBeVisible();

  // The volume stays, and goes only with a yes of its own.
  const { kept } = await job<{ kept: string[] }>(page, 'stacks.remove', at, stack);
  expect(kept).toEqual([volume.name]);
  await expect(wish(page, 'volumes.remove', volume, volume.name)).rejects.toThrow('CTR-18-E2');
  await wish(page, 'volumes.remove', { ...volume, data: true }, volume.name);

  // CTR-14: only an image that this trial fetched goes.
  const now = await wish<{ images: Image[] }>(page, 'images.list', { engine });
  for (const i of now.images.filter((x) => !before.images.some((b) => b.id === x.id) && !x.users.length)) await wish(page, 'images.remove', { engine, id: i.id, name: i.names[0], names: i.names }, i.names[0]);
});
