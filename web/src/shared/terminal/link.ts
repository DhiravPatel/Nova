import { openChannel, toFault, type Channel, type Fault } from '@/sdk';

/** A shell as the server describes it (internal/worker/trm/keep/wire.go). */
export interface ShellInfo {
  id: string;
  account: string;
  shell: string;
  folder: string;
  project?: string;
  name?: string;
  program: string;
  busy: boolean;
  cols: number;
  rows: number;
  viewers: number;
  startedAt: string;
  activeAt: string;
  endsAt?: string;
  overdue?: boolean;
  state: 'running' | 'ended';
  endedAt?: string;
  exitCode?: number;
  signal?: string;
  reason?: string;
}

interface Attached {
  from: number;
  live: number;
  inputAt: number;
  reset: boolean;
  info: ShellInfo;
}
interface Message {
  attached?: Attached;
  info?: ShellInfo;
  inputAt?: number;
  skipped?: number;
}

export interface LinkHandlers {
  /** Output of the shell. `old`: a repetition; questions in it must not be answered again. */
  onOutput(bytes: Uint8Array, old: boolean): void;
  /** Prepares the screen (cursor keys, colours …); not part of the output. */
  onPrepare(bytes: Uint8Array): void;
  /** The screen has to be cleared, because everything comes again. */
  onReset(): void;
  onInfo(i: ShellInfo): void;
  /** So many bytes of the output are no longer kept. */
  onSkipped(bytes: number): void;
  /** true: connected. false: broken, it is tried again by itself. */
  onLink(ok: boolean): void;
  /** There is nothing to connect to any more. */
  onGone(f: Fault | null): void;
}

const BYTES = 0;
const JSON_ = 1;
const RAW = 2;
const HEAD = 9;
const PIECE = 32 << 10;
/** So much input may be on its way without an answer. A program that does not read stops the sender. */
const INPUT_WINDOW = 64 << 10;
const ACK_EVERY = 32 << 10;

const text = new TextEncoder();
const words = new TextDecoder();

function frame(at: number, b: Uint8Array): Uint8Array {
  const f = new Uint8Array(HEAD + b.length);
  f[0] = BYTES;
  new DataView(f.buffer).setBigUint64(1, BigInt(at));
  f.set(b, HEAD);
  return f;
}

/**
 * The connection to one shell. Output and input are counted in bytes on both
 * sides, so that after any break exactly what is missing is sent again.
 */
export class ShellLink {
  private channel: Channel | null = null;
  private readonly client: string;
  private closed = false;
  private attached = false;
  /** Position of the next byte of output; null: nothing was drawn yet. */
  private next: number | null = null;
  private live = 0;
  private drawn = 0;
  private acked = 0;
  private ackTimer: ReturnType<typeof setTimeout> | undefined;
  /** Input that the keeper has not confirmed. */
  private wait: { at: number; bytes: Uint8Array }[] = [];
  private typed = 0;
  private sent = 0;
  private confirmed = 0;
  private tries = 0;
  private again: ReturnType<typeof setTimeout> | undefined;
  info: ShellInfo | null = null;
  readonly id: string;
  private readonly h: LinkHandlers;
  private readonly stream: string;
  private size: { cols: number; rows: number };
  private visible: boolean;

