import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import { createHmac } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer, type AddressInfo } from 'node:net';
import { tmpdir, userInfo } from 'node:os';
import { join } from 'node:path';
import type { BrowserContext, CDPSession, Page } from '@playwright/test';

const bin = process.env['NOVA_BIN'] ?? '/tmp/nv-e2e';

/** A free port, or 0 if the wanted one is taken. */
const free = (port = 0) => new Promise<number>((done) => {
  const s = createServer().once('error', () => done(0)).listen(port, '127.0.0.1', () => {
    const at = (s.address() as AddressInfo).port;
    s.close(() => done(at));
  });
});

/** A NOVA of its own in an empty folder. */
export class Nova {
  readonly root = mkdtempSync(join(tmpdir(), 'nv-'));
  private p?: ChildProcess;
  log = '';
  port = 0;
  /** The port that NOVA itself knows; a tunnel may end elsewhere. */
  get inner() { return this.port; }
  readonly account = userInfo().username;
  constructor(private name = 'nova') {}
  get url() {
    return `http://localhost:${this.port}`;
  }
  private get env() {
    return { ...process.env, NOVA_PORT: String(this.port), NOVA_PREVIEW_PORT: String(this.port + 1) };
  }
  async start() {
    // Others work on this computer too, so the ports are whatever is free.
    do this.port = await free(); while (!(await free(this.port + 1)));
    this.p = spawn(join(bin, this.name), ['dev', this.root], { env: this.env, detached: true });
    const keep = (b: Buffer) => (this.log += b.toString());
    this.p.stderr!.on('data', keep);
    this.p.stdout!.on('data', keep);
    for (const end = Date.now() + 60_000; ; ) {
      if (this.p.exitCode !== null) throw new Error(`NOVA ended:\n${this.log}`);
      if (await fetch(`${this.url}/api/v1/hello`).then((r) => r.ok, () => false)) return;
      if (Date.now() > end) throw new Error(`NOVA did not start:\n${this.log}`);
      await new Promise((r) => setTimeout(r, 200));
    }
  }
  /** Runs `nova …` as root would on the console. */
  console(...args: string[]): string {
    return execFileSync(join(bin, this.name), args, { env: { ...this.env, NOVA_DEV_ROOT: this.root }, encoding: 'utf8', input: '' });
  }
  code(...args: string[]): string {
    const out = this.console(...args);
    const m = /#claim=([\w-]+)/.exec(out);
    if (!m) throw new Error(`no code in:\n${out}`);
    return m[1]!;
  }
  async stop() {
    const p = this.p;
    if (p && p.exitCode === null) {
      const over = new Promise((r) => p.once('exit', r));
      process.kill(-p.pid!, 'SIGTERM');
      await over;
    }
    rmSync(this.root, { recursive: true, force: true });
  }
}

/**
 * The installed NOVA behind NOVA_URL and NOVA_SSH, which has to be one that can be thrown away. A trial that begins
 * with a claimed one installs the package again, from the file NOVA_DEB on the server.
 */
class Installed {
  readonly url = process.env['NOVA_URL']!;
  readonly port = Number(new URL(this.url).port);
  readonly inner = 8443;
  readonly account = 'robin';
  private readonly ssh = process.env['NOVA_SSH']!.split(' ').filter(Boolean);
  private on(cmd: string) {
    return execFileSync(this.ssh[0]!, [...this.ssh.slice(1), cmd], { encoding: 'utf8', timeout: 120_000, input: '' });
  }
  private claimed = () => fetch(`${this.url}/api/v1/hello`).then(async (r) => (r.ok ? ((await r.json()) as { claimed: boolean }).claimed : undefined), () => undefined);
  async start() {
    if (await this.claimed()) this.on(`sudo sh -c 'nova remove --yes --data delete && dpkg -i ${process.env['NOVA_DEB'] ?? '/tmp/nvt-0.1.0.deb'}'`);
    for (const end = Date.now() + 60_000; (await this.claimed()) !== false; await new Promise((r) => setTimeout(r, 300))) {
      if (Date.now() > end) throw new Error('there is no unclaimed NOVA on the server');
    }
  }
  console(...args: string[]): string {
    return this.on(['sudo', 'nova', ...args.map((a) => `'${a.replaceAll("'", `'\\''`)}'`)].join(' '));
  }
  code(...args: string[]): string {
    const out = this.console(...args);
    const m = /#claim=([\w-]+)/.exec(out);
    if (!m) throw new Error(`no code in:\n${out}`);
    return m[1]!;
  }
  async stop() { /* it stays for whoever wants to look at it */ }
}
export type AnyNova = Nova | Installed;
/** The installed NOVA if one is named, otherwise one of its own on this computer. */
export const someNova = (): AnyNova => (process.env['NOVA_URL'] && process.env['NOVA_SSH'] ? new Installed() : new Nova());

/** A device with passkeys that always says yes. */
export async function device(context: BrowserContext, page: Page): Promise<{ cdp: CDPSession; id: string }> {
  const cdp = await context.newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  });
  return { cdp, id: authenticatorId };
}

/** Six digits of RFC 6238; written again here so that the test does not trust the product. */
export function totp(secret: string, at = Date.now()): string {
  const abc = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const c of secret.replace(/[^A-Z2-7]/g, '')) bits += abc.indexOf(c).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g)!.map((b) => parseInt(b, 2)));
  const n = Buffer.alloc(8);
  n.writeBigUInt64BE(BigInt(Math.floor(at / 30_000)));
  const h = createHmac('sha1', key).update(n).digest();
  const o = h[19]! & 15;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1_000_000).padStart(6, '0');
}
