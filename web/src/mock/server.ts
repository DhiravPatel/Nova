import type { Fault } from '@/sdk/fault.ts';
import { NovaFault } from '@/sdk/fault.ts';
import type { Job } from '@/sdk/jobs.ts';
import type { Hello } from '@/sdk/live.ts';
import type { Me } from '@/sdk/me.ts';
import type { NovaEvent } from '@/sdk/streams.ts';
import type { SocketLike, Transport } from '@/sdk/transport.ts';

/** What a handler knows about its wish. */
export interface MockCall {
  /** Throws CONFIRM like the kernel, until the browser sends the name of the object. */
  confirm(risk: 'Disrupt' | 'Destroy' | 'Critical', object: string): void;
  /** Throws IDENTITY until iam.confirm was called in the last five minutes. The mock code is 123456. */
  fresh(): void;
  action: string;
  server: MockServer;
}
export type Handler = (input: any, call: MockCall) => unknown; // eslint-disable-line @typescript-eslint/no-explicit-any -- inputs are free here
export interface MockStream {
  after: number | null;
  /** Sends a message; the number counts up by itself. */
  send(data: unknown): void;
  bytes(b: Uint8Array | string): void;
  gap(): void;
  end(fault?: Fault): void;
  onIn(fn: (data: unknown) => void): void;
  onBytes(fn: (b: Uint8Array) => void): void;
}
/** Returns what has to be cleaned up at the end. */
export type StreamHandler = (input: any, s: MockStream) => void | (() => void); // eslint-disable-line @typescript-eslint/no-explicit-any -- as above
export interface MockApi {
  handle(action: string, fn: Handler): void;
  stream(name: string, fn: StreamHandler): void;
  /** Announces an event to all listeners. */
  emit(name: string, object?: Partial<NovaEvent['object']>, data?: Record<string, unknown>): void;
  /** Creates or changes a job. */
  job(j: Partial<Job> & { id: string }): Job;
  server: MockServer;
}

/** Answers of an invented server for one application: export default defineMock(({ handle }) => { … }) in src/apps/<id>/mock.ts. */
export const defineMock = (fn: (api: MockApi) => void) => fn;
/** throw fault('FIL-03-E1', 'This name is already taken.', { status: 409 }) */
export const fault = (code: string, message: string, more: Partial<Fault> = {}): NovaFault => new NovaFault({ code, message, status: 409, ...more });

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
const plain = (f: unknown): Fault => {
  if (f instanceof NovaFault) return { code: f.code, message: f.message, status: f.status, work: f.work, next: f.next, detail: f.detail, data: f.data };
  return { code: 'INTERNAL', message: 'The mock failed.', status: 500, detail: String(f) };
};

/** A whole server in the memory of the page. It speaks the protocol of docs/CONTRACT.md, so the real client is tested. */
export class MockServer implements MockApi {
  readonly server = this;
  online = true;
  /** The network lets requests through but no WebSocket. */
  sockets = true;
  delayMs = 15;
  hello: Hello = { version: '0.1.0', claimed: true, signedIn: true, serverName: 'web-1', label: 'production', mode: 'normal', startedAt: '2026-01-01T00:00:00Z' };
  me: Me = {
    person: { id: 'p1', name: 'Robin Example', account: 'robin', fullControl: true },
    roles: ['Owner'], permissions: [], session: { id: 's1', confirmedUntil: '' },
    server: { name: 'web-1', label: 'production', colour: 'red', production: true, lowMemory: false, version: '0.1.0', mode: 'normal' },
  };
  /** Every wish in order, for tests. */
  readonly log: { action: string; input: unknown; confirm?: { object: string }; idem?: string; via: 'live' | 'http' }[] = [];
  private handlers = new Map<string, Handler>();
  private streams = new Map<string, StreamHandler>();
  private open = new Set<MockSocket>();
  private confirmed = 0;
  private eventId = 0;
  readonly jobs = new Map<string, Job>();
  private seqs = new Map<string, number>();
  private watchers = new Map<string, Set<MockStream>>();
  private answers = new Map<string, Promise<unknown>>();

