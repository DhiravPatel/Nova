import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { NovaFault } from '@/sdk';
import type { Engine } from './engine.ts';
import type { FileInfo } from './types.ts';

// A server with one file and its drafts; it can be cut off.
const server = vi.hoisted(() => ({ files: new Map<string, { text: string; v: number }>(), drafts: new Map<string, { rev: number; text: string; path: string; base: string }>(), offline: false, saves: 0, stores: 0, wait: 0 }));
vi.mock('@/sdk', async (original) => {
  const sdk = await original<typeof import('@/sdk')>();
  const fail = (code: string, data?: Record<string, unknown>) => { throw new sdk.NovaFault({ code, message: code, data }); };
  const reach = () => { if (server.offline) fail('OFFLINE'); };
  return {
    ...sdk,
    notify: vi.fn(), notifyFault: vi.fn(),
    wish: async (action: string, i: Record<string, string>) => {
      reach();
      if (action === 'editor.open') {
        const f = server.files.get(i['path']!);
        if (!f) return fail('NOT-FOUND');
        return { path: i['path']!, text: f.text, size: f.text.length, version: `v${f.v}`, modifiedAt: '2026-01-01T00:00:00Z', mode: '0644', owner: 'robin', writable: true, encoding: 'utf-8', lineEnds: 'lf', sure: true, exact: true } satisfies FileInfo;
      }
      if (action === 'editor.drafts') return [...server.drafts].map(([id, d]) => ({ id, encoding: 'utf-8', lineEnds: 'lf', size: d.text.length, ...d }));
      if (action === 'editor.draft.discard') return void server.drafts.delete(i['id']!);
      return fail('UNKNOWN');
    },
    upload: async (action: string, i: { path: string; base: string; id: string; rev: number; draft?: string }, body: Blob) => {
      reach();
      const text = await body.text();
      if (action === 'editor.draft.store') { server.stores++; server.drafts.set(i.id, { rev: i.rev, text, path: i.path, base: i.base }); return { rev: i.rev }; }
      if (server.wait) await new Promise((r) => setTimeout(r, server.wait));
      const f = server.files.get(i.path);
      if (!f && i.base) fail('EDT-02-E1', { gone: true });
      if (f && !i.base) fail('EDT-EXISTS', { version: `v${f.v}` });
      if (f && `v${f.v}` !== i.base) fail('EDT-02-E1', { version: `v${f.v}` });
      server.saves++;
      const v = (f?.v ?? 0) + 1;
      server.files.set(i.path, { text, v });
      if (i.draft) server.drafts.delete(i.draft);
      return { path: i.path, version: `v${v}`, size: text.length, modifiedAt: '2026-01-01T00:00:01Z' };
    },
  };
});

function fakeEngine() {
  const texts = new Map<string, string>();
  const e = {
    onChange: (_: string) => {}, onCursor() {}, sides: true,
    create: (k: string, t: string) => void texts.set(k, t), has: (k: string) => texts.has(k), text: (k: string) => texts.get(k) ?? '', drop: (k: string) => void texts.delete(k),
    replace(k: string, t: string) { texts.set(k, t); e.onChange(k); },
    setReadOnly: vi.fn(), dispose() {},
  };
  return e as unknown as Engine;
}
const P = '/srv/shop/app.ts';
/** A new page: only what is in IndexedDB or on the server is still there. */
const pages: { dispose(): void }[] = [];
async function page(person = 'robin') {
  const { Docs, findDrafts } = await import('./docs.ts');
  const engine = fakeEngine();
  const docs = new Docs(engine, person, (k) => k);
  pages.push(docs);
  return { docs, engine, findDrafts, type: (t: string) => { for (let i = 1; i <= t.length; i++) engine.replace(P, engine.text(P) + t.charAt(i - 1)); } };
}
const until = (fn: () => unknown) => vi.waitFor(() => { if (!fn()) throw new Error('not yet'); }, { timeout: 6000 });

afterEach(async () => {
  pages.splice(0).forEach((d) => d.dispose());
  await new Promise((r) => setTimeout(r, 30));
});
beforeEach(() => {
  vi.resetModules();
  Object.assign(server, { offline: false, saves: 0, stores: 0, wait: 0 });
  server.files.clear();
  server.drafts.clear();
  server.files.set(P, { text: 'one\n', v: 1 });
});

