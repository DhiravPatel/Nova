import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fault, MockServer } from '@/mock';
import { Live, TIMES } from './live.ts';
import { setTransport } from './transport.ts';

let server: MockServer;
let live: Live;
const phase = () => live.state.get().phase;
beforeEach(async () => {
  vi.useFakeTimers();
  server = new MockServer();
  server.delayMs = 5;
  setTransport(server.transport);
  live = new Live();
  await run(live.greet());
  live.start();
  await vi.advanceTimersByTimeAsync(50);
});
afterEach(() => {
  live.stop();
  vi.useRealTimers();
});
const run = async <T,>(p: Promise<T>, ms = 100) => {
  p.catch(() => {});
  await vi.advanceTimersByTimeAsync(ms);
  return p;
};

describe('live channel', () => {
  it('sends wishes over the channel and measures the delay', async () => {
    server.handle('a', (i) => i);
    expect(await run(live.request('a', { x: 1 }))).toEqual({ x: 1 });
    expect(server.log.at(-1)!.via).toBe('live');
    expect(phase()).toBe('live');
    expect(live.state.get().delayMs).toBeLessThan(20);
  });
  it('hands over faults of the server', async () => {
    server.handle('a', () => { throw fault('X-1', 'No.', { next: 'Do this.' }); });
    await expect(run(live.request('a', {}))).rejects.toMatchObject({ code: 'X-1', next: 'Do this.' });
  });
  it('DSK-09: notices a silent loss within about five seconds and comes back without a click', async () => {
    server.cut();
    await vi.advanceTimersByTimeAsync(6500);
    expect(phase()).toBe('lost');
    expect(live.state.get().retryAt).toBeGreaterThan(Date.now() - 1);
    server.restore();
    await vi.advanceTimersByTimeAsync(16_000);
    expect(phase()).toBe('live');
  });
  it('continues a stream after the last number', async () => {
    const after: (number | null)[] = [];
    server.stream('s', (_, s) => { after.push(s.after); s.send('x'); });
    const got: unknown[] = [];
    live.subscribe('s', {}, { onMessage: (d, n) => got.push([d, n]) });
    await vi.advanceTimersByTimeAsync(50);
    server.drop();
    await vi.advanceTimersByTimeAsync(3000);
    expect(after).toEqual([null, 1]);
    expect(got).toEqual([['x', 1], ['x', 2]]);
  });
  it('asks again for what it only follows when Core stops, and never for anything else', async () => {
    const away = { code: 'PART-UNAVAILABLE', message: 'Away.', data: { part: 'core' } };
    const after: string[] = [];
    let last: { end(f?: object): void } | undefined;
    for (const s of ['watch', 'once']) server.stream(s, (_, c) => { after.push(`${s} ${c.after}`); last = c as never; c.send('x'); });
    const ends: unknown[] = [];
    const sub = live.subscribe('watch', {}, { follow: true, onEnd: (f) => ends.push(f?.code) });
    await vi.advanceTimersByTimeAsync(50);
    last!.end(away);
    await vi.advanceTimersByTimeAsync(TIMES.coreAway + 50);
    expect(after).toEqual(['watch null', 'watch 1']);
    last!.end({ ...away, data: {} }); // another part: the window says so
    await vi.advanceTimersByTimeAsync(TIMES.coreAway + 50);
    expect([after.length, ends]).toEqual([2, ['PART-UNAVAILABLE']]);
    sub.close();
    live.subscribe('once', {}, { onEnd: (f) => ends.push(f?.code) });
    await vi.advanceTimersByTimeAsync(50);
    last!.end(away);
    await vi.advanceTimersByTimeAsync(TIMES.coreAway + 50);
    expect([after.length, ends.length]).toEqual([3, 2]);
  });
  it('accepts numbers that start again after a restart, and drops repeated ones', async () => {
    let n = 0;
    server.nextSeq = () => [5, 5, 6, 1, 2][n++]!;
    server.stream('s', (_, s) => { s.send(1); s.send(2); if (n < 3) s.send(3); });
    const got: (number | null)[] = [];
    live.subscribe('s', {}, { onMessage: (_, q) => got.push(q) });
    await vi.advanceTimersByTimeAsync(50);
    server.drop();
    await vi.advanceTimersByTimeAsync(3000);
    expect(got).toEqual([5, 6, 1, 2]);
  });
  it('repeats a wish with the same mark if the answer was lost, so it happens once', async () => {
    let times = 0;
    server.handle('slow', async () => { times++; await new Promise((r) => setTimeout(r, 300)); return 'done'; });
    const p = live.request('slow', {}, { idem: 'm1' });
    await vi.advanceTimersByTimeAsync(100);
    server.drop();
    expect(await run(p, 2000)).toBe('done');
    expect(times).toBe(1);
  });
  it('refuses a change while offline instead of queueing it', async () => {
    server.handle('a', () => 1);
    server.cut();
    await vi.advanceTimersByTimeAsync(6500);
    await expect(run(live.request('a', {}, { idem: 'm' }))).rejects.toMatchObject({ code: 'OFFLINE' });
    expect(server.log.filter((l) => l.action === 'a')).toEqual([]);
  });
  it('says honestly that the outcome is unknown after ten seconds', async () => {
    server.handle('a', () => new Promise(() => {}));
    const p = live.request('a', {}, { idem: 'm' });
    p.catch(() => {});
    server.cut();
    await expect(run(p, 30_000)).rejects.toMatchObject({ code: 'OUTCOME-UNKNOWN' });
  });
  it('falls back to HTTP where WebSockets are refused', async () => {
    server.handle('a', () => 1);
    server.sockets = false;
    server.drop();
    await vi.advanceTimersByTimeAsync(20_000);
    expect(phase()).toBe('limited');
    expect(await run(live.request('a', {}))).toBe(1);
    expect(server.log.at(-1)!.via).toBe('http');
    server.sockets = true;
    await vi.advanceTimersByTimeAsync(TIMES.limitedRetry * 1.3);
    expect(phase()).toBe('live');
  });
  it('asks for the session first after a break', async () => {
    live.onSignedOut = vi.fn();
    server.hello = { ...server.hello, signedIn: false };
    server.drop();
    await vi.advanceTimersByTimeAsync(3000);
    expect(live.onSignedOut).toHaveBeenCalled();
  });
  it('notices a new version and a restart', async () => {
    live.onRestart = vi.fn();
    server.hello = { ...server.hello, version: '0.2.0', startedAt: 'later' };
    server.drop();
    await vi.advanceTimersByTimeAsync(3000);
    expect(live.newVersion.get()).toBe('0.2.0');
    expect(live.onRestart).toHaveBeenCalled();
  });
  it('carries bytes in both directions and pauses without traffic', async () => {
    const got: string[] = [];
    let ends = 0;
    server.stream('term', (_, s) => { s.onBytes((b) => s.bytes(`echo ${new TextDecoder().decode(b)}`)); return () => void ends++; });
    const s = live.subscribe('term', {}, { onBinary: (b) => got.push(new TextDecoder().decode(b)) });
    await vi.advanceTimersByTimeAsync(20);
    expect(s.sendBinary(new TextEncoder().encode('ls'))).toBe(true);
    expect(got).toEqual(['echo ls']);
    s.pause();
    expect(ends).toBe(1);
    expect(s.sendBinary(new Uint8Array(1))).toBe(false);
  });
});
