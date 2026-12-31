import { act, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect, useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { fault } from '@/mock';
import { mock, onlyPermissions, renderIn } from '@/testing';
import { can, invalidate, notify, openOnce, useAction, useDraft, useStream, useWish, wish } from './index.ts';
import { live } from './live.ts';
import { session } from './session.ts';

const user = userEvent.setup();
function Read({ input = {}, on }: { input?: object; on?: string }) {
  const s = useWish<number>('n.get', input, { on });
  return <p>{s.fault ? s.fault.code : s.loading ? 'loading' : `value ${s.data}`}{s.old && ' old'}</p>;
}

describe('useWish', () => {
  it('asks once for two views, and again after an event or invalidate', async () => {
    let n = 0;
    const server = await mock(({ handle }) => handle('n.get', () => ++n));
    renderIn(<><Read on="file.*" /><Read on="file.*" /></>);
    expect(await screen.findAllByText('value 1')).toHaveLength(2);
    act(() => server.emit('file.saved'));
    expect(await screen.findAllByText('value 2')).toHaveLength(2);
    act(() => invalidate('n.*'));
    expect(await screen.findAllByText('value 3')).toHaveLength(2);
    expect(n).toBe(3);
  });
  it('causes no traffic in a hidden window', async () => {
    let n = 0;
    await mock(({ handle }) => handle('n.get', () => ++n));
    renderIn(<Read />, { handle: { visible: false } });
    act(() => invalidate('*'));
    await new Promise((r) => setTimeout(r, 30));
    expect(n).toBe(0);
  });
  it('keeps the old values after a fault and marks them', async () => {
    let bad = false;
    await mock(({ handle }) => handle('n.get', () => { if (bad) throw fault('X', 'No.'); return 7; }));
    function V() {
      const s = useWish<number>('n.get');
      return <p>{s.data} {s.old ? 'old' : 'now'}</p>;
    }
    renderIn(<V />);
    await screen.findByText('7 now');
    bad = true;
    act(() => invalidate('n.get'));
    await screen.findByText('7 old');
  });
});

function Act(p: { action: string; ask?: boolean; undo?: boolean }) {
  const a = useAction<{ id: string }, string>(p.action, {
    done: (o) => `did ${o}`, undo: p.undo ? () => ({ action: 'x.back', input: { id: '1' } }) : undefined,
    ask: p.ask ? () => ({ title: 'Restart shop?', verb: 'Restart shop', keep: 'Leave it running' }) : undefined,
  });
  return <button onClick={() => void a.run({ id: '1' })}>go</button>;
}

describe('useAction', () => {
  it('asks with verbs when the server demands it, and sends the name of the object', async () => {
    const server = await mock(({ handle }) => handle('x.do', (_, c) => { c.confirm('Disrupt', 'shop'); return 'it'; }));
    renderIn(<Act action="x.do" ask />);
    await user.click(screen.getByText('go'));
    expect(await screen.findByRole('alertdialog', { name: 'Restart shop?' })).toBeTruthy();
    // The harmless button has the keyboard.
    expect(document.activeElement?.textContent).toBe('Leave it running');
    await user.click(screen.getByRole('button', { name: 'Restart shop' }));
    await screen.findByText('did it');
    expect(server.log.filter((l) => l.action === 'x.do').map((l) => l.confirm)).toEqual([undefined, { object: 'shop' }]);
  });
  it('does nothing after a no', async () => {
    const server = await mock(({ handle }) => handle('x.do', (_, c) => c.confirm('Disrupt', 'shop')));
    renderIn(<Act action="x.do" ask />);
    await user.click(screen.getByText('go'));
    await user.click(await screen.findByRole('button', { name: 'Leave it running' }));
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull());
    expect(server.log.filter((l) => l.action === 'x.do')).toHaveLength(1);
    expect(screen.queryByText(/not carried out/)).toBeNull();
  });
  it('wants the typed name for losses, never takes Enter, then checks the identity', async () => {
    const done = vi.fn(() => 'it');
    await mock(({ handle }) => handle('x.do', (_, c) => { c.confirm('Destroy', 'shop'); c.fresh(); return done(); }));
    renderIn(<Act action="x.do" />);
    await user.click(screen.getByText('go'));
    const box = await screen.findByLabelText('Type shop to confirm');
    await user.type(box, 'sho');
    await user.click(screen.getByRole('button', { name: 'Continue' }));
    expect(screen.getByText('This is not the name. It has to be exactly shop.')).toBeTruthy();
    await user.type(box, 'p{Enter}');
    expect(screen.getByRole('alertdialog')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Continue' }));
    const code = await screen.findByLabelText('Code from your authenticator app');
    await user.type(code, '000000{Enter}');
    await screen.findByText('That did not work, so nothing was changed.');
    await user.clear(code);
    await user.type(code, '123 456{Enter}');
    await screen.findByText('did it');
    expect(done).toHaveBeenCalledTimes(1);
  });
  it('offers undo', async () => {
    const back = vi.fn();
    await mock(({ handle }) => { handle('x.do', () => 'it'); handle('x.back', back); });
    renderIn(<Act action="x.do" undo />);
    await user.click(screen.getByText('go'));
    await user.click(await screen.findByRole('button', { name: 'Undo' }));
    await screen.findByText('Undone.');
    expect(back).toHaveBeenCalledTimes(1);
  });
  it('shows a fault with work, next step and number', async () => {
    await mock(({ handle }) => handle('x.do', () => { throw fault('FIL-01-E1', 'It did not work.', { work: 'Nothing was lost.', next: 'Try later.' }); }));
    renderIn(<Act action="x.do" />);
    await user.click(screen.getByText('go'));
    await screen.findByText('It did not work.');
    expect(screen.getByText('Nothing was lost. Try later.')).toBeTruthy();
    expect(screen.getByText('Details for FIL-01-E1')).toBeTruthy();
  });
});

describe('streams, drafts, session', () => {
  it('never starts a one-time stream again after a break', async () => {
    let starts = 0;
    const server = await mock(({ stream }) => stream('once', (_, s) => { starts++; s.send('a'); }));
    const got: unknown[] = [];
    const ends: unknown[] = [];
    openOnce('once', {}, { onMessage: (d) => got.push(d), onEnd: (f) => ends.push(f?.code) });
    await waitFor(() => expect(got).toEqual(['a']));
    act(() => server.drop());
    expect(ends).toEqual(['OUTCOME-UNKNOWN']);
    await waitFor(() => expect(live.state.get().phase).toBe('live'));
    await new Promise((r) => setTimeout(r, 20));
    expect(starts).toBe(1);
    expect(ends).toHaveLength(1);
  });
  it('pauses a stream in a hidden window and continues after the last number', async () => {
    const after: (number | null)[] = [];
    let ends = 0;
    await mock(({ stream }) => stream('s', (_, s) => { after.push(s.after); s.send(1); return () => void ends++; }));
    const ref: { show?: (v: boolean) => void } = {};
    function Follow() {
      const [n, setN] = useState(0);
      const s = useStream('s', {}, () => setN((x) => x + 1));
      return <p>{s.status} {n}</p>;
    }
    const { WindowContext } = await import('./window.ts');
    function Host() {
      const [visible, set] = useState(true);
      useEffect(() => { ref.show = set; }, []);
      return <WindowContext value={{ id: 'a', app: 'a', params: {}, visible, active: true, phone: false, setParams() {}, setTitle() {}, setUnsaved() {}, close() {} }}><Follow /></WindowContext>;
    }
    renderIn(<Host />);
    await screen.findByText('live 1');
    act(() => ref.show!(false));
    await screen.findByText('paused 1');
    expect(ends).toBe(1);
    act(() => ref.show!(true));
    await screen.findByText('live 2');
    expect(after).toEqual([null, 1]);
  });
  it('keeps typed text across a reload and forgets it when it is done', async () => {
    await mock();
    function F() {
      const d = useDraft('f', '');
      return <><input aria-label="text" value={d.value} onChange={(e) => d.set(e.target.value)} /><button onClick={d.clear}>done</button>{d.restoredFrom && 'restored'}</>;
    }
    const a = renderIn(<F />);
    await user.type(screen.getByLabelText('text'), 'hello');
    a.unmount();
    const b = renderIn(<F />);
    expect(screen.getByLabelText<HTMLInputElement>('text').value).toBe('hello');
    await screen.findByText('restored', { exact: false });
    await user.click(screen.getByText('done'));
    b.unmount();
    renderIn(<F />);
    expect(screen.getByLabelText<HTMLInputElement>('text').value).toBe('');
  });
  it('knows rights and the end of a session', async () => {
    const server = await mock();
    onlyPermissions(server, ['files.read']);
    expect(can('files.read')).toBe(true);
    expect(can('server.settings')).toBe(false);
    expect(can(['server.settings', 'files.read'])).toBe(true);
    act(() => server.endSession());
    expect(session.get().state).toBe('expired');
  });
  it('replaces notices with the same key', async () => {
    await mock();
    renderIn(null);
    act(() => { notify({ text: 'one', key: 'k' }); notify({ text: 'two', key: 'k' }); });
    expect(screen.queryByText('one')).toBeNull();
    expect(screen.getByText('two')).toBeTruthy();
  });
});

it('an open wish of a former session does not end the new one', async () => {
  const s = await mock((api) => api.handle('slow', () => new Promise(() => {}) as never));
  const old = wish('slow').catch((e: { code: string }) => e.code);
  live.stop();
  live.start();
  expect(await old).toBe('SIGNED-OUT');
  await waitFor(() => expect(live.state.get().phase).toBe('live'));
  expect(session.get().state).toBe('in');
  act(() => s.endSession());
  await waitFor(() => expect(session.get().state).toBe('expired'));
});