  constructor() {
    // Applications take these apart: defineMock(({ handle, emit }) => …).
    this.handle = this.handle.bind(this);
    this.stream = this.stream.bind(this);
    this.emit = this.emit.bind(this);
    this.job = this.job.bind(this);
    for (const name of ['events', 'jobs', 'notifications']) {
      const set = new Set<MockStream>();
      this.watchers.set(name, set);
      this.stream(name, (_, s) => {
        set.add(s);
        return () => set.delete(s);
      });
    }
    this.handle('me.get', () => structuredClone(this.me));
    this.handle('jobs.list', () => [...this.jobs.values()]);
    this.handle('jobs.get', ({ id }) => ({ ...this.need(this.jobs.get(id)), log: [`Started ${this.jobs.get(id)!.title}`, this.jobs.get(id)!.step].filter(Boolean) }));
    this.handle('jobs.stop', ({ id }) => void this.job({ id, state: 'stopping' }));
    this.handle('iam.confirm.options', () => ({ methods: ['code'] }));
    this.handle('iam.confirm', ({ code }) => {
      if (code !== '123456') throw fault('IAM-05-E1', 'That did not work, so nothing was changed.', { status: 403 });
      this.confirmed = Date.now() + 300_000;
      return { confirmedUntil: new Date(this.confirmed).toISOString() };
    });
    this.handle('iam.active', () => ({ idle: 43_200, limit: 2_592_000, lock: this.me.session.lock ?? 0 }));
    this.handle('iam.lock', () => void this.lock());
    this.handle('iam.lock.get', () => ({ locked: this.locked, why: this.lockWhy, shows: 'clock', name: this.me.person.name, methods: ['code'], left: 3 - this.wrong }));
    this.handle('iam.unlock', ({ code }) => {
      if (code === '123456') {
        this.locked = false;
        this.wrong = 0;
        return {};
      }
      if (++this.wrong < 3) throw fault('IAM-05-E1', 'That did not work, so nothing was changed.', { status: 403, data: { left: 3 - this.wrong } });
      this.locked = false;
      this.hello = { ...this.hello, signedIn: false };
      throw fault('IAM-07-E2', 'Too many attempts. Please sign in again.', { status: 401 });
    });
    this.handle('iam.signOut', () => {
      this.hello = { ...this.hello, signedIn: false };
    });
  }

