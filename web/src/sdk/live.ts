import { isIdle } from './activity.ts';
import { localFault, NovaFault, toFault, type Fault } from './fault.ts';
import { store, uuid } from './store.ts';
import { transport, type SocketLike } from './transport.ts';

export interface Hello {
  version: string;
  claimed: boolean;
  signedIn: boolean;
  serverName: string;
  label: string;
  mode: string;
  /** Start of the server process; optional, lets the desktop report a restart. */
  startedAt?: string;
  /** Root has started a recovery on the console and a code waits. */
  reset?: boolean;
  /** False: this address is not protected, so no secret may be typed here. */
  safe?: boolean;
  /** The address is a name, so it can have passkeys. */
  passkeys?: boolean;
  /** A disk of the server has no room left (STO-04). */
  diskFull?: boolean;
  /** NOVA runs only with its most important parts (UPD-06). */
  safeMode?: boolean;
  /** Only in builds for development: signing in without proof. */
  dev?: boolean;
}

/**
 * idle: not signed in. connecting: first attempt. live / slow: working.
 * lost: trying again. limited: the network refuses the live channel, wishes go over HTTP.
 */
export type Phase = 'idle' | 'connecting' | 'live' | 'slow' | 'lost' | 'limited';

export interface Connection {
  phase: Phase;
  /** Round trip in milliseconds, smoothed. */
  delayMs: number | null;
  /** When the last sign of life arrived. */
  lastAt: number;
  lostAt: number | null;
  retryAt: number | null;
}

export interface RequestOptions {
  confirm?: { object: string };
  idem?: string;
  /** A read without effect: never repeated by the channel, the cache asks again. */
  reading?: boolean;
  signal?: AbortSignal;
  timeoutMs?: number;
}

export interface StreamHandlers {
  /** Only follows something: when Core stops, it is asked for again after the last number, as after a break. */
  follow?: boolean;
  onMessage?(data: unknown, seq: number | null): void;
  onBinary?(bytes: Uint8Array): void;
  /** Too much was missed. Ask for a fresh state. */
  onGap?(): void;
  onEnd?(fault: Fault | null): void;
  /** The subscription was sent. `again` after a break or a pause. */
  onOpen?(again: boolean): void;
}

export interface Subscription {
  /** Control message into the stream. False if there is no connection. */
  send(data: unknown): boolean;
  sendBinary(bytes: Uint8Array): boolean;
  pause(): void;
  resume(): void;
  close(): void;
  readonly open: boolean;
}

interface Pending {
  action: string;
  input: unknown;
  opts: RequestOptions;
  resolve(v: unknown): void;
  reject(e: unknown): void;
  timer: ReturnType<typeof setTimeout>;
}

interface Sub {
  id: number;
  stream: string;
  input: unknown | (() => unknown);
  h: StreamHandlers;
  last: number | null;
  /** Last number on this connection; numbers may start again after a restart. */
  lastHere: number;
  wanted: boolean;
  sent: boolean;
  opened: boolean;
}

const OPEN = 1;
export const TIMES = { ping: 2000, pingHidden: 20_000, dead: 4500, opening: 5000, slow: 500, recover: 10_000, limitedRetry: 30_000, coreAway: 2000, wish: 60_000 };

export class Live {
  readonly state = store<Connection>({ phase: 'idle', delayMs: null, lastAt: 0, lostAt: null, retryAt: null });
  /** Set when another version runs on the server than the one this page came from. */
  readonly newVersion = store<string | null>(null);
  onSignedOut: () => void = () => {};
  /** The screen of this browser is locked (IAM-07). */
  onLocked: () => void = () => {};
  onRestart: () => void = () => {};
  /** The right for an open stream has ended. */
  onWithdrawn: () => void = () => {};

  private socket: SocketLike | null = null;
  private nextId = 1;
  private pending = new Map<number, Pending>();
  private subs = new Set<Sub>();
  private byId = new Map<number, Sub>();
  private attempt = 0;
  private refused = 0;
  private wasOpen = false;
  private running = false;
  /** Counts the starts. A wish of a former session must not end the present one. */
  period = 0;
  private tickTimer: ReturnType<typeof setTimeout> | undefined;
  private retryTimer: ReturnType<typeof setTimeout> | undefined;
  private openTimer: ReturnType<typeof setTimeout> | undefined;
  private lastTick = 0;
  private hello: Hello | null = null;

