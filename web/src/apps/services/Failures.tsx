import { useT } from '@/i18n';
import { format, openApp, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, CodeBlock, Disclosure, Notice, PlainTable, View } from '@/ui';
import { useAct } from './Act.tsx';
import { short } from './Mode.tsx';
import { StateOf, useWords } from './parts.tsx';
import type { Failure, Failures as Data } from './types.ts';

/** Every failure with its cause, a way out, and what else fell with it (SVC-07). */
export function Failures() {
  const t = useT('svc');
  const list = useWish<Data>('services.failures', { days: 30 }, { on: ['service.*'], keep: true });
  return (
    <View state={list} isEmpty={(d) => d.failures.length === 0 && d.past.length === 0} empty={{ title: t('empty.failed') }}>
      {(d) => (
        <div className="flex h-full flex-col gap-4 overflow-auto p-(--pad)">
          {d.failures.length === 0 ? <p>{t('empty.failed')}</p> : <ul className="flex flex-col gap-4" aria-label={t('group.failed')}>{d.failures.map((f) => <li key={f.unit}><One failure={f} /></li>)}</ul>}
          {d.past.length > 0 && (
            <Disclosure title={t('fail.past', { count: d.past.length })} open={d.failures.length === 0}>
              <PlainTable label={t('fail.pastLabel')} head={[t('column.name'), t('fail.timesHead'), t('fail.last'), t('fail.cause')]}
                rows={d.past.map((p) => ({ key: p.unit, cells: [p.name, format.number(p.times), format.dateTime(p.last), t.has(`cause.${p.cause}`) ? t(`cause.${p.cause}`) : p.cause] }))} />
            </Disclosure>
          )}
        </div>
      )}
    </View>
  );
}

function One({ failure: f }: { failure: Failure }) {
  const t = useT('svc');
  const words = useWords();
  const act = useAct();
  const { setParams } = useWindow();
  const may = useCan('services.control');
  const edit = useCan('services.edit');
  const mark = useAction<{ unit: string; on: boolean }>('services.mark-seen', {
    done: (_, x) => t(x.on ? 'fail.marked' : 'fail.unmarked', { name: f.name }), undo: (_, x) => ({ action: 'services.mark-seen', input: { ...x, on: !x.on } }), invalidate: 'services.failures',
  });
  const quiet = f.seen || !!f.harmless;
  return (
    <section aria-label={words.title(f)} className="flex flex-col gap-2 rounded-md border border-line p-(--pad)">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="min-w-0 font-semibold [overflow-wrap:anywhere]">{words.title(f)}</h3><StateOf state={f.state} />
        {f.seen && <Badge>{t('fail.seen')}</Badge>}
        {f.times > 1 && <Badge tone="warning">{t('fail.times', { count: f.times })}</Badge>}
      </div>
      <p className={quiet ? '' : 'text-read'}>{f.cause.text}</p>
      <p>{f.harmless || f.cause.next}</p>
      {f.others.length > 0 && <p className="text-soft">{t('fail.others', { names: f.others.map(short).join(', ') })}</p>}
      {f.note && <Notice tone="info" title={f.note.message}>{f.note.next}</Notice>}
      {(f.cause.line || f.lines.length > 0) && <CodeBlock label={t('lines')} text={f.lines.length ? f.lines.join('\n') : f.cause.line!} wrap maxHeight="10rem" />}
      <div className="flex flex-wrap gap-2">
        {may && f.can.filter((v) => v === 'start' || v === 'restart').map((v) => <Button key={v} onClick={() => act({ verb: v, service: f })}>{t('fail.again')}</Button>)}
        {f.cause.port ? <Button onClick={() => openApp('previews', { tab: undefined, search: String(f.cause.port) })}>{t('fail.port', { port: String(f.cause.port) })}</Button> : null}
        {edit && ['memory', 'slow', 'right', 'missing'].includes(f.cause.id) && <Button onClick={() => setParams({ service: f.unit, tab: 'settings' })}>{t('tab.settings')}</Button>}
        <Button onClick={() => setParams({ service: f.unit, tab: undefined })}>{t('open')}</Button>
        {may && <Button busy={mark.busy} onClick={() => mark.run({ unit: f.unit, on: !f.seen })}>{t(f.seen ? 'fail.unsee' : 'fail.see')}</Button>}
      </div>
    </section>
  );
}