  need<T>(v: T | undefined): T {
    if (v === undefined) throw fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404, next: 'Check the name, or ask an administrator.' });
    return v;
  }
  handle(action: string, fn: Handler) {
    this.handlers.set(action, fn);
  }
  stream(name: string, fn: StreamHandler) {
    this.streams.set(name, fn);
  }
  nextSeq(stream: string) {
    const n = (this.seqs.get(stream) ?? 0) + 1;
    this.seqs.set(stream, n);
    return n;
  }
  /** Sends one message to everybody who follows one of the three lasting streams. */
  tell(stream: 'events' | 'jobs' | 'notifications', data: unknown) {
    this.watchers.get(stream)!.forEach((s) => s.send(data));
  }
  emit(name: string, object: Partial<NovaEvent['object']> = {}, data: Record<string, unknown> = {}) {
    this.tell('events', { id: ++this.eventId, at: new Date().toISOString(), name, module: 'MCK', object: { kind: '', id: '', name: '', ...object }, data });
  }
  job(j: Partial<Job> & { id: string }): Job {
    const old = this.jobs.get(j.id);
    const now: Job = {
      kind: 'demo', title: 'Job', feature: 'DSK-08', object: { kind: '', id: '', name: '' }, state: 'running', step: '', done: 0, total: 0, unit: '', startedAt: new Date().toISOString(),
      canStop: true, stopEffect: 'What is finished so far stays.', person: this.me.person.id, ...old, ...j,
    };
    if (['succeeded', 'failed', 'stopped'].includes(now.state)) now.endedAt ??= new Date().toISOString();
    this.jobs.set(now.id, now);
    this.tell('jobs', now);
    return now;
  }

  async answer(action: string, input: unknown, confirm: { object: string } | undefined, idem: string | undefined, via: 'live' | 'http'): Promise<unknown> {
    this.log.push({ action, input, confirm, idem, via });
    const run = async () => {
      await wait(this.delayMs);
      if (!this.hello.signedIn && !/^(iam\.|prm\.invite\.(open|passkey|app|accept|decline)$)/.test(action)) throw fault('SIGNED-OUT', 'You are signed out.', { status: 401 });
      if (this.locked && !['iam.lock', 'iam.lock.get', 'iam.unlock', 'iam.signOut'].includes(action)) throw fault('LOCKED', 'The screen is locked.', { status: 423 });
      const fn = this.handlers.get(action);
      if (!fn) throw fault('NOT-FOUND', `The mock does not know ${action}.`, { status: 404 });
      return fn(structuredClone(input ?? {}), {
        action,
        server: this,
        confirm: (risk, object) => {
          if (confirm?.object !== object) throw fault('CONFIRM', 'This needs your confirmation.', { data: { action, risk, object, typed: risk !== 'Disrupt' } });
        },
        fresh: () => {
          if (Date.now() > this.confirmed) throw fault('IDENTITY', 'Show that it is you before this action.', { status: 403, data: { action } });
        },
      });
    };
    if (!idem) return run();
    let p = this.answers.get(idem);
    if (!p) this.answers.set(idem, (p = run()));
    return p;
  }

  /** Cuts every connection, as if the network cable was pulled. */
  cut() {
    this.online = false;
    for (const s of [...this.open]) s.silence();
  }
  /** Closes the live channels but stays reachable. */
  drop() {
    for (const s of [...this.open]) s.fail();
  }
  restore() {
    this.online = true;
  }
  endSession() {
    this.hello = { ...this.hello, signedIn: false };
    for (const s of [...this.open]) s.toBrowser({ t: 'signedOut' });
  }
  locked = false;
  private wrong = 0;
  private lockWhy = 'person';
  /** Locks the browser like the server does after a while, or after wrong answers. */
  lock(why = 'person') {
    if (this.locked) return;
    this.locked = true;
    this.lockWhy = why;
    for (const s of [...this.open]) s.toBrowser({ t: 'locked' });
  }
  streamFor = (name: string) => this.streams.get(name);
  sockets_ = this.open;

  readonly transport: Transport = {
    fetch: async (path, init) => {
      await wait(this.delayMs);
      if (!this.online) throw new TypeError('Failed to fetch');
      const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { 'Content-Type': 'application/json' } });
      if (path === '/api/v1/hello') return json(this.hello);
      const m = /^\/api\/v1\/wish\/(.+)$/.exec(path);
      if (!m || new Headers(init?.headers).get('X-Nova') !== '1') return json({ error: { code: 'NOT-FOUND', message: 'Unknown address.' } }, 404);
      const b = JSON.parse(String(init?.body)) as { input: unknown; confirm?: { object: string }; idem?: string };
      try {
        return json({ data: (await this.answer(decodeURIComponent(m[1]!), b.input, b.confirm, b.idem, 'http')) ?? null });
      } catch (e) {
        return json({ error: plain(e) }, plain(e).status ?? 500);
      }
    },
    socket: () => new MockSocket(this),
    upload: async (path, body, on) => {
      const m = /^\/api\/v1\/up\/([^?]+)\?input=(.*)$/.exec(path)!;
      for (let i = 1; i <= 4; i++) {
        await wait(this.delayMs);
        if (!this.online) throw new TypeError('network');
        on.progress((body.size * i) / 4, body.size);
      }
      try {
        const data = await this.answer(decodeURIComponent(m[1]!), { ...(JSON.parse(decodeURIComponent(m[2]!)) as object), body }, undefined, undefined, 'http');
        return { status: 200, text: `${JSON.stringify({ data: data ?? null })}\n` };
      } catch (e) {
        return { status: plain(e).status ?? 500, text: JSON.stringify({ error: plain(e) }) };
      }
    },
  };
}

export class MockSocket implements SocketLike {
  binaryType = 'arraybuffer';
  readyState = 0;
  onopen: ((e: never) => void) | null = null;
  onmessage: ((e: { data: unknown }) => void) | null = null;
  onclose: ((e: never) => void) | null = null;
  onerror: ((e: never) => void) | null = null;
  private subs = new Map<number, { stream: MockStream; clean?: () => void; in: ((d: unknown) => void)[]; bin: ((b: Uint8Array) => void)[] }>();
  private mute = false;
  private host: MockServer;

