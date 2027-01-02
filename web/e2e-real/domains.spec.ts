import { spawn, type ChildProcess } from 'node:child_process';
import { expect, test, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Domains on an installed package, with an internet of its own: test/linux/outside/outside.sh gives the server a public
 * address, name servers and a certificate authority, so nothing here reaches a real one. It expects a server nobody has
 * claimed and the account "robin". NOVA_WEB chooses: "caddy" is installed by NOVA (on Ubuntu it offers nothing
 * else), "present:nginx" is there before. Each needs a server of its own, because the trial ends with removing NOVA.
 */
const kinds = (process.env['NOVA_WEB'] ?? 'caddy').split(' ');
const self = '44.55.66.77';
/** Not 18443: the tunnel to NOVA itself is there. */
const web = 19443;

interface Fault { code: string; message: string; detail?: string }
interface Certificate { id: string; state: string; start: string; end: string; own: boolean; next?: string; names: string[]; former?: { id: string }; problem?: Fault }
interface Address { id: string; name: string; state: string; problem?: Fault; certificate?: Certificate; routes: Route[]; file?: string }
interface Route { id: string; path: string; strip: boolean; target: object; weight: number; more: object[]; seen?: { state: string } }
interface Got { code: number; body: string; head: string }

/** Opens an address as a visitor from the outside does, with the certificate checked. */
function visit(address: string, ...more: string[]): Got {
  const quoted = [...more, address].map((x) => `'${x.replaceAll("'", `'\\''`)}'`).join(' ');
  const out = on(`sudo ip netns exec outside curl -s -i --max-time 10 --cacert /run/nova-outside/issued.pem ${quoted} || echo "curl failed: $?"`);
  const cut = out.search(/\r?\n\r?\n/);
  return { code: Number(/^HTTP\/\S+ (\d+)/.exec(out)?.[1] ?? 0), head: cut < 0 ? out : out.slice(0, cut), body: cut < 0 ? out : out.slice(cut).trim() };
}

const serial = (name: string) => on(`echo | sudo ip netns exec outside openssl s_client -connect ${self}:443 -servername ${name} 2>/dev/null | openssl x509 -noout -serial`).trim();
const app = `
import http.server, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        n = int(self.headers.get('Content-Length') or 0); self.rfile.read(n)
        b = ' '.join([sys.argv[1], self.path, self.headers.get('Host') or '-', self.headers.get('X-Forwarded-For') or '-', self.headers.get('X-Forwarded-Proto') or '-', self.headers.get('Nova-User') or '-']).encode()
        self.send_response(404 if self.path.startswith('/missing') else 200); self.send_header('Content-Type', 'text/plain'); self.send_header('Content-Length', str(len(b))); self.end_headers(); self.wfile.write(b)
    do_POST = do_GET
    def log_message(self, *a): pass
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[2])), H).serve_forever()
`;
const start = (name: string, port: number) => on(`sudo systemctl reset-failed trial-${name} 2>/dev/null; sudo systemd-run -q --unit trial-${name} -p DynamicUser=yes python3 /opt/trial-app.py ${name} ${port}`);

test.use({
  actionTimeout: 20_000, ignoreHTTPSErrors: true,
  launchOptions: { args: [`--host-resolver-rules=MAP *.trial.example:443 127.0.0.1:${web}`] },
});

let tunnel: ChildProcess | undefined;
test.beforeAll(() => {
  if (!url || !ssh.length) return;
  on('sudo tee /opt/trial-app.py >/dev/null', app);
  on('sudo systemctl stop trial-blue trial-green 2>/dev/null; true');
  start('blue', 7101);
  start('green', 7102);
  tunnel = spawn(ssh[0]!, [...ssh.slice(1, -1), '-S', 'none', '-o', 'ExitOnForwardFailure=yes', '-N', '-L', `${web}:${self}:443`, ssh.at(-1)!], { stdio: 'ignore' });
});
test.afterAll(() => { tunnel?.kill(); });

const records = (l: string[]) => on('sudo tee /run/nova-outside/records >/dev/null', ['ca.host.example A 44.55.66.5', ...l, ''].join('\n'));
const at = (port: number) => ({ kind: 'port', port });
const spent = (since: number) => `${((Date.now() - since) / 1000).toFixed(1)} s`;

async function until(page: Page, id: string, state: string): Promise<Address> {
  let a: Address | undefined;
  for (const end = Date.now() + 120_000; Date.now() < end; await page.waitForTimeout(300)) {
    a = (await wish<{ address: Address }>(page, 'domains.get', { id })).address;
    if (a.state === state) return a;
  }
  throw new Error(`the address stays ${JSON.stringify(a)}`);
}

for (const wanted of kinds) {
  const present = wanted.startsWith('present:');
  const kind = wanted.replace('present:', '');
  test(`an address is connected, encrypted, protected and removed: ${wanted}`, async ({ browser }) => {
    test.skip(!url || !ssh.length, 'needs an installed server');
    test.setTimeout(900_000);
    records([]);
    const file = '/etc/nginx/sites-available/old';
    if (present) {
      expect(kind, 'only nginx is prepared here').toBe('nginx');
      on('sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -q nginx >/dev/null 2>&1; sudo rm -f /etc/nginx/sites-enabled/default');
      on('sudo sh -c "cat > /tmp/old.sh; sh /tmp/old.sh; rm /tmp/old.sh"', `umask 077; mkdir -p /etc/ssl/old; cd /etc/ssl/old
