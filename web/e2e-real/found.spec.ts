import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url } from './real.ts';

/**
 * INS-13 on an installed package: a program behind nginx that was there before NOVA.
 * It expects a server nobody has claimed, the account "robin" and nginx.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(180_000);

const unit = `[Service]
User=robin
WorkingDirectory=/var/www/nv-found
ExecStart=/usr/bin/python3 -m http.server 4791 --bind 127.0.0.1
[Install]
WantedBy=multi-user.target
`;
const site = 'server { listen 4792; server_name found.example.com; location / { proxy_pass http://127.0.0.1:4791; } }\n';
/** Everything that must not change. */
const state = () => on('sudo sh -c "find /var/www/nv-found /etc/nginx/conf.d /etc/systemd/system/nv-found.service -printf \'%p %s %T@ %m %u\\n\' | sort; systemctl show -p MainPID nv-found nginx"');

test.beforeAll(() => {
  on('sudo mkdir -p /var/www/nv-found && sudo chown robin /var/www/nv-found');
  on('sudo -u robin sh -c "cat > /var/www/nv-found/index.html"', '<h1>found</h1>');
  on('sudo tee /etc/systemd/system/nv-found.service >/dev/null', unit);
  on('sudo tee /etc/nginx/conf.d/nv-found.conf >/dev/null', site);
  on('sudo systemctl daemon-reload && sudo systemctl enable -q --now nv-found && sudo systemctl reload nginx');
});
test.afterAll(() => {
  on('sudo systemctl disable -q --now nv-found; sudo rm -rf /etc/systemd/system/nv-found.service /etc/nginx/conf.d/nv-found.conf /var/www/nv-found; sudo systemctl daemon-reload; sudo systemctl reload nginx');
});

test('INS-13-T01: finds, adopts and releases without a change of the server', async ({ browser }) => {
  const before = state();
  const page = await claimed(browser);
  await page.goto(`${url}/#/welcome?tab=found`);
  const began = Date.now();
  const row = page.getByRole('listitem', { name: 'nv-found', exact: true }).first();
  await expect(row).toBeVisible();
  console.log(`first seen after ${Date.now() - began} ms`);
  await expect(row.getByText('Certain')).toBeVisible();
  await row.getByRole('button', { name: 'Why NOVA thinks so' }).click();
  await expect(row.getByText(/The website found\.example\.com forwards to port 4791/)).toBeVisible();
  await expect(row.getByText('The service nv-found works in this folder.')).toBeVisible();
  await row.getByRole('button', { name: 'Adopt nv-found' }).click();
  await expect(row.getByText('In NOVA')).toBeVisible();
  await row.getByRole('button', { name: 'Release nv-found' }).click();
  await expect(row.getByRole('button', { name: 'Adopt nv-found' })).toBeVisible();
  expect(state()).toBe(before);
});