  /** Reads the greeting of the server and compares it with the former one. */
  async greet(): Promise<Hello> {
    const r = await transport().fetch('/api/v1/hello', { signal: AbortSignal.timeout(TIMES.opening) });
    if (!r.ok) throw new TypeError(`hello ${r.status}`);
    const h = (await r.json()) as Hello;
    const old = this.hello;
    this.hello = h;
    // Before the sign-in a public address does not tell its version (INS-08).
    if (old?.version && h.version && old.version !== h.version) this.newVersion.set(h.version);
    if (old?.startedAt && h.startedAt && old.startedAt !== h.startedAt) this.onRestart();
    return h;
  }

  start() {
    if (this.running) return;
    this.running = true;
    this.period++;
    this.attempt = this.refused = 0;
    this.patch({ phase: 'connecting', lastAt: Date.now(), lostAt: null, retryAt: null });
    addEventListener('online', this.now);
    addEventListener('offline', this.gone);
    document.addEventListener('visibilitychange', this.look);
    this.connect();
  }

  stop() {
    this.running = false;
    removeEventListener('online', this.now);
    removeEventListener('offline', this.gone);
    document.removeEventListener('visibilitychange', this.look);
    clearTimeout(this.retryTimer);
    this.drop();
    this.patch({ phase: 'idle', retryAt: null, lostAt: null, delayMs: null });
  }

  /** Tries again at once instead of waiting for the next attempt. */
  readonly now = () => {
    if (this.running && !this.socket) {
      clearTimeout(this.retryTimer);
      void this.retry();
    }
  };

  private readonly gone = () => {
    if (this.running && this.socket) this.lose();
  };

  private readonly look = () => {
    if (!document.hidden && this.socket?.readyState === OPEN) this.tick();
    else if (!document.hidden) this.now();
  };

  private patch(p: Partial<Connection>) {
    this.state.set((s) => ({ ...s, ...p }));
  }

  private connect() {
    let s: SocketLike;
    try {
      s = transport().socket('/api/v1/live');
    } catch {
      return this.lose();
    }
    this.socket = s;
    this.wasOpen = false;
    s.binaryType = 'arraybuffer';
    this.openTimer = setTimeout(() => this.socket === s && this.lose(), TIMES.opening);
    s.onopen = () => {
      if (this.socket !== s) return s.close();
      clearTimeout(this.openTimer);
      this.wasOpen = true;
      this.attempt = this.refused = 0;
      this.patch({ phase: 'live', lastAt: Date.now(), lostAt: null, retryAt: null, delayMs: null });
      for (const sub of this.subs) if (sub.wanted) this.open(sub);
      this.lastTick = 0;
      this.tick();
    };
    s.onmessage = (e) => this.socket === s && this.receive(e.data);
    s.onclose = s.onerror = () => {
      if (this.socket === s) this.lose();
    };
  }

  /** Forgets the socket without planning a new one. */
  private drop() {
    clearTimeout(this.openTimer);
    clearTimeout(this.tickTimer);
    const s = this.socket;
    this.socket = null;
    if (s) {
      s.onopen = s.onmessage = s.onclose = s.onerror = null;
      try {
        s.close();
      } catch {
        // It was already closed.
      }
    }
    this.byId.clear();
    for (const sub of this.subs) sub.sent = false;
    const open = [...this.pending.values()];
    this.pending.clear();
    for (const p of open) {
      clearTimeout(p.timer);
      if (this.running) void this.recover(p);
      else p.reject(localFault('signedOut'));
    }
  }

  private lose() {
    if (!this.wasOpen) this.refused++;
    this.drop();
    if (!this.running) return;
    const { phase, lostAt } = this.state.get();
    const wait = phase === 'limited' ? TIMES.limitedRetry : Math.min(15_000, 500 * 2 ** this.attempt) * (0.85 + Math.random() * 0.3);
    this.attempt++;
    this.patch({ phase: phase === 'limited' ? 'limited' : 'lost', lostAt: lostAt ?? Date.now(), retryAt: Date.now() + wait, delayMs: null });
    clearTimeout(this.retryTimer);
    this.retryTimer = setTimeout(() => void this.retry(), wait);
  }