describe('EDT-02 saving', () => {
  it('T02 shows both versions if the file changed, and writes the own one only on demand', async () => {
    const { docs, type } = await page();
    await docs.open(P);
    type('mine');
    server.files.set(P, { text: 'other\n', v: 2 });
    await expect(docs.save(P)).rejects.toBeInstanceOf(NovaFault);
    expect(server.files.get(P)!.text).toBe('other\n');
    expect(docs.doc(P)!.conflict).toMatchObject({ kind: 'changed', theirs: 'other\n', mine: 'one\nmine' });
    await docs.decide(P, 'mine', 'other\nmine');
    expect(server.files.get(P)!.text).toBe('other\nmine');
    expect(docs.doc(P)).toMatchObject({ dirty: false, conflict: undefined, base: 'v3' });
  });
  it('T03 two windows: the second one that saves is asked', async () => {
    const a = await page();
    const b = await page();
    await a.docs.open(P);
    await b.docs.open(P);
    a.type('A');
    b.type('B');
    await a.docs.save(P);
    await expect(b.docs.save(P)).rejects.toMatchObject({ code: 'EDT-02-E1' });
    expect(b.docs.doc(P)!.conflict!.theirs).toBe('one\nA');
    await b.docs.decide(P, 'theirs', '');
    expect(b.engine.text(P)).toBe('one\nA');
    expect(b.docs.doc(P)!.dirty).toBe(false);
    expect(server.saves).toBe(1);
  });
  it('keeps what was typed while saving', async () => {
    const { docs, engine, type } = await page();
    await docs.open(P);
    type('A');
    server.wait = 50;
    const s = docs.save(P);
    await new Promise((r) => setTimeout(r, 25));
    type('B');
    await s;
    expect(server.files.get(P)!.text).toBe('one\nA');
    expect(engine.text(P)).toBe('one\nAB');
    expect(docs.doc(P)!.dirty).toBe(true);
    await until(() => [...server.drafts.values()].some((d) => d.text === 'one\nAB' && d.base === 'v2'));
  });
  it('a deleted file is written again only on demand', async () => {
    const { docs, type } = await page();
    await docs.open(P);
    type('A');
    server.files.delete(P);
    await expect(docs.save(P)).rejects.toMatchObject({ code: 'EDT-02-E1' });
    expect(docs.doc(P)).toMatchObject({ outside: 'gone', dirty: true });
    await docs.save(P, { over: '' });
    expect(server.files.get(P)!.text).toBe('one\nA');
  });
  it('news of an unchanged document are taken over, of a changed one only told', async () => {
    const { docs, engine, type } = await page();
    await docs.open(P);
    server.files.set(P, { text: 'two\n', v: 2 });
    await docs.news({ path: P, version: 'v2' });
    expect(engine.text(P)).toBe('two\n');
    expect(docs.doc(P)!.dirty).toBe(false);
    type('x');
    await docs.news({ path: P, version: 'v3' });
    expect(docs.doc(P)!.outside).toBe('changed');
    expect(engine.text(P)).toBe('two\nx');
  });
});

describe('EDT-03 drafts', () => {
  it('T01 fast typing makes one draft, and it is on the server after two seconds of rest', async () => {
    const { docs, type } = await page();
    await docs.open(P);
    type(' // changed');
    await until(() => server.drafts.size);
    expect([...server.drafts.values()]).toMatchObject([{ text: 'one\n // changed', base: 'v1' }]);
    expect(server.stores).toBe(1);
    expect(docs.doc(P)!.kept).toBe('server');
  });
  it('T02 the text is back after a crash of the browser', async () => {
    const a = await page();
    await a.docs.open(P);
    a.type('X');
    await until(() => server.drafts.size);
    vi.resetModules(); // the page is gone without a word
    const b = await page();
    await b.docs.open(P);
    expect(b.engine.text(P)).toBe('one\nX');
    expect(b.docs.doc(P)).toMatchObject({ dirty: true, base: 'v1' });
    expect(b.docs.doc(P)!.restored).toBeGreaterThan(0);
  });
  it('T03 without a connection the text waits in the browser and is sent on return', async () => {
    const { docs, type, findDrafts } = await page();
    await docs.open(P);
    server.offline = true;
    type('X');
    await until(() => docs.doc(P)!.kept === 'browser');
    expect(await findDrafts('robin')).toMatchObject([{ path: P, text: 'one\nX' }]);
    expect(await findDrafts('someone-else')).toEqual([]);
    server.offline = false;
    docs.flush();
    await until(() => server.drafts.size);
    expect(docs.doc(P)!.kept).toBe('server');
  });
  it('T04 a draft of an older version of the file is compared, not put over it', async () => {
    const a = await page();
    await a.docs.open(P);
    a.type('X');
    await until(() => server.drafts.size);
    server.files.set(P, { text: 'new\n', v: 2 });
    vi.resetModules();
    const b = await page();
    await b.docs.open(P);
    expect(b.docs.doc(P)!.conflict).toMatchObject({ kind: 'draft', theirs: 'new\n', mine: 'one\nX' });
    expect(server.files.get(P)!.text).toBe('new\n');
  });
  it('saving, typing back and discarding end the draft', async () => {
    const { docs, engine, type, findDrafts } = await page();
    await docs.open(P);
    type('X');
    await until(() => server.drafts.size);
    engine.replace(P, 'one\n');
    await until(() => !server.drafts.size);
    type('Y');
    await until(() => server.drafts.size);
    await docs.save(P);
    await new Promise((r) => setTimeout(r, 100));
    expect(server.drafts.size).toBe(0);
    expect(await findDrafts('robin')).toEqual([]);
  });
});
