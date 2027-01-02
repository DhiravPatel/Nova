import { useCallback, useEffect, useRef, useState } from 'react';
import { localFault, type Fault } from './fault.ts';
import { live, type StreamHandlers, type Subscription } from './live.ts';
import { fits, stable } from './store.ts';
import { useWindow } from './window.ts';

export interface NovaEvent {
  id: number;
  at: string;
  name: string;
  module: string;
  object: ObjectRef;
  data: Record<string, unknown>;
}
export interface ObjectRef {
  kind: string;
  id: string;
  name: string;
  project?: string;
}

/** One subscription for many listeners. A new listener receives the last message if `replay` is set. */
interface Shared {
  sub: Subscription;
  listeners: Set<StreamHandlers>;
  last?: { data: unknown; seq: number | null };
}
const shared = new Map<string, Shared>();

export function share(stream: string, input: unknown, h: StreamHandlers, replay = false): () => void {
  const key = `${stream} ${stable(input)}`;
  let s = shared.get(key);
  if (!s) {
    const listeners = new Set<StreamHandlers>();
    const made: Shared = { listeners, sub: undefined as never };
    shared.set(key, (s = made));
    const all = (fn: (h: StreamHandlers) => void) => [...listeners].forEach(fn);
    made.sub = live.subscribe(stream, input, {
      follow: true,
      onMessage(data, seq) {
        made.last = { data, seq };
        all((l) => l.onMessage?.(data, seq));
      },
      onGap: () => all((l) => l.onGap?.()),
      onOpen: (again) => all((l) => l.onOpen?.(again)),
      onEnd(f) {
        if (shared.get(key) === made) shared.delete(key);
        all((l) => l.onEnd?.(f));
      },
    });
  }
  const mine = s;
  mine.listeners.add(h);
  if (replay && mine.last) h.onMessage?.(mine.last.data, mine.last.seq);
  return () => {
    mine.listeners.delete(h);
    if (mine.listeners.size) return;
    if (shared.get(key) === mine) shared.delete(key);
    mine.sub.close();
  };
}

// ---- Events ----------------------------------------------------------------

type EventListener = { patterns: string[]; fn(e: NovaEvent): void; gap?(): void };
const listeners = new Set<EventListener>();
let leave: (() => void) | null = null;

function follow() {
  leave ??= share('events', {}, {
    onMessage(d) {
      const e = d as NovaEvent;
      for (const l of [...listeners]) if (l.patterns.some((p) => fits(p, e.name))) l.fn(e);
    },
    onGap: () => [...listeners].forEach((l) => l.gap?.()),
    onEnd() {
      leave = null;
      if (listeners.size) setTimeout(() => listeners.size && follow(), 3000);
    },
  });
}

/** Listens to events outside of components. `gap` is called when events were missed. */
export function onEvent(patterns: string | string[], fn: (e: NovaEvent) => void, gap?: () => void): () => void {
  const l: EventListener = { patterns: [patterns].flat(), fn, gap };
  listeners.add(l);
  follow();
  return () => {
    listeners.delete(l);
    if (!listeners.size) {
      leave?.();
      leave = null;
    }
  };
}

/** Calls fn for events such as 'file.saved' or 'container.*'. The same event can arrive twice. */
export function useEvent(patterns: string | string[], fn: (e: NovaEvent) => void): void {
  const latest = useRef(fn);
  latest.current = fn;
  const key = [patterns].flat().join(' ');
  useEffect(() => onEvent(key.split(' '), (e) => latest.current(e)), [key]);
}

// ---- Streams ---------------------------------------------------------------

export interface StreamOptions {
  enabled?: boolean;
  /** Default 'pause': a hidden window causes no traffic, and continues after the last number when shown. */
  whenHidden?: 'pause' | 'keep';
  /** For streams whose every message is a complete picture: equal subscriptions of several windows become one. */
  shared?: boolean;
  /** Too much was missed: throw away what you have and ask for a fresh state. */
  onGap?: () => void;
}

export interface StreamState {
  /** opening: nothing came yet. paused: window hidden or paused by the person. */
  status: 'opening' | 'live' | 'paused' | 'ended';
  fault: Fault | null;
  /** Control message into the stream. */
  send(data: unknown): boolean;
  /** Every live view can be paused by the person. */
  paused: boolean;
  setPaused(p: boolean): void;
  /** Starts again after the end. */
  retry(): void;
}