  private async retry() {
    // The session comes first: after a long sleep there may be nothing to continue.
    try {
      const h = await this.greet();
      if (!this.running || this.socket) return;
      if (!h.signedIn) return this.onSignedOut();
      if (this.refused >= 2) this.patch({ phase: 'limited', lastAt: Date.now(), lostAt: null, retryAt: null });
    } catch {
      if (!this.running || this.socket) return;
      if (this.state.get().phase === 'limited') this.patch({ phase: 'lost' });
      this.wasOpen = true; // The server is unreachable; that says nothing about WebSockets.
      return this.lose();
    }
    this.connect();
  }

  private tick() {
    clearTimeout(this.tickTimer);
    const now = Date.now();
    const every = document.hidden ? TIMES.pingHidden : TIMES.ping;
    const { lastAt } = this.state.get();
    const slept = this.lastTick === 0 || now - this.lastTick > every * 2;
    if (!slept && now - lastAt > (document.hidden ? TIMES.pingHidden * 2 : TIMES.dead)) return this.lose();
    if (slept && this.lastTick !== 0) this.patch({ lastAt: now - TIMES.ping });
    this.lastTick = now;
    this.raw({ t: 'ping', at: now });
    this.tickTimer = setTimeout(() => this.tick(), every);
  }

  private raw(frame: unknown): boolean {
    if (this.socket?.readyState !== OPEN) return false;
    this.socket.send(JSON.stringify(frame));
    return true;
  }

  private heardAt = 0;
  private heard() {
    // Every message is a sign of life, but the display needs to know only once a second.
    const now = Date.now();
    if (now - this.heardAt > 1000) {
      this.heardAt = now;
      this.patch({ lastAt: now });
    }
  }

  private receive(data: unknown) {
    this.heard();
    if (data instanceof ArrayBuffer) {
      if (data.byteLength >= 4) this.byId.get(new DataView(data).getUint32(0))?.h.onBinary?.(new Uint8Array(data, 4));
      return;
    }
    let m: { t: string; id?: number; seq?: number; data?: unknown; error?: Fault; at?: number };
    try {
      m = JSON.parse(String(data));
    } catch {
      return;
    }
    const sub = m.id === undefined ? undefined : this.byId.get(m.id);
    switch (m.t) {
      case 'result': {
        const p = this.pending.get(m.id ?? -1);
        if (!p) return;
        this.pending.delete(m.id!);
        clearTimeout(p.timer);
        if (m.error) p.reject(new NovaFault(m.error));
        else p.resolve(m.data);
        return;
      }
      case 'msg':
        if (!sub) return;
        if (m.seq !== undefined) {
          if (m.seq <= sub.lastHere) return;
          sub.last = sub.lastHere = m.seq;
        }
        return sub.h.onMessage?.(m.data, m.seq ?? null);
      case 'gap':
        return sub?.h.onGap?.();
      case 'end':
        if (!sub) return;
        this.byId.delete(sub.id);
        if (sub.h.follow && m.error?.code === 'PART-UNAVAILABLE' && m.error.data?.['part'] === 'core') {
          sub.sent = false;
          setTimeout(() => this.subs.has(sub) && sub.wanted && this.open(sub), TIMES.coreAway);
          return;
        }
        this.subs.delete(sub);
        sub.wanted = sub.sent = false;
        if (m.error?.code === 'SIGNED-OUT') this.onSignedOut();
        if (m.error?.code === 'LOCKED') this.onLocked();
        if (m.error?.code === 'WITHDRAWN') this.onWithdrawn();
        return sub.h.onEnd?.(m.error ?? null);
      case 'signedOut':
        return this.onSignedOut();
      case 'locked':
        return this.onLocked();
      case 'pong': {
        const d = Math.max(0, Date.now() - (m.at ?? Date.now()));
        const old = this.state.get().delayMs;
        const delayMs = Math.round(old === null ? d : old * 0.6 + d * 0.4);
        return this.patch({ delayMs, lastAt: Date.now(), phase: delayMs > TIMES.slow ? 'slow' : 'live' });
      }
    }
  }

