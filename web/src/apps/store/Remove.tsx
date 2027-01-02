import { Download } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { download, format, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Choice, Dialog, DialogView, FaultNotice, Form, JobProgress, KeyValue, Notice, Section } from '@/ui';
import type { AppDetail, Removed, RemoveLook } from './types.ts';
import { size } from './work.tsx';

type Data = 'keep' | 'export' | 'delete';

/** Names every part before anything goes, and asks about the data on their own (APP-04). */
export function Remove({ a, onClose, onGone }: { a: AppDetail; onClose: () => void; onGone: () => void }) {
  const t = useT('app');
  const [data, setData] = useState<Data>('keep');
  // A download has no end that this window hears of, so it asks until the file counts as saved.
  const state = useWish<RemoveLook>('store.remove.look', { app: a.id }, { keep: true, ...(data === 'export' && { everyMs: 10_000 }) });
  const [address, setAddress] = useState(false);
  const [secrets, setSecrets] = useState(false);
  const [anyway, setAnyway] = useState(false);
  const [done, setDone] = useState<Removed>();
  const name = display(a.name);
  const d = state.data;
  // The confirmed action answers with a pass that opens the download once.
  const save = useAction<{ app: string; name: string }, { pass: string }>('store.data', {
    faults: 'inline', onDone: (r) => download('store.data.fetch', { pass: r.pass }),
    ask: () => ({ title: t('save.ask', { name }), body: t('save.askBody'), verb: t('save.do'), keep: t('save.leave') }),
  });
  const run = useRun<Record<string, unknown>, Removed>('store.remove', setDone, () => ({
    title: t('remove.ask', { name }), body: t(a.hasData ? `remove.ask_${data}` : 'remove.ask_none', { count: d?.days ?? 30 }), verb: t('remove.do', { name }), keep: t('remove.leave'), danger: true,
    ...(a.hasData && data !== 'keep' && d && { losses: d.volumes.map((v) => ({ name: display(v.key), size: size(v.size), ...(d.exported && { copy: t('save.there') }) })) }),
  }));
  return (
    <Dialog open sticky size="large" onClose={done ? onGone : onClose} title={done ? t('remove.done', { name }) : t('remove.do', { name })}>
      {done ? <Result r={done} onClose={onGone} /> : run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : (
        <DialogView state={state} skeleton="text">
          {(x) => (
            <Form danger submit={t('remove.do', { name })} busy={run.busy} fault={run.fault} onCancel={onClose}
              disabledReason={x.neighbours.length > 0 && !anyway ? t('remove.decide') : data === 'export' && !x.exported ? t('save.first') : undefined}
              onSubmit={() => run.go({ app: a.id, name: a.name, data: a.hasData ? data : 'delete', ...(address && { keepAddress: true }), ...(secrets && { keepSecrets: true }), ...(anyway && { anyway: true }) })}>
              {x.notice && <Notice tone="warning" title={x.notice.message}>{x.notice.next}<div className="mt-2"><Checkbox label={t('remove.anyway')} checked={anyway} onChange={setAnyway} /></div></Notice>}
              <Section title={t('remove.goes')}>
                <KeyValue items={[
                  { label: t('remove.programs'), value: format.list(x.parts.map((p) => display(p.container))) || '–' },
                  ...(x.addresses.length ? [{ label: t('address.title'), value: format.list(x.addresses.map((y) => display(y.name))) }] : []),
                  { label: t('remove.last'), value: x.last ? format.dateTime(x.last) : t('remove.lastUnknown') },
                  ...(x.copies ? [{ label: t('before.title'), value: t('remove.copies', { count: x.copies }) }] : []),
                  ...(x.secret ? [{ label: t('remove.secret'), value: t('remove.secretBody') }] : []),
                  ...(x.project ? [{ label: t('install.project'), value: t(x.projectToo ? 'remove.projectToo' : 'remove.projectStays', { name: display(x.project) }) }] : []),
                ]} />
              </Section>
              {a.hasData && (
                <Section title={t('remove.data')} description={t('remove.dataBody', { size: size(x.size), list: format.list(x.volumes.map((v) => `${display(v.key)} (${size(v.size)})`)) })}>
                  <Choice<Data> label={t('remove.data')} value={data} onChange={setData} options={(['keep', 'export', 'delete'] as const).map((value) => ({ value, label: t(`data.${value}`, { count: x.days }), hint: t(`data.${value}Hint`, { date: format.date(new Date(Date.now() + x.days * 86_400_000).toISOString()) }) }))} />
                  {save.fault && <div className="my-3"><FaultNotice fault={save.fault} /></div>}
                  {data === 'export' && (
                    <div className="mt-3 flex flex-col items-start gap-2">
                      {x.export && <p>{t('save.own')} {x.export}</p>}
                      <Button icon={Download} busy={save.busy} onClick={() => void save.run({ app: a.id, name: a.name })}>{t('save.do')}</Button>
                      {x.exported ? <p role="status">{t('save.there')}</p> : <Button small variant="quiet" onClick={state.retry}>{t('save.look')}</Button>}
                    </div>
                  )}
                </Section>
              )}
              {x.addresses.length > 0 && <Checkbox label={t('remove.keepAddress')} checked={address} onChange={setAddress} />}
              {x.secret && <Checkbox label={t('remove.keepSecrets')} checked={secrets} onChange={setSecrets} />}
            </Form>
          )}
        </DialogView>
      )}
    </Dialog>
  );
}

/** What is gone, and what stayed and why. */
function Result({ r, onClose }: { r: Removed; onClose: () => void }) {
  const t = useT('app');
  return (
    <div className="flex flex-col gap-4">
      <p role="status">{t('result.gone', { list: format.list(r.gone.map((g) => t(`result.${g}`))) })}</p>
      {r.stayed.length > 0 && (
        <div><h3 className="font-semibold">{t('result.stayed')}</h3>
          <ul className="ms-5 list-disc">{r.stayed.map((s) => <li key={s.what + s.name} className="[overflow-wrap:anywhere]"><strong>{t(`what.${s.what}`)}</strong> {display(s.name)}: {t(`stays.${s.why}`)}{s.until && ` ${t('result.until', { date: format.date(s.until) })}`}</li>)}</ul></div>
      )}
      <div className="flex justify-end"><Button variant="primary" onClick={onClose}>{t('first.close')}</Button></div>
    </div>
  );
}
