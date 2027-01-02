import { expect, test } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Packages on an installed package (PKG-01 to 06 and 08), with tiny packages from a source on the server itself.
 * It expects an Ubuntu or Debian that can be thrown away, that nobody has claimed, with python3, gpg and apt-utils.
 */
interface Part { name: string; from?: string; to?: string }
interface Plan { id: string; confirm: string; install: Part[]; update: Part[]; remove: Part[]; idle: Part[]; kept?: string; problem?: { code: string } }
interface Run { result: string; parts: Part[]; brought: { name: string; held: boolean; runs: boolean }[]; settings: { file: string; other: string; kept: boolean }[] }
interface Key { print: string; owner: string; expired: boolean }
interface Source { id: string; name: string; on: boolean; limited: boolean }

test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(900_000);

const dir = '/tmp/nv-pkg', port = 18996, address = `http://127.0.0.1:${port}`;
const version = (n: string) => on(`dpkg-query -W -f '\${Version}' ${n} 2>/dev/null || true`).trim();
const text = (file: string) => on(`cat ${file} 2>/dev/null || true`);

const unit = '[Service]\nExecStart=/usr/bin/sleep 100000\n[Install]\nWantedBy=multi-user.target\n';
const starts = '#!/bin/sh\nset -e\n[ "$1" = configure ] || exit 0\nsystemctl daemon-reload\nsystemctl --quiet enable nvpkg-svc.service\ndeb-systemd-invoke start nvpkg-svc.service || true\n';

/** Builds a package out of a few files; names without a slash belong to its control part. */
function build(name: string, version: string, depends: string, files: Record<string, string> = {}) {
  const at = `${dir}/build/${name}${version}`;
  const put = (path: string, body: string, mode = '644') => on(`mkdir -p "$(dirname ${at}/${path})" && cat > ${at}/${path} && chmod ${mode} ${at}/${path}`, body);
  put('DEBIAN/control', `Package: ${name}\nVersion: ${version}\nArchitecture: all\nMaintainer: Trial <trial@example.invalid>\nDescription: tiny trial package\n${depends && `Depends: ${depends}\n`}`);
  for (const [path, body] of Object.entries(files)) put(path.startsWith('/') ? path.slice(1) : `DEBIAN/${path}`, body, path === 'postinst' ? '755' : '644');
  on(`mkdir -p ${dir}/repo && dpkg-deb --root-owner-group --build ${at} ${dir}/repo/${name}_${version}_all.deb >/dev/null`);
}
const publish = () => on(`cd ${dir}/repo && rm -f InRelease Release && apt-ftparchive packages . > Packages && apt-ftparchive release . > ../Release && mv ../Release . && gpg --homedir ${dir}/gpg --batch --yes --clearsign -o InRelease Release 2>/dev/null`);
const clean = () => on(`sudo systemctl stop nv-pkg-web nvpkg-svc 2>/dev/null; sudo systemctl reset-failed nv-pkg-web 2>/dev/null
sudo dpkg --purge --force-depends nvpkg-app nvpkg-svc nvpkg-lib >/dev/null 2>&1
sudo rm -rf /etc/apt/sources.list.d/nova-trial-* /etc/apt/preferences.d/nova-trial-* /etc/apt/keyrings/nova-trial-* /etc/nvpkg.conf* /etc/systemd/system/multi-user.target.wants/nvpkg-svc.service
gpgconf --homedir ${dir}/gpg --kill all 2>/dev/null; rm -rf ${dir}; true`);

