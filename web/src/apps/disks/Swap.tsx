import { MemoryStick, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useRun, useWindow, type WishState } from '@/sdk';
import { Button, Choice, Empty, Field, Form, JobProgress, KeyValue, Meter, Notice, Page, Section, Select, View } from '@/ui';
import type { Devices, SwapDone } from './types.ts';

const M = 2 ** 20;
const steps = [256, 512, 1024, 1536, 2048, 3072, 4096, 6144, 8192];
const label = (n: number) => (n < 1024 * M ? `${format.number(n / M)} MB` : `${format.number(n / (1024 * M))} GB`);

export function Swap({ state }: { state: WishState<Devices> }) {
  const [done, setDone] = useState<SwapDone | null>(null); // the form begins anew after a change, this stays
  return <Page padded><View state={state} skeleton="text">{(d) => <Body key={`${d.swap.own} ${d.swap.rare}`} d={d} changed={state.retry} done={done} setDone={setDone} />}</View></Page>;
}

function Body({ d, changed, done, setDone }: { d: Devices; changed: () => void; done: SwapDone | null; setDone: (d: SwapDone | null) => void }) {
  const t = useT('sto');
  const { setParams } = useWindow();
  const s = d.swap;
  const [size, setSize] = useState(s.own || d.advice);
  const [use, setUse] = useState<'rare' | 'normal'>(s.own && !s.rare ? 'normal' : 'rare');
  const run = useRun<{ size: number; rare: boolean }, SwapDone>('disks.swap', (o) => { setDone(o); changed(); });
  const may = can('storage.manage');
  const go = (n: number, rare: boolean) => { setDone(null); void run.go({ size: n, rare }); };
  const fits = steps.map((n) => n * M).filter((n) => n <= s.most);
  const sizes = [...new Set([...fits, ...(s.own ? [s.own] : []), ...(d.advice <= s.most ? [d.advice] : [])])].sort((a, b) => a - b);
  const same = size === s.own && (use === 'rare') === s.rare;
  return (
    <div className="mx-auto flex max-w-2xl flex-col gap-4">
      <Section title={t('swap.title')} description={t('swap.body')}>
        {s.total > 0 ? <Meter label={t('swap.now')} value={s.used} max={s.total} text={t('swap.used', { used: format.bytes(s.used), total: format.bytes(s.total) })} warnAt={0.5} dangerAt={0.9} /> : <p>{t('swap.none')}</p>}
        <KeyValue items={[
          { label: t('swap.memory'), value: format.bytes(s.memory) },
          { label: t('swap.own'), value: s.own ? label(s.own) : t('swap.noOwn') },
          ...(s.others ? [{ label: t('swap.others'), value: t('swap.othersCount', { count: s.others }) }] : []),
          { label: t('swap.week'), value: d.week.hours < 24 ? t('swap.early') : d.week.most < 16 * M ? t('swap.unused') : t('swap.most', { size: format.bytes(d.week.most), busy: d.week.busy, hours: d.week.hours }) },
        ]} />
      </Section>
      {d.week.constant && <Notice tone="warning" title={t('swap.constant')} action={{ label: t('swap.look'), icon: MemoryStick, run: () => void openApp('monitor') }}>{t('swap.constantBody')}</Notice>}
      {done && <Notice tone="success" title={done.own ? t('swap.made', { size: label(done.own) }) : t('swap.removed')} action={may ? { label: t('swap.undo'), run: () => go(done.before.size, done.before.rare) } : undefined} onClose={() => setDone(null)} />}
      {run.job && <JobProgress job={run.job} />}
      {!s.possible ? <Empty title={t('swap.impossible')} body={t('swap.impossibleBody')} />
        : !may ? <Notice title={t('swap.noRight')} />
          : !sizes.length ? <Notice tone="warning" title={t('swap.noRoom', { size: format.bytes(s.free) })} action={can('storage.clean') ? { label: t('tab.clean'), run: () => setParams({ tab: 'clean' }) } : undefined}>{t('swap.noRoomBody')}</Notice>
            : (
              <Section title={t(s.own ? 'swap.change' : 'swap.create')}>
                <Form submit={t(s.own ? 'swap.changeDo' : 'swap.createDo', { size: label(size) })} busy={run.busy} fault={run.fault} disabledReason={same ? t('swap.same') : undefined} onSubmit={() => go(size, use === 'rare')}>
                  <Field label={t('size')} hint={t('swap.sizeHint', { size: label(d.advice), memory: format.bytes(s.memory) })}><Select value={String(size)} onChange={(v) => setSize(Number(v))} options={sizes.map((n) => ({ value: String(n), label: n === d.advice ? t('swap.advised', { size: label(n) }) : label(n) }))} /></Field>
                  <Choice label={t('swap.use')} value={use} onChange={setUse} options={[{ value: 'rare', label: t('swap.rare'), hint: t('swap.rareHint') }, { value: 'normal', label: t('swap.normal'), hint: t('swap.normalHint') }]} />
                  <p className="text-soft">{t(s.media === 'hdd' ? 'swap.slow' : s.media === 'virtual' || s.media === 'network' ? 'swap.costs' : 'swap.wears')}</p>
                </Form>
                {s.own > 0 && <div className="mt-4"><Button icon={Trash2} busy={run.busy} onClick={() => go(0, false)}>{t('swap.remove')}</Button></div>}
              </Section>
            )}
    </div>
  );
}