  /** `stream`: which part of NOVA keeps this shell. */
  constructor(id: string, size: { cols: number; rows: number }, visible: boolean, h: LinkHandlers, stream = 'terminal.attach') {
    this.stream = stream;
    this.id = id;
    this.h = h;
    this.size = size;
    this.visible = visible;
    this.client = Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => b.toString(16).padStart(2, '0')).join('');
    this.open();
  }

  private open() {
    if (this.closed) return;
    this.attached = false;
    const input = () => {
      // Asked again by itself after a break of the live channel.
      this.attached = false;
      return { id: this.id, client: this.client, ...this.size, visible: this.visible, ...(this.next === null ? {} : { from: this.next }) };
    };
    this.channel = openChannel(this.stream, input, {
      onBytes: (b) => this.take(b),
      onEnd: (f) => this.ended(f),
    });
  }

  private ended(f: Fault | null) {
    this.channel?.close();
    this.channel = null;
    this.attached = false;
    if (this.closed || this.info?.state === 'ended') return;
    if (f && (f.code === 'NOT-FOUND' || f.code === 'NO-PERMISSION' || f.code === 'INVALID')) {
      this.closed = true;
      return this.h.onGone(toFault(f));
    }
    this.h.onLink(false);
    clearTimeout(this.again);
    this.again = setTimeout(() => this.open(), Math.min(5000, 150 * 2 ** this.tries++));
  }

  private take(b: Uint8Array) {
    if (b[0] === BYTES) {
      const at = Number(new DataView(b.buffer, b.byteOffset).getBigUint64(1));
      let bytes = b.subarray(HEAD);
      const next = this.next ?? at;
      if (at + bytes.length <= next) return;
      if (at < next) bytes = bytes.subarray(next - at);
      const from = Math.max(at, next);
      this.next = from + bytes.length;
      const cut = Math.min(bytes.length, Math.max(0, this.live - from));
      if (cut) this.h.onOutput(bytes.subarray(0, cut), true);
      if (cut < bytes.length) this.h.onOutput(bytes.subarray(cut), false);
    } else if (b[0] === RAW) this.h.onPrepare(b.subarray(1));
    else if (b[0] === JSON_) this.message(JSON.parse(words.decode(b.subarray(1))) as Message);
  }

  private message(m: Message) {
    if (m.attached) {
      const a = m.attached;
      this.attached = true;
      this.tries = 0;
      this.live = a.live;
      if (a.reset) {
        this.next = a.from;
        this.drawn = this.acked = a.from;
        this.h.onReset();
      } else this.next ??= a.from;
      this.h.onLink(true);
      this.setInfo(a.info);
      this.confirm(a.inputAt);
      this.sent = this.confirmed;
      this.flush();
    }
    if (m.info) this.setInfo(m.info);
    if (m.inputAt !== undefined) {
      this.confirm(m.inputAt);
      this.flush();
    }
    if (m.skipped) this.h.onSkipped(m.skipped);
  }

  private setInfo(i: ShellInfo) {
    this.info = i;
    this.h.onInfo(i);
  }

  private confirm(at: number) {
    if (at < this.confirmed) return;
    this.confirmed = Math.min(at, this.typed);
    while (this.wait[0] && this.wait[0].at + this.wait[0].bytes.length <= this.confirmed) this.wait.shift();
  }

  /** Sends what was typed, as far as the window reaches. */
  private flush() {
    if (!this.attached || !this.channel) return;
    for (const w of this.wait) {
      if (w.at + w.bytes.length <= this.sent) continue;
      if (this.sent - this.confirmed >= INPUT_WINDOW) return;
      const off = Math.max(0, this.sent - w.at);
      if (!this.channel.write(frame(w.at + off, w.bytes.subarray(off)))) return;
      this.sent = w.at + w.bytes.length;
    }
  }

  /** Keys and pasted text. Nothing is lost during a break; it is sent as soon as the shell can be reached. */
  type(s: string | Uint8Array): void {
    if (this.closed || this.info?.state === 'ended') return;
    const b = typeof s === 'string' ? text.encode(s) : s;
    for (let i = 0; i < b.length; i += PIECE) {
      const bytes = b.slice(i, i + PIECE);
      this.wait.push({ at: this.typed, bytes });
      this.typed += bytes.length;
    }
    this.flush();
  }
  /** Input that has not reached the shell yet. */
  get waiting(): number {
    return this.typed - this.confirmed;
  }

  /** The screen has drawn so many bytes. Without this the server stops sending. */
  drew(bytes: number): void {
    this.drawn += bytes;
    const send = () => {
      clearTimeout(this.ackTimer);
      this.ackTimer = undefined;
      if (this.drawn !== this.acked && this.attached && this.channel?.send({ ack: this.drawn })) this.acked = this.drawn;
    };
    if (this.drawn - this.acked >= ACK_EVERY) send();
    else this.ackTimer ??= setTimeout(send, 200);
  }

  resize(cols: number, rows: number): void {
    if (cols === this.size.cols && rows === this.size.rows) return;
    this.size = { cols, rows };
    if (this.attached) this.channel?.send({ resize: this.size });
  }
  show(visible: boolean): void {
    if (visible === this.visible) return;
    this.visible = visible;
    if (this.attached) this.channel?.send({ visible });
  }

  close(): void {
    this.closed = true;
    clearTimeout(this.again);
    clearTimeout(this.ackTimer);
    this.channel?.close();
    this.channel = null;
  }
}