  async request(action: string, input: unknown, opts: RequestOptions = {}): Promise<unknown> {
    opts.signal?.throwIfAborted();
    // Only an ordinary answer can set or remove the session cookie.
    if (this.socket?.readyState !== OPEN || /^(iam|prm\.invite)\./.test(action)) return this.viaHttp(action, input, opts);
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(localFault(opts.reading ? 'slow' : 'unknown'));
      }, opts.timeoutMs ?? TIMES.wish);
      this.pending.set(id, { action, input, opts, resolve, reject, timer });
      opts.signal?.addEventListener('abort', () => {
        if (this.pending.delete(id)) {
          clearTimeout(timer);
          reject(localFault('cancelled'));
        }
      }, { once: true });
      this.raw({ t: 'wish', id, action, input, confirm: opts.confirm, idem: opts.idem, idle: isIdle() || undefined });
    });
  }

  private async viaHttp(action: string, input: unknown, o: RequestOptions): Promise<unknown> {
    const limit = AbortSignal.timeout(o.timeoutMs ?? TIMES.wish);
    let r: Response;
    try {
      r = await transport().fetch(`/api/v1/wish/${encodeURIComponent(action)}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Nova': '1', ...(isIdle() ? { 'X-Nova-Idle': '1' } : {}) },
        body: JSON.stringify({ input, confirm: o.confirm, idem: o.idem }),
        signal: o.signal ? AbortSignal.any([o.signal, limit]) : limit,
      });
    } catch (e) {
      if (o.signal?.aborted) throw localFault('cancelled');
      if (limit.aborted) throw localFault(o.reading ? 'slow' : 'unknown');
      throw localFault('offline', String(e));
    }
    const body = (await r.json().catch(() => null)) as { data?: unknown; error?: Fault } | null;
    if (body?.error) throw new NovaFault({ status: r.status, ...body.error });
    if (!r.ok || !body) throw localFault('strange', `HTTP ${r.status}`);
    return body.data;
  }

  /**
   * The connection broke while a wish was on its way. The mark of the wish makes
   * a repetition harmless, so it is asked again for a few seconds, never later.
   */
  private async recover(p: Pending) {
    if (p.opts.reading) return p.reject(localFault('offline'));
    for (const until = Date.now() + TIMES.recover; ; ) {
      try {
        return p.resolve(await this.viaHttp(p.action, p.input, p.opts));
      } catch (e) {
        const f = toFault(e);
        if (f.code !== 'OFFLINE') return p.reject(f);
        if (Date.now() > until || !p.opts.idem) return p.reject(localFault('unknown'));
        await new Promise((r) => setTimeout(r, 700));
      }
    }
  }

  subscribe(stream: string, input: unknown | (() => unknown), h: StreamHandlers, after?: number): Subscription {
    const sub: Sub = { id: 0, stream, input, h, last: after ?? null, lastHere: 0, wanted: true, sent: false, opened: false };
    this.subs.add(sub);
    this.open(sub);
    // eslint-disable-next-line @typescript-eslint/no-this-alias -- the getters below have their own this
    const live = this;
    return {
      send: (data) => sub.sent && live.raw({ t: 'in', id: sub.id, data }),
      sendBinary(bytes) {
        if (!sub.sent || live.socket?.readyState !== OPEN) return false;
        const f = new Uint8Array(bytes.length + 4);
        new DataView(f.buffer).setUint32(0, sub.id);
        f.set(bytes, 4);
        live.socket.send(f);
        return true;
      },
      pause() {
        if (!sub.wanted) return;
        sub.wanted = false;
        live.end(sub);
      },
      resume() {
        if (sub.wanted || !live.subs.has(sub)) return;
        sub.wanted = true;
        live.open(sub);
      },
      close() {
        sub.wanted = false;
        live.end(sub);
        live.subs.delete(sub);
      },
      get open() {
        return sub.sent;
      },
    };
  }

  private open(sub: Sub) {
    if (sub.sent || this.socket?.readyState !== OPEN) return;
    sub.id = this.nextId++;
    sub.lastHere = 0;
    this.byId.set(sub.id, sub);
    const input = typeof sub.input === 'function' ? (sub.input as () => unknown)() : sub.input;
    sub.sent = this.raw({ t: 'sub', id: sub.id, stream: sub.stream, input, after: sub.last ?? undefined, idle: isIdle() || undefined });
    const again = sub.opened;
    sub.opened = true;
    sub.h.onOpen?.(again);
  }

  private end(sub: Sub) {
    if (!sub.sent) return;
    this.raw({ t: 'unsub', id: sub.id });
    this.byId.delete(sub.id);
    sub.sent = false;
  }
}

export const live = new Live();
export const newIdem = uuid;