test('PKG: a source, an installation, an update and a removal', async ({ browser }) => {
  clean();
  on(`mkdir -p ${dir} && install -d -m 700 ${dir}/gpg && gpg --homedir ${dir}/gpg --batch --passphrase '' --quick-generate-key 'Trial <trial@example.invalid>' ed25519 sign 0 2>/dev/null`);
  build('nvpkg-lib', '1.0', '');
  build('nvpkg-app', '1.0', 'nvpkg-lib (>= 1.0)', { '/etc/nvpkg.conf': 'color=blue\n', conffiles: '/etc/nvpkg.conf\n' });
  build('nvpkg-svc', '1.0', '', { '/usr/lib/systemd/system/nvpkg-svc.service': unit, postinst: starts });
  publish();
  on(`sudo systemd-run --unit nv-pkg-web --uid "$(id -u)" --working-directory ${dir}/repo python3 -m http.server --bind 127.0.0.1 ${port}`);
  const page = await claimed(browser);
  const plan = (what: string, names: string[], more: object = {}) => wish<Plan>(page, 'packages.preview', { do: what, packages: names.map((name) => ({ name })), ...more });
  try {
    let source!: Source;
    await test.step('PKG-08: a source with its key, limited to its own packages', async () => {
      const key = on(`gpg --homedir ${dir}/gpg --armor --export`);
      const keys = await wish<Key[]>(page, 'packages.read-key', { key });
      expect(keys).toHaveLength(1);
      source = await wish<Source>(page, 'packages.source-add', { name: 'Trial', address, suites: ['./'], parts: [], key, print: keys[0]!.print, replace: 'own', only: [] }, 'Trial');
      expect(source).toMatchObject({ on: true, limited: true });
    });

    await test.step('PKG-01: a new service waits', async () => {
      const began = Date.now();
      const p = await plan('install', ['nvpkg-app', 'nvpkg-svc']);
      test.info().annotations.push({ type: 'PKG-01-T08', description: `the preview took ${Date.now() - began} ms` });
      expect(p.install.map((x) => x.name).sort()).toEqual(['nvpkg-app', 'nvpkg-lib', 'nvpkg-svc']);
      const r = await job<Run>(page, 'packages.install', { plan: p.id, name: p.confirm, start: false }, p.confirm);
      expect(r.result).toBe('worked');
      expect(r.brought).toMatchObject([{ held: true, runs: false }]);
      expect(version('nvpkg-app')).toBe('1.0');
    });

    await test.step('PKG-03 and 04: an update goes on without Core and keeps changed settings', async () => {
      on('echo color=mine | sudo tee /etc/nvpkg.conf >/dev/null');
      build('nvpkg-lib', '1.1', '');
      build('nvpkg-app', '2.0', 'nvpkg-lib (>= 1.1)', { '/etc/nvpkg.conf': 'color=red\n', conffiles: '/etc/nvpkg.conf\n', postinst: '#!/bin/sh\nsleep 8\n' });
      publish();
      await wish(page, 'packages.refresh', {});
      const { list } = await wish<{ list: { name: string }[] }>(page, 'packages.updates', { show: 'all' });
      expect(list.map((u) => u.name)).toContain('nvpkg-app');
      const p = await plan('update', ['nvpkg-app']);
      await wish(page, 'packages.update', { plan: p.id, name: p.confirm, restore: 'none', settings: 'show' }, p.confirm);
      on('sudo systemctl restart nova-core');
      await expect.poll(() => version('nvpkg-app'), { timeout: 120_000 }).toBe('2.0');
      const last = () => wish<Run[]>(page, 'packages.history', {}).then((l) => l[0]!, () => undefined);
      await expect.poll(async () => (await last())?.parts.some((x) => x.to === '2.0'), { timeout: 120_000 }).toBe(true);
      expect(await last()).toMatchObject({ result: 'worked', settings: [{ file: '/etc/nvpkg.conf', kept: true }] });
      expect(text('/etc/nvpkg.conf')).toBe('color=mine\n');
    });

    await test.step('PKG-02: only what was shown goes, and settings come back', async () => {
      const first = await plan('remove', ['nvpkg-app']);
      expect(first.remove.map((x) => x.name)).toEqual(['nvpkg-app']);
      expect(first.idle.map((x) => x.name)).toEqual(['nvpkg-lib']);
      const p = await plan('remove', ['nvpkg-app', 'nvpkg-svc'], { purge: true, unused: true });
      expect((await job<Run>(page, 'packages.remove', { plan: p.id, name: p.confirm }, p.confirm)).result).toBe('worked');
      expect([version('nvpkg-app'), version('nvpkg-lib'), text('/etc/nvpkg.conf')]).toEqual(['', '', '']);
      const again = await plan('install', ['nvpkg-app']);
      expect(again.kept).toBeTruthy();
      await job(page, 'packages.install', { plan: again.id, name: again.confirm }, again.confirm);
      expect(text('/etc/nvpkg.conf')).toBe('color=mine\n');
      await expect(plan('remove', ['dpkg'])).rejects.toThrow('PKG-02-E2');
    });

    await test.step('PKG-08: the source goes and can come back', async () => {
      await wish(page, 'packages.source-remove', { id: source.id, name: 'Trial' }, 'Trial');
      const mine = async () => (await wish<{ list: Source[] }>(page, 'packages.sources', {})).list.find((s) => s.id === source.id);
      expect(await mine()).toMatchObject({ on: false });
      await wish(page, 'packages.source-restore', { id: source.id, name: 'Trial' }, 'Trial');
      expect(await mine()).toMatchObject({ on: true });
    });

    for (const [tab, seen] of [['updates', 'Check for updates'], ['software', 'Installed'], ['restarts', 'All'], ['sources', 'Add a source'], ['automatic', 'unattended-upgrades'], ['history', 'nvpkg-app']] as const) {
      await page.goto(`${url}/#/packages?tab=${tab}`);
      await expect(page.getByText(seen).first(), tab).toBeVisible();
    }
  } finally {
    on('sudo systemctl start nova-core nova-web');
    clean();
  }
});