  constructor(host: MockServer) {
    this.host = host;
    setTimeout(() => {
      if (!host.online || !host.sockets) return this.fail();
      if (this.readyState !== 0) return;
      this.readyState = 1;
      host.sockets_.add(this);
      this.onopen?.({} as never);
    }, host.delayMs);
  }
  silence() {
    this.mute = true;
    this.clear();
  }
  fail() {
    if (this.readyState === 3) return;
    this.clear();
    this.readyState = 3;
    this.onclose?.({} as never);
  }
  close() {
    this.clear();
    this.readyState = 3;
  }
  private clear() {
    this.host.sockets_.delete(this);
    this.subs.forEach((s) => s.clean?.());
    this.subs.clear();
  }
  toBrowser(frame: unknown) {
    if (!this.mute && this.readyState === 1) this.onmessage?.({ data: JSON.stringify(frame) });
  }
  send(data: string | ArrayBufferView<ArrayBuffer>) {
    if (this.mute || this.readyState !== 1) return;
    if (typeof data !== 'string') {
      const b = new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
      const id = new DataView(b.buffer, b.byteOffset).getUint32(0);
      this.subs.get(id)?.bin.forEach((f) => f(b.slice(4)));
      return;
    }
    const m = JSON.parse(data) as { t: string; id: number; action: string; input: unknown; confirm?: { object: string }; idem?: string; stream: string; after?: number; data: unknown; at: number };
    if (m.t === 'ping') setTimeout(() => this.toBrowser({ t: 'pong', at: m.at }), this.host.delayMs);
    else if (m.t === 'wish') {
      this.host.answer(m.action, m.input, m.confirm, m.idem, 'live').then(
        (d) => this.toBrowser({ t: 'result', id: m.id, data: d ?? null }),
        (e: unknown) => this.toBrowser({ t: 'result', id: m.id, error: plain(e) }),
      );
    } else if (m.t === 'sub') this.subscribe(m);
    else if (m.t === 'in') this.subs.get(m.id)?.in.forEach((f) => f(m.data));
    else if (m.t === 'unsub') {
      this.subs.get(m.id)?.clean?.();
      this.subs.delete(m.id);
    }
  }
  private subscribe(m: { id: number; stream: string; input: unknown; after?: number }) {
    const fn = this.host.streamFor(m.stream);
    if (!fn) return this.toBrowser({ t: 'end', id: m.id, error: { code: 'NOT-FOUND', message: `The mock does not know ${m.stream}.` } });
    const inn: ((d: unknown) => void)[] = [];
    const bin: ((b: Uint8Array) => void)[] = [];
    const stream: MockStream = {
      after: m.after ?? null,
      send: (d) => this.toBrowser({ t: 'msg', id: m.id, seq: this.host.nextSeq(m.stream), data: d }),
      bytes: (b) => {
        const raw = typeof b === 'string' ? new TextEncoder().encode(b) : b;
        const f = new Uint8Array(raw.length + 4);
        new DataView(f.buffer).setUint32(0, m.id);
        f.set(raw, 4);
        if (!this.mute && this.readyState === 1) this.onmessage?.({ data: f.buffer });
      },
      gap: () => this.toBrowser({ t: 'gap', id: m.id }),
      end: (error) => {
        this.toBrowser({ t: 'end', id: m.id, error });
        this.subs.get(m.id)?.clean?.();
        this.subs.delete(m.id);
      },
      onIn: (f) => inn.push(f),
      onBytes: (f) => bin.push(f),
    };
    // What the browser sends before the handler runs waits for it, as on the server.
    const early: unknown[] = [];
    inn.push((d) => void early.push(d));
    const entry: { stream: MockStream; clean?: () => void; in: typeof inn; bin: typeof bin } = { stream, in: inn, bin };
    this.subs.set(m.id, entry);
    // Messages come after the subscription is known, as on a real connection.
    setTimeout(() => {
      if (!this.subs.has(m.id)) return;
      inn.length = 0;
      entry.clean = fn(m.input, stream) ?? undefined;
      for (const d of early) inn.forEach((f) => f(d));
    }, 0);
  }
}
