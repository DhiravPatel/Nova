import { ChevronLeft, ChevronRight, Clock } from 'lucide-react';
import { useT, type T } from '@/i18n';
import { canOpenObject, format, openApp, openObject, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, FaultNotice, Graph, IconButton, List, Notice, Page, Section, Select, Time, Toolbar, View } from '@/ui';
import { changeKinds, markText, percent, plainId, share, type Change, type Changes as Out, type Health, type HistoryOut } from './types.ts';

const spans = ['1', '3', '12', '24', '168'];

/** A change in words. What NOVA recorded as an event already has its sentence. */
export function changeText(t: T, c: Change): string {
  const o = c.object.name || c.object.id;
  const key = `mark.${c.name.replace('.', '_')}`;
  const own = c.source !== 'audit' && t.has(key);
  const text = own ? markText(t, { at: c.at, name: c.name, object: c.object, detail: c.detail }) : [c.title, o].filter(Boolean).join(': ') + (c.detail === 'failed' ? ` (${t('changes.failed')})` : c.detail ? ` (${c.detail})` : '');
  const more = c.more?.length ? t('changes.more', { text, list: format.list(c.more.slice(0, 3)), count: c.count }) : c.count > 1 ? t('changes.times', { text, count: c.count }) : text;
  return c.by ? t('mark.by', { text: more, name: c.by }) : more;
}

/** What happened before a moment (MON-14). NOVA never says that it was the cause. */
export function Changes({ health }: { health?: Health }) {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const around = typeof params.around === 'string' && !Number.isNaN(Date.parse(params.around)) ? params.around : '';
  const hours = spans.includes(String(params.hours)) ? String(params.hours) : '1';
  const kind = changeKinds.find((k) => k === params.kind) ?? '';
  const all = params.small === true;
  const project = typeof params.project === 'string' ? params.project : '';
  const out = useWish<Out>('mon.changes', { around, hours: Number(hours), show: kind ? [kind] : [], all, project }, { keep: true, everyMs: around ? undefined : 30_000 });
  const move = (by: number) => {
    const at = (around ? Date.parse(around) : Date.now()) + by * Number(hours) * 3_600_000;
    setParams({ around: at >= Date.now() ? undefined : new Date(at).toISOString() });
  };
  return (
    <Page padded toolbar={
      <Toolbar label={t('tab.changes')}>
        <Toolbar.Group label={t('changes.around')}>
          <IconButton icon={ChevronLeft} label={t('history.earlier')} onClick={() => move(-1)} />
          <IconButton icon={ChevronRight} label={t('history.later')} disabledReason={around ? undefined : t('changes.isNow')} onClick={() => move(1)} />
          <IconButton icon={Clock} label={t('changes.now')} onClick={() => setParams({ around: undefined, project: undefined })} />
        </Toolbar.Group>
        <Select small label={t('changes.span')} value={hours} onChange={(v) => setParams({ hours: v })} options={spans.map((v) => ({ value: v, label: t('changes.hours', { count: Number(v) }) }))} />
        <Select small label={t('changes.show')} value={kind} onChange={(v) => setParams({ kind: v || undefined })} options={[{ value: '', label: t('changes.kind.all') }, ...changeKinds.map((k) => ({ value: k, label: t(`changes.kind.${k}`) }))]} />
        <Checkbox label={t('changes.small')} checked={all} onChange={(v) => setParams({ small: v || undefined })} />
      </Toolbar>}>
      <View state={out} skeleton="text">
        {(c) => {
          const near = c.list.filter((x) => x.near);
          return (
            <>
              <p className="mb-3">{around ? t('changes.aroundText', { time: format.dateTime(c.around), from: format.dateTime(c.from) }) : t('changes.nowText', { from: format.dateTime(c.from) })}</p>
              <Curve c={c} health={health} />
              {c.notice && <div className="mt-4"><Notice title={c.notice.message}>{t('changes.outside')}</Notice></div>}
              {near.length > 0 && around && <div className="mt-4"><Notice tone="warning" title={t('changes.near', { count: near.length })}>{t('changes.nearHint')}</Notice></div>}
              {c.list.length > 0 && (
                <Section title={t('changes.list')}>
                  <List label={t('changes.list')} items={c.list} itemKey={(x) => `${x.at}${x.name}${x.object.id}${x.source}`} render={(x) => <Line c={x} mark={!!around} />} />
                </Section>
              )}
              {c.small > 0 && <p className="mt-3 text-soft">{t('changes.hiddenSmall', { count: c.small })}</p>}
              {c.hidden && <p className="mt-1 text-soft">{t('changes.hidden')}</p>}
            </>
          );
        }}
      </View>
    </Page>
  );
}

function Line({ c, mark }: { c: Change; mark: boolean }) {
  const t = useT('mon');
  const audit = useCan('audit.read');
  const o = plainId(c.object);
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span className="w-32 shrink-0 text-soft"><Time at={c.at} as="dateTime" /></span>
      <span className="min-w-0 flex-1 basis-56 [overflow-wrap:anywhere]">
        {changeText(t, c)}
        {c.source === 'outside' && <span className="block text-small text-soft">{t('changes.trace')}</span>}
      </span>
      {mark && c.near && <Badge tone="warning">{t('changes.nearMark')}</Badge>}
      <span className="text-small text-soft">{t(`changes.kind.${t.has(`changes.kind.${c.kind}`) ? c.kind : 'other'}`)}</span>
      {o.id && o.kind !== 'server' && canOpenObject(o) ? <Button small variant="quiet" onClick={() => openObject(o)}>{t('health.object', { name: o.name || o.id })}</Button>
        : c.source === 'audit' && audit && <Button small variant="quiet" onClick={() => openApp('audit', {})}>{t('changes.audit')}</Button>}
    </div>
  );
}

/** The changes below the curves of the same time. */
function Curve({ c, health }: { c: Out; health?: Health }) {
  const t = useT('mon');
  const h = useWish<HistoryOut>('mon.history', { series: ['cpu', 'mem.used'], from: c.from, to: c.until, points: 240 }, { keep: true });
  if (!h.data) return null;
  if (h.data.notice) return <FaultNotice fault={h.data.notice} />;
  const total = health?.machine.memory ?? 0;
  const points = (n: string, f: (v: number | null) => number | null) => (h.data!.series[n] ?? []).map((r) => [r[0], f(r[2])] as const);
  return (
    <Graph label={t('changes.graph')} height={140} min={0} max={100} from={Date.parse(c.from)} to={Date.parse(c.until)} value={percent} gapMs={Math.max(60_000, h.data.stepMs * 2.5)}
      marks={c.list.slice(0, 100).map((x) => ({ at: Date.parse(x.at), label: changeText(t, x) }))}
      series={[{ id: 'cpu', name: t('graph.cpu'), points: points('cpu', (v) => v) }, { id: 'mem', name: t('graph.mem'), points: points('mem.used', (v) => share(v, total)) }]} />
  );
}