printf 'subjectAltName=DNS:old.trial.example\nextendedKeyUsage=serverAuth\n' > ext
openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN=old.trial.example -keyout key.pem -out csr 2>/dev/null
openssl x509 -req -in csr -CA /run/nova-outside/root.pem -CAkey /run/nova-outside/root.key -days 80 -extfile ext -out chain.pem 2>/dev/null`);
      on(`sudo tee ${file} >/dev/null && sudo ln -sf ${file} /etc/nginx/sites-enabled/old && sudo systemctl reload-or-restart nginx`, `# written by hand
server {
    listen 80;
    server_name old.trial.example;
    return 301 https://$host$request_uri;
}
server {
    listen 443 ssl;
    server_name old.trial.example;
    ssl_certificate /etc/ssl/old/chain.pem;
    ssl_certificate_key /etc/ssl/old/key.pem;
    location / {
        proxy_pass http://127.0.0.1:7102;
        proxy_set_header Host $host;
    }
}
`);
    }
    // Everything but the one line that lets nginx read NOVA's folder.
    const files = () => on('cd /etc/nginx; sudo find . -type f -not -name zz-nova-entrance.conf -exec sha256sum {} + | sort -k2; sudo find . -not -name zz-nova-entrance.conf -not -type d -printf "%p %l %m %u %g\\n" | sort');
    const before = present ? files() : '';
    const page = await claimed(browser);
    const bad: string[] = [];
    page.on('pageerror', (e) => bad.push(e.message));
    page.on('console', (m) => m.type() === 'error' && !/Failed to load resource/.test(m.text()) && bad.push(m.text().slice(0, 500)));

    await test.step('a web server and an authority', async () => {
      const since = Date.now();
      if (present) await wish(page, 'domains.entrance.role', { kind, role: 'add' }, 'Web server');
      else await job(page, 'domains.entrance.install', { kind }, 'Web server');
      const { entrance } = await wish<{ entrance: { kind: string; running: boolean; version: string } }>(page, 'domains.overview', {});
      expect(entrance, JSON.stringify(entrance)).toMatchObject({ kind, running: true });
      console.log(`${wanted}: ${entrance.version} ready in ${spent(since)}`);
      await wish(page, 'domains.authority.set', { authority: 'own', directory: 'https://ca.host.example/dir', root: on('cat /run/nova-outside/root.pem'), contact: 'admin@trial.example' });
    });

    const name = 'shop.trial.example';
    let id = '';
    await test.step('connect, before the records are right', async () => {
      const first = await wish<{ dns: { state: string; self: { v4: string[] } } }>(page, 'domains.check', { name });
      expect(first.dns).toMatchObject({ state: 'missing', self: { v4: [self] } });
      id = (await wish<{ address: Address }>(page, 'domains.connect', { name, www: 'redirect', main: 'name', target: at(7101) })).address.id;
      expect((await wish<{ address: Address }>(page, 'domains.get', { id })).address.state).toBe('waiting');
      records([`${name} A ${self}`, `www.${name} A ${self}`]);
      const since = Date.now();
      const a = await until(page, id, 'works');
      console.log(`${wanted}: works ${spent(since)} after the records`);
      expect(a.certificate).toMatchObject({ state: 'valid', own: true });
      expect([...a.certificate!.names].sort()).toEqual([name, `www.${name}`]);
    });

    await test.step('visitors', async () => {
      const got = visit(`https://${name}/a?b=1`);
      expect(got, JSON.stringify(got)).toMatchObject({ code: 200 });
      expect(got.body).toMatch(new RegExp(`^blue /a\\?b=1 ${name} 44\\.55\\.66\\.\\d+ https -$`));
      expect(visit(`http://${name}/a`).head).toMatch(new RegExp(`30[18][\\s\\S]*location: https://${name}/a`, 'i'));
      expect(visit(`https://www.${name}/a`).head).toMatch(new RegExp(`30[18][\\s\\S]*location: https://${name}/a`, 'i'));
      expect(visit(`https://${name}/a`, '-H', 'Nova-User: owner', '-H', 'X-Forwarded-For: 9.9.9.9').body).not.toMatch(/owner/);
    });

    await test.step('renew and go back', async () => {
      const old = serial(name);
      const since = Date.now();
      await job(page, 'domains.certificate.renew', { id });
      console.log(`${wanted}: renewed in ${spent(since)}`);
      const { certificate } = (await wish<{ address: Address }>(page, 'domains.get', { id })).address;
      expect(Date.parse(certificate!.next!), certificate!.next).toBeGreaterThan(Date.now() + 50 * 86_400_000);
      expect(certificate!.former).toBeTruthy();
      const next = serial(name);
      expect(next).not.toBe(old);
      await wish(page, 'domains.certificate.back', { id });
      expect(serial(name)).toBe(old);
    });

    await test.step('routes, weights, redirects and versions', async () => {
      const { address } = await wish<{ address: Address }>(page, 'domains.get', { id });
      const root = address.routes[0]!;
      const plain = (r: Route) => ({ id: r.id, path: r.path, strip: r.strip, target: r.target, weight: r.weight, more: r.more });
      const set = (routes: object[]) => wish<{ tookMs: number }>(page, 'domains.routes.set', { id, name, routes }, name);
      const { tookMs } = await set([plain(root), { id: '', path: '/api', strip: true, target: at(7102), weight: 1, more: [] }]);
      console.log(`${wanted}: a route took ${tookMs} ms`);
      expect(visit(`https://${name}/api/x`).body).toMatch(/^green \/x /);
      expect(visit(`https://${name}/apis`).body).toMatch(/^blue \/apis /);
      await set([{ ...plain(root), weight: 50, more: [{ target: at(7102), weight: 50 }] }]);
      const seen = on(`for i in $(seq 40); do sudo ip netns exec outside curl -s --cacert /run/nova-outside/issued.pem https://${name}/ | cut -d' ' -f1; done | sort | uniq -c`);
      const n = Number(/(\d+) green/.exec(seen)?.[1] ?? 0);
      expect(n, seen).toBeGreaterThan(5);
      expect(n, seen).toBeLessThan(35);
      await wish(page, 'domains.redirects.set', { id, name, add: [{ from: '/old', to: '/new', permanent: true }], remove: [] }, name);
      expect(visit(`https://${name}/old`).head).toMatch(/ 301[\s\S]*location: \S*\/new/i);
      const { versions } = await wish<{ versions: { version: number }[] }>(page, 'domains.versions', { id });
      await wish(page, 'domains.versions.back', { id, name, version: Math.min(...versions.map((v) => v.version)) }, name);
      expect(visit(`https://${name}/old`).body).toMatch(/^blue \/old /);
      await expect(set([{ ...plain(root), target: at(7999) }])).rejects.toThrow(/DOM-02-E1/);
      expect(visit(`https://${name}/`).body).toMatch(/^blue /);
    });

    await test.step('a file with secrets is closed at its path, and the paths beside it stay (SEC-10)', async () => {
      const key = ['AKIA', 'Q3EGRZ7N', 'K2LMXW5T'].join(''); // put together here, so that no search stops at this file
      const folder = '/var/www/trial';
      on('sudo sh -c "cat > /tmp/trial.sh; sh /tmp/trial.sh; rm /tmp/trial.sh"', `mkdir -p ${folder}/more; cd ${folder}; echo 'the folder' > index.html
echo "INSERT INTO people VALUES ('${key}');" > shop.sql; echo "const key = '${key}';" > page.js
for f in shop.sql.txt shop.sqlx page.js.map page.jsx more/shop.sql.html; do echo "beside $f" > $f; done; chmod -R a+rX .`);
      interface Find { id: string; path: string; who: string; state: string; blocked?: string; blocks?: boolean; other?: boolean }
      const finds = async () => (await wish<{ finds: Find[] }>(page, 'security.secrets.get', {})).finds;
      const { address } = await wish<{ address: Address }>(page, 'domains.get', { id });
      const root = { strip: false, weight: 1, more: [], id: address.routes[0]!.id, path: '/' };
      await wish(page, 'domains.routes.set', { id, name, routes: [{ ...root, target: { kind: 'folder', folder } }] }, name);
      expect(visit(`https://${name}/shop.sql`).body).toContain(key);
      const beside = () => ['/shop.sql.txt', '/shop.sqlx', '/page.js.map', '/page.jsx', '/more/shop.sql.html'].map((p) => visit(`https://${name}${p}`)).map((g) => `${g.code} ${g.body}`);
      const as = ['shop.sql.txt', 'shop.sqlx', 'page.js.map', 'page.jsx', 'more/shop.sql.html'].map((f) => `200 beside ${f}`);
      expect(beside()).toEqual(as);

      // A copy of a database belongs to nobody's page: it is closed at once. A script may be one: a person decides.
      await job(page, 'security.secrets.scan', { where: ['web'] });
      const found = await finds();
      expect(found.find((f) => f.path === `${folder}/shop.sql`), JSON.stringify(found)).toMatchObject({ who: 'internet', other: true, blocked: name });
      const script = found.find((f) => f.path === `${folder}/page.js`)!;
      expect(script, JSON.stringify(found)).toMatchObject({ who: 'internet', blocks: true });
      expect(script.blocked).toBeFalsy();
      await wish(page, 'security.secrets.block', { id: script.id });
      for (const p of ['/shop.sql', '/shop.sql?x=1', '/page.js']) expect(visit(`https://${name}${p}`).code, p).toBe(410);
      for (const p of ['/%73hop.sql', '//shop.sql', '/./shop.sql', '/more/../shop.sql', '/shop.sql/', '/more/%2e%2e/page.js']) {
        expect(visit(`https://${name}${p}`, '--path-as-is').body, p).not.toContain(key);
      }
      expect(visit(`https://${name}/`).body).toBe('the folder');
      expect(beside()).toEqual(as);

      await wish(page, 'security.secrets.unblock', { id: script.id });
      expect(visit(`https://${name}/page.js`).code).toBe(200);
      expect(visit(`https://${name}/shop.sql`).code).toBe(410);
      await wish(page, 'domains.routes.set', { id, name, routes: [{ ...root, target: at(7101) }] }, name);
      on(`sudo rm -rf ${folder}`);
    });

    await test.step('protection', async () => {
      const guard = (more: object) => wish(page, 'domains.protection.set', { id, name, kind: 'none', roles: [], people: [], open: [], passName: false, ...more }, name);
      await guard({ kind: 'password', password: 'orbit candle 9 river', open: ['/hook'] });
      expect(visit(`https://${name}/`).body).not.toMatch(/^blue/);
      expect(visit(`https://${name}/hook`).body).toMatch(/^blue \/hook/);
      const { token } = await wish<{ token: string }>(page, 'domains.protection.token.make', { id, name: 'deploy', days: 1 });
      expect(visit(`https://${name}/t`, '-H', `Nova-Gate-Token: ${token}`).body).toMatch(/^blue \/t/);
      const other = await browser.newContext();
      const guest = await other.newPage();
      await guest.goto(`https://${name}/inside`);
      await guest.getByLabel(/password/i).fill('wrong one');
      await guest.keyboard.press('Enter');
      await expect(guest.getByLabel(/password/i)).toHaveAttribute('aria-invalid', 'true');
      await guest.getByLabel(/password/i).fill('orbit candle 9 river');
      await guest.keyboard.press('Enter');
      await expect(guest.locator('body')).toContainText('blue /inside');

      await guard({ kind: 'people', roles: ['Owner'], passName: true });
      await guest.goto(`https://${name}/inside`);
      expect(await guest.locator('body').textContent(), 'the password no longer opens').not.toContain('blue /inside');
      await other.close();
      const own = await page.context().newPage();
      await own.goto(`https://${name}/inside?x=1`);
      await expect(own.locator('body')).toContainText('blue /inside?x=1');
      await expect(own.locator('body')).toContainText('robin');
      await own.close();
      await guard({});
      expect(visit(`https://${name}/`).body).toMatch(/^blue /);
    });

    await test.step('numbers', async () => {
      on(`for i in $(seq 30); do sudo ip netns exec outside curl -s -o /dev/null --cacert /run/nova-outside/issued.pem https://${name}/missing/$i; done`);
      interface Traffic { total: { requests: number; failed: number }; missing: unknown[]; pages: unknown[] }
      let t: Traffic | undefined;
      for (const end = Date.now() + 90_000; Date.now() < end; await page.waitForTimeout(1000)) {
        t = await wish<Traffic>(page, 'domains.traffic', { id, period: 'hour' });
        if (t.missing.length >= 1 && t.total.requests >= 70) break;
      }
      expect(t!.total.requests, JSON.stringify(t).slice(0, 800)).toBeGreaterThanOrEqual(70);
      expect(t!.missing.length).toBeGreaterThan(0);
    });

    if (present) {
      await test.step('a site from before is taken over and given back', async () => {
        const old = 'old.trial.example';
        records([`${name} A ${self}`, `www.${name} A ${self}`, `${old} A ${self}`]);
        const first = () => visit(`https://${old}/x`, '--cacert', '/run/nova-outside/root.pem').body;
        expect(first()).toMatch(/^green \/x/);
        interface Site { names: string[]; file: string; special?: string[] }
        const { servers } = await wish<{ servers: { kind: string; sites: Site[] }[] }>(page, 'domains.find', {});
        const site = servers.find((x) => x.kind === kind)!.sites.find((x) => x.names.includes(old))!;
        expect(site, JSON.stringify(servers)).toBeTruthy();
        const would = await wish<{ before: object[]; after: Address[] }>(page, 'domains.entrance.compare', { kind, file: site.file });
        expect([would.before.length, would.after.length], 'a block for each port, one address').toEqual([2, 1]);
        await job(page, 'domains.entrance.adopt', { kind, file: site.file, names: site.names }, old);
        const { addresses } = await wish<{ addresses: Address[] }>(page, 'domains.overview', {});
        const taken = addresses.find((a) => a.name === old)!;
        await until(page, taken.id, 'works');
        expect(first(), 'its certificate stays').toMatch(/^green \/x/);
        expect(on('ls /etc/nginx/sites-enabled')).not.toMatch(/^old$/m);
        await job(page, 'domains.entrance.return', { address: taken.id, name: old }, old);
        expect(first()).toMatch(/^green \/x/);
        expect(visit(`https://${name}/`).body).toMatch(/^blue /);
      });
    }

    await test.step('the pages of the window', async () => {
      for (const place of ['', `address=${id}`]) {
        await page.goto('about:blank');
        await page.goto(`${url}/#/domains?${place}`);
        const win = page.getByRole('region', { name: /Domains/ }).last();
        await expect(win.getByText(name).first()).toBeVisible();
        await page.waitForTimeout(700);
        await page.screenshot({ path: `test-results/domains-${kind}-${place ? 'one' : 'all'}.png` });
        expect(await win.getByText(/Something went wrong|ran into a problem/).count(), place).toBe(0);
      }
    });

    await test.step('a notice, and off and on again', async () => {
      await wish(page, 'domains.notice.set', { id, name, notice: 'maintenance', text: 'Back at noon' }, name);
      const got = visit(`https://${name}/`);
      expect(got.code).toBe(503);
      expect(got.body).toContain('Back at noon');
      await wish(page, 'domains.notice.set', { id, name, notice: 'none' }, name);
      expect(visit(`https://${name}/`).code).toBe(200);
      await wish(page, 'domains.disconnect', { id });
      expect(visit(`https://${name}/`).body).not.toMatch(/^blue/);
      await wish(page, 'domains.disconnect.back', { id });
      await until(page, id, 'works');
      expect(visit(`https://${name}/`).body).toMatch(/^blue /);
    });
    // One for the connection, one that was asked for, and none by itself.
    expect(Number(on('sudo journalctl _SYSTEMD_INVOCATION_ID=$(systemctl show -P InvocationID nova-outside-ca) --no-pager | grep -c "Issued certificate"').trim())).toBe(2);
    console.log(on('systemctl show nova-core nova-names nova-preview nova-helper -p Id -p MemoryPeak; sudo journalctl -u "nova-*" -p warning --since -15min --no-pager | tail -20; true'));
    expect(bad).toEqual([]);

    await test.step('NOVA goes, the addresses stay', async () => {
      const shown = serial(name);
      const said = on('sudo nova remove --yes --data delete 2>&1');
      console.log(said);
      // Also with Caddy, which cannot reach the real authorities here: it has the certificate of NOVA.
      expect(visit(`https://${name}/`).body).toMatch(/^blue /);
      expect(visit(`https://www.${name}/`).code).toBe(301);
      expect(serial(name)).toBe(shown);
      if (!present) return;
      expect(visit(`https://old.trial.example/x`, '--cacert', '/run/nova-outside/root.pem').body).toMatch(/^green /);
      expect(files()).toBe(before);
    });
  });
}
