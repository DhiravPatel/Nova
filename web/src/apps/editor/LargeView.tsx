import { ChevronLeft, ChevronRight, Pencil, Search } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, isCancelled, notify, notifyFault, toFault, upload, useDraft, useWish, wish } from '@/sdk';
import { Button, FaultNotice, IconButton, Meter, Notice, SearchInput, TextArea, TextInput, Toolbar, View } from '@/ui';
import type { FileInfo, Saved } from './types.ts';

interface Slice { text: string; from: number; to: number; size: number; version: string; sum: string; writable: boolean; lineEnds?: string; exact: boolean }
const PIECE = 48 << 10;

/** For files that are too large to edit as a whole (EDT-01-E2): one piece at a time, with search and jumping. */
export function LargeView({ file, canWrite }: { file: FileInfo; canWrite: boolean }) {
  const t = useT('edt');
  const [at, setAt] = useState(0);
  const [find, setFind] = useState('');
  const [line, setLine] = useState('');
  const [hit, setHit] = useState<{ at: number; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState(false);
  const [told, setTold] = useState(true);
  const input = { path: file.path, encoding: file.encoding };
  const slice = useWish<Slice>('editor.slice', { ...input, at, bytes: PIECE }, { keep: true });
  const s = slice.data;
  const go = async (o: { text?: string; line?: number; at?: number }) => {
    setBusy(true);
    try {
      const r = await wish<{ found: boolean; at: number; lines?: number }>('editor.find', { ...input, ignoreCase: true, ...o });
      if (r.found) {
        setAt(r.at);
        setHit(o.text ? { at: r.at, text: o.text } : null);
      } else notify({ text: o.text ? (hit ? t('large.noMore') : t('large.none', { text: o.text })) : t('large.lines', { count: format.number(r.lines ?? 0) }) });
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  const parts = useMemo(() => {
    if (!s || !hit?.text) return null;
    const out: { text: string; on: boolean }[] = [];
    const low = s.text.toLowerCase();
    const w = hit.text.toLowerCase();
    let p = 0;
    for (let i = low.indexOf(w); i >= 0 && out.length < 2000; i = low.indexOf(w, p)) {
      out.push({ text: s.text.slice(p, i), on: false }, { text: s.text.slice(i, i + w.length), on: true });
      p = i + w.length;
    }
    return [...out, { text: s.text.slice(p), on: false }];
  }, [s, hit]);
  return (
    <div className="absolute inset-0 flex flex-col bg-panel">
      {told && <div className="p-2"><Notice title={t('large.title', { size: format.bytes(file.size) })} onClose={() => setTold(false)}>{t('large.body')}</Notice></div>}
      <Toolbar label={t('large.tools')}>
        <div className="w-52 max-w-full" onKeyDown={(e) => e.key === 'Enter' && find && void go({ text: find, at: hit?.text === find ? hit.at + 1 : at })}><SearchInput label={t('large.find')} value={find} onChange={(v) => { setFind(v); setHit(null); }} delayMs={0} /></div>
        <Button icon={Search} busy={busy} onClick={() => find && void go({ text: find, at: hit?.text === find ? hit.at + 1 : at })}>{t('large.next')}</Button>
        <label className="flex items-center gap-2"><span aria-hidden>{t('large.line')}</span><span className="w-24"><TextInput label={t('large.line')} value={line} onChange={setLine} onEnter={() => Number(line) > 0 && void go({ line: Number(line) })} /></span></label>
        <Toolbar.Space />
        <IconButton icon={ChevronLeft} label={t('large.before')} disabledReason={!s || s.from === 0 ? t('large.isStart') : undefined} onClick={() => setAt(Math.max(0, s!.from - PIECE))} />
        <IconButton icon={ChevronRight} label={t('large.after')} disabledReason={!s || s.to >= s.size ? t('large.isEnd') : undefined} onClick={() => setAt(s!.to)} />
        {canWrite && s?.writable && s.exact && !editing && <Button icon={Pencil} onClick={() => setEditing(true)}>{t('large.edit')}</Button>}
      </Toolbar>
      {s && <div className="px-4 py-2"><Meter label={t('large.place')} value={s.from} max={s.size} text={t('large.of', { from: format.bytes(s.from), size: format.bytes(s.size) })} warnAt={2} dangerAt={2} /></div>}
      <div className="min-h-0 flex-1 overflow-auto">
        <View state={slice} skeleton="text">
          {(x) => editing
            ? <Piece file={file} slice={x} onClose={() => setEditing(false)} onSaved={() => { setEditing(false); slice.retry(); }} />
            : <pre tabIndex={0} aria-label={t('large.text')} data-inset-focus="" className="min-h-full px-4 py-2 text-small whitespace-pre-wrap [overflow-wrap:anywhere]">{parts ? parts.map((p, i) => (p.on ? <mark key={i} className="bg-tint text-ink outline outline-accent">{p.text}</mark> : p.text)) : x.text}</pre>}
        </View>
      </div>
    </div>
  );
}

function Piece({ file, slice, onClose, onSaved }: { file: FileInfo; slice: Slice; onClose: () => void; onSaved: () => void }) {
  const t = useT('edt');
  const [s] = useState(slice);
  const draft = useDraft(`editor.piece.${file.path}.${s.version}.${s.from}`, s.text);
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<ReturnType<typeof toFault> | null>(null);
  const save = async () => {
    setBusy(true);
    setFault(null);
    const body = new Blob([draft.value]);
    try {
      await upload<Saved>('editor.splice', { path: file.path, version: s.version, from: s.from, to: s.to, sum: s.sum, encoding: file.encoding, lineEnds: s.lineEnds, size: body.size }, body);
      draft.clear();
      onSaved();
    } catch (e) {
      setFault(toFault(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex h-full flex-col gap-2 p-3">
      {fault && <FaultNotice fault={fault} />}
      <TextArea mono rows={18} label={t('large.text')} value={draft.value} onChange={draft.set} autoFocus />
      <div className="flex justify-end gap-2"><Button variant="quiet" onClick={() => { draft.clear(); onClose(); }}>{t('large.stop')}</Button><Button variant="primary" busy={busy} onClick={() => void save()}>{t('large.save')}</Button></div>
    </div>
  );
}
