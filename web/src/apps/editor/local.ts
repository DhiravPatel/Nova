import type { Form } from './types.ts';

/** Unsaved text in the storage of this browser. The key is the same as on the server. */
export interface LocalDraft extends Form {
  id: string;
  person: string;
  path: string;
  base: string;
  text: string;
  rev: number;
}

const NAME = 'nova-editor';
const LIFE = 30 * 24 * 3600_000;
let db: Promise<IDBDatabase | null> | undefined;
/** Without IndexedDB (private windows, tests) drafts live as long as the page, and on the server. */
const memory = new Map<string, LocalDraft>();

function open(): Promise<IDBDatabase | null> {
  return (db ??= new Promise((done) => {
    try {
      const r = indexedDB.open(NAME, 1);
      r.onupgradeneeded = () => r.result.createObjectStore('drafts', { keyPath: 'id' });
      r.onsuccess = () => done(r.result);
      r.onerror = r.onblocked = () => done(null);
    } catch {
      done(null);
    }
  }));
}
async function act<T>(mode: IDBTransactionMode, fn: (s: IDBObjectStore) => IDBRequest<T>): Promise<T | undefined> {
  const d = await open();
  if (!d) return undefined;
  return new Promise((done, no) => {
    const t = d.transaction('drafts', mode, { durability: 'strict' });
    const r = fn(t.objectStore('drafts'));
    t.oncomplete = () => done(r.result);
    t.onerror = t.onabort = () => no(t.error ?? new Error('storage'));
  });
}

export const local = {
  /** False if the browser has no room. */
  async put(d: LocalDraft): Promise<boolean> {
    memory.set(d.id, d);
    try {
      await act('readwrite', (s) => s.put(d));
      return true;
    } catch {
      return false;
    }
  },
  async all(person: string): Promise<LocalDraft[]> {
    const l = new Map(memory);
    try {
      for (const d of (await act('readonly', (s) => s.getAll() as IDBRequest<LocalDraft[]>)) ?? []) if ((l.get(d.id)?.rev ?? 0) < d.rev) l.set(d.id, d);
    } catch {
      // What is in the memory of the page is still there.
    }
    const out: LocalDraft[] = [];
    for (const d of l.values()) {
      if (Date.now() - d.rev > LIFE) void this.drop(d.id);
      else if (d.person === person) out.push(d);
    }
    return out;
  },
  async drop(id: string): Promise<void> {
    memory.delete(id);
    await act('readwrite', (s) => s.delete(id)).catch(() => {});
  },
};

const held = new Set<string>();
/** Two windows never write into the same draft, also not in two tabs of the browser. */
export async function claim(id: string): Promise<(() => void) | null> {
  if (held.has(id)) return null;
  held.add(id);
  let let_go = () => {};
  const got = await new Promise<boolean>((done) => {
    if (!navigator.locks) return done(true);
    navigator.locks.request(`nova-draft-${id}`, { ifAvailable: true }, (lock) => {
      done(!!lock);
      return lock ? new Promise<void>((end) => { let_go = end; }) : undefined;
    }).catch(() => done(true));
  });
  if (!got) {
    held.delete(id);
    return null;
  }
  return () => {
    held.delete(id);
    let_go();
  };
}
