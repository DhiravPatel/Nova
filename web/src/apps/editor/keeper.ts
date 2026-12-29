import { toFault, upload, type Fault } from '@/sdk';
import { claim, local, type LocalDraft } from './local.ts';

const LOCAL_MS = 200;
const REST_MS = 2000;
const MOST_MS = 10_000;
const RETRY_MS = 5000;

export type Kept = 'server' | 'browser' | 'nowhere';

/**
 * Keeps the unsaved text of one document (EDT-03): in the browser almost at
 * once, on the server after two seconds of rest. One text travels at a time, so
 * an older one never arrives after a newer one.
 */
export class Keeper {
  private rev: number;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private far: ReturnType<typeof setTimeout> | undefined;
  private since = 0;
  private sending: Promise<void> | null = null;
  private stored = 0;
  private stopped = false;
  private held = false;
  readonly id: string;
  private readonly read: () => Omit<LocalDraft, 'id' | 'rev'>;
  private readonly tell: (k: Kept, f?: Fault) => void;
  private readonly release: () => void;

  private constructor(id: string, rev: number, read: () => Omit<LocalDraft, 'id' | 'rev'>, tell: (k: Kept, f?: Fault) => void, release: () => void) {
    this.id = id;
    this.rev = rev;
    this.read = read;
    this.tell = tell;
    this.release = release;
  }
  /** Null if another window writes into this draft. */
  static async begin(id: string, rev: number, read: () => Omit<LocalDraft, 'id' | 'rev'>, tell: (k: Kept, f?: Fault) => void): Promise<Keeper | null> {
    const release = await claim(id);
    return release && new Keeper(id, rev, read, tell, release);
  }

  /** The text has changed. */
  touch(): void {
    if (this.stopped) return;
    this.rev = Math.max(Date.now(), this.rev + 1);
    this.timer ??= setTimeout(() => void this.near(), LOCAL_MS);
    if (this.held) return;
    this.since ||= Date.now();
    this.later(Math.max(0, Math.min(REST_MS, this.since + MOST_MS - Date.now())));
  }
  private later(ms: number) {
    clearTimeout(this.far);
    this.far = setTimeout(() => void this.send(), ms);
  }
  private async near() {
    clearTimeout(this.timer);
    this.timer = undefined;
    if (this.stopped) return;
    const ok = await local.put({ id: this.id, rev: this.rev, ...this.read() });
    if (!ok && this.stored < this.rev) this.tell('nowhere');
  }

  private async send(): Promise<void> {
    if (this.sending) return this.sending.then(() => (this.stored < this.rev && !this.stopped && !this.held ? this.later(REST_MS) : undefined));
    if (this.stopped || this.held || this.stored >= this.rev) return;
    this.since = 0;
    const { text, person: _, ...about } = this.read();
    const rev = this.rev;
    const body = new Blob([text]);
    this.sending = upload('editor.draft.store', { id: this.id, rev, size: body.size, ...about }, body).then(
      () => {
        this.stored = Math.max(this.stored, rev);
        this.tell('server');
      },
      (e: unknown) => {
        const f = toFault(e);
        this.tell('browser', f);
        // Offline, signed out or no room: the text is in the browser and is sent on return.
        if (!this.stopped) this.later(RETRY_MS);
      },
    ).finally(() => { this.sending = null; });
    return this.sending;
  }

  /** Nothing is sent while the file is being saved; the server deletes the draft together with it. */
  async hold(): Promise<void> {
    this.held = true;
    clearTimeout(this.far);
    await this.sending;
  }
  /** After saving. `clean`: nothing was typed meanwhile. */
  async free(saved: boolean, clean: boolean): Promise<void> {
    this.held = false;
    if (saved) this.stored = 0;
    if (saved && clean) {
      this.stored = this.rev; // nothing is left to send
      clearTimeout(this.timer);
      this.timer = undefined;
      await local.drop(this.id);
    } else this.touch();
  }
  /** Writes at once, for leaving the page. */
  flush(): void {
    if (this.timer) void this.near();
    if (this.stored < this.rev && !this.held) void this.send();
  }
  /** Ends without deleting anything. */
  stop(): void {
    this.flush();
    this.stopped = true;
    clearTimeout(this.far);
    this.release();
  }
  async discard(): Promise<void> {
    this.stopped = true;
    clearTimeout(this.timer);
    clearTimeout(this.far);
    await this.sending;
    await local.drop(this.id);
    this.release();
  }
}