/** Follows a stream as long as the window is visible. Collect the messages with useState or a ref. */
export function useStream<Msg = unknown>(stream: string, input: unknown, onMessage: (data: Msg, seq: number | null) => void, opts: StreamOptions = {}): StreamState {
  const { visible } = useWindow();
  const { enabled = true, whenHidden = 'pause', shared: together = false } = opts;
  const [paused, setPaused] = useState(false);
  const [round, setRound] = useState(0);
  const [end, setEnd] = useState<{ fault: Fault | null } | null>(null);
  const [heard, setHeard] = useState(false);
  const latest = useRef({ onMessage, onGap: opts.onGap });
  latest.current = { onMessage, onGap: opts.onGap };
  const sub = useRef<Subscription | null>(null);
  const run = !paused && (visible || whenHidden === 'keep');
  const running = useRef(run);
  running.current = run;
  const key = stable(input);

  useEffect(() => {
    if (!enabled) return;
    setEnd(null);
    setHeard(false);
    let first = true;
    const h: StreamHandlers = {
      follow: true,
      onMessage(d, seq) {
        if (first) setHeard(true);
        first = false;
        latest.current.onMessage(d as Msg, seq);
      },
      onGap: () => latest.current.onGap?.(),
      onEnd: (fault) => setEnd({ fault }),
    };
    if (together) return; // handled below
    const s = live.subscribe(stream, JSON.parse(key) as unknown, h);
    sub.current = s;
    if (!running.current) s.pause();
    return () => {
      s.close();
      sub.current = null;
    };
  }, [stream, key, enabled, round, together]);

  useEffect(() => {
    if (!sub.current) return;
    if (run) sub.current.resume();
    else sub.current.pause();
  }, [run]);

  useEffect(() => {
    if (!enabled || !together || !run) return;
    return share(stream, JSON.parse(key) as unknown, {
      onMessage(d, seq) {
        setHeard(true);
        latest.current.onMessage(d as Msg, seq);
      },
      onGap: () => latest.current.onGap?.(),
      onEnd: (fault) => setEnd({ fault }),
    }, true);
  }, [stream, key, enabled, round, together, run]);

  return {
    status: end ? 'ended' : !run || !enabled ? 'paused' : heard ? 'live' : 'opening',
    fault: end?.fault ?? null,
    send: useCallback((data) => sub.current?.send(data) ?? false, []),
    paused,
    setPaused,
    retry: useCallback(() => setRound((r) => r + 1), []),
  };
}

export interface Channel {
  /** Bytes to the server. False if the connection is broken; nothing is kept. */
  write(bytes: Uint8Array | string): boolean;
  /** Control message, for example { resize: { cols, rows } }. */
  send(data: unknown): boolean;
  close(): void;
}
export interface ChannelHandlers {
  onBytes(bytes: Uint8Array): void;
  onMessage?(data: unknown): void;
  /** Open, and open again after a break. */
  onOpen?(again: boolean): void;
  onEnd?(fault: Fault | null): void;
  onGap?(): void;
}

/**
 * A two-way stream of bytes, for terminals. It is opened again by itself after a
 * break; give a function as input to continue at the right place then.
 */
export function openChannel(stream: string, input: unknown | (() => unknown), h: ChannelHandlers): Channel {
  const s = live.subscribe(stream, input, { onBinary: (b) => h.onBytes(b), onMessage: (d) => h.onMessage?.(d), onOpen: (a) => h.onOpen?.(a), onEnd: (f) => h.onEnd?.(f), onGap: () => h.onGap?.() });
  const text = new TextEncoder();
  return { write: (b) => s.sendBinary(typeof b === 'string' ? text.encode(b) : b), send: (d) => s.send(d), close: () => s.close() };
}

/**
 * A stream that is started once and never again by itself. After a break an
 * ordinary stream is asked anew; a statement for a database would then run a
 * second time. This one ends with a fault instead.
 */
export function openOnce(stream: string, input: unknown, h: { onMessage(data: unknown): void; onEnd(fault: Fault | null): void }): { close(): void } {
  let over = false;
  const end = (f: Fault | null) => {
    if (over) return;
    over = true;
    leave();
    s.close();
    h.onEnd(f);
  };
  const s = live.subscribe(stream, input, { onMessage: (d) => !over && h.onMessage(d), onEnd: end });
  // The state changes to "lost" before anything is asked again.
  const leave = live.state.on(() => !['live', 'slow'].includes(live.state.get().phase) && end(localFault('unknown')));
  if (!s.open) queueMicrotask(() => end(localFault('offline')));
  return {
    close() {
      over = true;
      leave();
      s.close();
    },
  };
}
