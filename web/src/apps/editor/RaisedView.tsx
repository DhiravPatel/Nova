import { History, RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, isCancelled, notify, notifyFault, useCan, useRun, useWish, wish } from '@/sdk';
import { Button, Checkbox, Dialog, Field, Form, JobProgress, List, Notice, TextInput, Time, View } from '@/ui';
import type { Doc, Docs } from './docs.ts';
import type { KeptVersion, RaisedAnswer } from './raised.ts';
import { baseName, shown } from './types.ts';

/** FIL-13: says in every moment that this text is not an ordinary file, and what can be done with it. */
export function RaisedBars({ doc, docs, onBeside, onVersions }: { doc: Doc; docs: Docs; onBeside: () => void; onVersions: () => void }) {
  const t = useT('edt');
  const mayReload = useCan('services.control');
  const [busy, setBusy] = useState(false);
  const r = doc.raised!;
  // EDT-12: the service gets its old settings back if it stops answering.
  const watch = useRun<{ path: string; service: string; kept: string; version: string; watch: boolean }, { service: string }>('editor.config.take', (x) => {
    docs.staleDone(doc.path);
    notify({ tone: 'success', text: t('raised.healthy', { service: x.service }) });
  });
  const back = watch.fault?.code === 'EDT-12-E2';
  const reload = async () => {
    setBusy(true);
    try {
      await wish('services.reload', { unit: doc.stale });
      docs.staleDone(doc.path);
      notify({ text: t('raised.reloading', { service: doc.stale! }) });
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <Notice tone="warning" title={t('raised.mark', { owner: doc.file?.owner || 'root' })} action={{ label: t('raised.versions'), icon: History, run: onVersions }}>
        {t(r.special ? `raised.special.${r.special}` : 'raised.markBody')}
      </Notice>
      {doc.refused && <Notice tone="danger" title={doc.refused.message}>{t('raised.refused')}</Notice>}
      {watch.job && !watch.fault && watch.busy && <JobProgress job={watch.job} />}
      {watch.fault && <Notice tone={back ? 'danger' : 'warning'} title={watch.fault.message} action={back ? { label: t('raised.both'), run: () => { watch.clear(); docs.staleDone(doc.path); void docs.compare(doc.path); } } : undefined} onClose={watch.clear}>{watch.fault.next}{watch.fault.detail && <span className="mt-1 block font-mono text-small whitespace-pre-wrap">{shown(watch.fault.detail.slice(0, 600)).replaceAll('\ufffd', '\n')}</span>}</Notice>}
      {doc.stale && !watch.busy && !back && <Notice tone="success" title={t('raised.saved')} action={mayReload ? { label: t('raised.reload', { service: doc.stale }), icon: RotateCcw, run: () => { if (!busy) void reload(); } } : undefined} onClose={() => docs.staleDone(doc.path)}>{t('raised.stale', { service: doc.stale })}{mayReload && doc.former && !r.special && <span className="mt-2 block"><Button small onClick={() => watch.go({ path: doc.path, service: doc.stale!, ...doc.former!, watch: true })}>{t('raised.watch')}</Button> <span className="text-small text-soft">{t('raised.watchBody')}</span></span>}</Notice>}
      {r.package && <Notice title={t('raised.package', { name: r.package })} action={r.beside ? { label: t('raised.beside'), run: onBeside } : undefined}>{r.beside ? t('raised.packageBeside', { path: shown(r.beside) }) : t('raised.packageBody')}</Notice>}
      {doc.file && !doc.file.exact && <Notice tone="warning" title={t('raised.bytes')}>{t('raised.bytesBody')}</Notice>}
    </>
  );
}

const reasonFault = (t: ReturnType<typeof useT>, needed: boolean | undefined, v: string) => (needed && !v.trim() ? t('raised.reasonNeeded') : [...v].length > 300 ? t('raised.reasonLong') : null);

/** Asks for the reason and the test before a protected file is written. */
export function RaisedSave({ doc, onAnswer }: { doc: Doc; onAnswer: (a: RaisedAnswer | null) => void }) {
  const t = useT('edt');
  const r = doc.raised!;
  const [reason, setReason] = useState('');
  const [check, setCheck] = useState(true);
  return (
    <Dialog open onClose={() => onAnswer(null)} title={t('raised.title', { name: baseName(doc.path) })} description={t('raised.about')}>
      <Form submit={t('menu.save')} onCancel={() => onAnswer(null)} onSubmit={() => onAnswer({ reason: reason.trim(), unchecked: !!r.checker && !check })}>
        <Field label={t('raised.reason')} hint={t('raised.reasonHint')} required={r.reasonNeeded} check={() => reasonFault(t, r.reasonNeeded, reason)}><TextInput autoFocus value={reason} onChange={setReason} /></Field>
        {r.checker && (r.special ? <p className="text-soft">{t('raised.checkAlways', { name: r.checker })}</p> : <Checkbox label={t('raised.check', { name: r.checker })} checked={check} onChange={setCheck} />)}
        {r.checker && !check && <Notice tone="warning">{t('raised.unchecked')}</Notice>}
        {!r.checker && <p className="text-soft">{t('raised.noChecker')}</p>}
      </Form>
    </Dialog>
  );
}

/** The versions that were replaced, each with its reason and the person. */
export function RaisedVersions({ doc, docs, onClose }: { doc: Doc; docs: Docs; onClose: () => void }) {
  const t = useT('edt');
  const list = useWish<KeptVersion[]>('files.elevated.versions', { path: doc.path });
  const [chosen, setChosen] = useState<KeptVersion | null>(null);
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);
  const restore = async () => {
    setBusy(true);
    try {
      await docs.restoreRaised(doc.path, chosen!.id, reason.trim());
      notify({ tone: 'success', text: t('raised.restored', { name: baseName(doc.path) }) });
      onClose();
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open onClose={onClose} title={t('raised.versionsOf', { name: baseName(doc.path) })} description={t('raised.versionsBody')}>
      {chosen ? (
        <Form submit={t('raised.restore')} busy={busy} onCancel={() => setChosen(null)} onSubmit={restore}>
          <p><Time at={chosen.at} /> · {chosen.by}{chosen.reason && ` · ${chosen.reason}`}</p>
          {doc.dirty && <Notice tone="warning">{t('raised.restoreDirty')}</Notice>}
          <Field label={t('raised.reason')} hint={t('raised.reasonHint')} required={doc.raised?.reasonNeeded} check={() => reasonFault(t, doc.raised?.reasonNeeded, reason)}><TextInput autoFocus value={reason} onChange={setReason} /></Field>
        </Form>
      ) : (
        <View state={list} isEmpty={(l) => l.length === 0} empty={{ title: t('raised.noVersions'), body: t('raised.noVersionsBody') }}>
          {(l) => <List label={t('raised.versions')} items={l} itemKey={(v) => v.id} render={(v) => (
            <div className="flex flex-wrap items-center gap-2 py-1">
              <span className="min-w-0 flex-1 [overflow-wrap:anywhere]"><Time at={v.at} /> · {v.by} · {format.bytes(v.size)}{v.reason && <span className="block text-small text-soft">{v.reason}</span>}</span>
              <Button small onClick={() => setChosen(v)} aria-label={t('raised.restoreFrom', { time: format.dateTime(v.at) })}>{t('raised.restore')}</Button>
            </div>
          )} />}
        </View>
      )}
    </Dialog>
  );
}
