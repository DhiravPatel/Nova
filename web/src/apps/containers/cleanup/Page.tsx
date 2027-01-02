import { Broom, CalendarClock, Pin, PinOff } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useCan, useRun, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Dialog, Field, Form, IconButton, JobProgress, List, Notice, Page, Section, Select, Time, Toolbar, View } from '@/ui';
import { EngineChoice, NoEngine, Scroll, useEngine } from '../frame.tsx';
import { useHolds } from '../volumes/Page.tsx';

type Kind = 'containers' | 'images' | 'volumes' | 'networks';
interface Spare { kind: Kind; id: string; name: string; size: number; at?: string; why: string; code?: number; keep?: string; project?: string; holds?: string; data?: boolean; label?: string; mine?: boolean }
interface Look { items: Spare[]; store: number; nothing: boolean }
interface Done { removed: Spare[]; stayed: { kind: string; id: string; name: string; why: string }[]; freed: number; store: number }
const kinds: Kind[] = ['containers', 'images', 'networks', 'volumes'];
const key = (s: { kind: string; id: string }) => `${s.kind} ${s.id}`;

/** What nobody uses. Everything is named before it goes; volumes are never chosen beforehand. */
export default function CleanupPage() {
  const t = useT('ctr');
  const e = useEngine();
  const holds = useHolds();
  const [days, setDays] = useState('7');
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const [store, setStore] = useState(false);
  const [data, setData] = useState(false);
  const [done, setDone] = useState<Done | null>(null);
  const may = useCan('containers.delete');
  const plans = useCan('automation.manage');
  const [plan, setPlan] = useState(false);
  const engine = e.engine?.kind ?? '';
  const state = useWish<Look>('clean.look', { engine, days: Number(days) }, { on: ['engine.cleaned', 'container.*', 'image.*'], enabled: !!engine && may });
  const keep = useAction<object, object>('clean.keep', { invalidate: 'clean.look' });
  const items = state.data?.items ?? [];
  const stays = (s: Spare) => !!s.keep;
  const run = useRun<object, Done>('clean.run', (o) => { setDone(o); setChosen(new Set()); setData(false); }, () => ({
    title: t('clean.askTitle', { name: e.engine?.name ?? '' }), body: t('clean.askBody'), verb: t('clean.do'), keep: t('clean.leave'), losses: items.filter((s) => chosen.has(key(s)) && s.kind === 'volumes').map((s) => ({ name: s.label || s.name, size: s.size < 0 ? undefined : format.bytes(s.size) })),
  }));
  // Chosen at first is only what can be made again. Another question begins anew.
  const of = `${engine} ${days}`;
  const ready = !!state.data;
  useEffect(() => {
    if (!ready) return;
    setChosen(new Set(items.filter((s) => !stays(s) && ['images', 'networks'].includes(s.kind)).map(key)));
    setStore(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- a later answer must not undo a choice
  }, [of, ready]);
  if (e.look.data && !e.engine) return <NoEngine />;
  const picked = items.filter((s) => chosen.has(key(s)) && !stays(s));
  const sum = picked.reduce((n, s) => n + Math.max(0, s.size), store ? (state.data?.store ?? 0) : 0);
  const loses = picked.some((s) => s.data);
  const why = !may ? t('no.right') : !e.full ? t('no.view') : undefined;
  const toggle = (l: Spare[], on: boolean) => setChosen((c) => { const n = new Set(c); for (const s of l) { if (on) n.add(key(s)); else n.delete(key(s)); } return n; });
  return (
    <Page toolbar={(
      <Toolbar label={t('bar')}><EngineChoice of={e} /><Select label={t('clean.age')} value={days} onChange={setDays} options={['1', '7', '30', '90'].map((d) => ({ value: d, label: t('clean.days', { count: Number(d) }) }))} /><Toolbar.Space />
        {may && plans && <Button icon={CalendarClock} disabledReason={why} onClick={() => setPlan(true)}>{t('clean.plan.open')}</Button>}
        <Button variant="danger" icon={Broom} busy={run.busy} disabledReason={why ?? (!picked.length && !store ? t('clean.choose') : loses && !data ? t('clean.dataFirst') : undefined)} onClick={() => { setDone(null); void run.go({ engine, days: Number(days), items: picked.map(({ kind, id, name }) => ({ kind, id, name })), ...(store && { store }), ...(data && loses && { data }) }); }}>{t('clean.doSum', { size: format.bytes(sum) })}</Button>
      </Toolbar>
    )}>
      {plan && <Plan engine={engine} days={Number(days)} onClose={() => setPlan(false)} />}
      <Scroll>
        <div className="flex flex-col gap-4 p-(--pad)">
          {run.job && <JobProgress job={run.job} />}
          {run.fault && <Notice tone="danger" title={run.fault.message} onClose={run.clear}>{run.fault.next}</Notice>}
          {done && <Notice tone="success" title={t('clean.done', { size: format.bytes(done.freed), count: done.removed.length })} onClose={() => setDone(null)}>{done.stayed.length > 0 && <><p>{t('clean.stayed')}</p>{done.stayed.map((s) => <p key={key(s)}>{s.name}: {t.has(`clean.stay.${s.why}`) ? t(`clean.stay.${s.why as 'used'}`) : t('clean.stay.other')}</p>)}</>}</Notice>}
          {!may ? <Notice title={t('no.right')} /> : (
            <View state={state} isEmpty={(d) => !d.items.length && !d.store} empty={{ icon: Broom, title: t('clean.nothing'), body: t('clean.nothingBody') }}>
              {(d) => (
                <>
                  <p className="mb-4 max-w-prose text-soft">{t('clean.body')}</p>
                  {d.nothing && <Notice title={t('clean.nothing')}>{t('clean.allKept')}</Notice>}
                  {kinds.map((k) => {
                    const l = d.items.filter((s) => s.kind === k);
                    const free = l.filter((s) => !stays(s));
                    const on = free.filter((s) => chosen.has(key(s)));
                    return l.length > 0 && (
                      <Section key={k} title={t(`section.${k}`)} description={t(`clean.about.${k}`)}>
                        {free.length > 1 && <Checkbox checked={on.length === free.length ? true : on.length ? 'mixed' : false} onChange={(v) => toggle(free, v)} label={t('clean.all', { count: free.length })} />}
                        <List label={t(`section.${k}`)} items={l} itemKey={key} render={(s) => (
                          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                            {!stays(s) && <Checkbox bare label={t('clean.pick', { name: s.label || s.name })} checked={chosen.has(key(s))} onChange={(v) => toggle([s], v)} />}
                            <div className="min-w-0 flex-1 basis-56">
                              <p className="font-semibold [overflow-wrap:anywhere]">{s.label || s.name}</p>
                              <p className="text-small text-soft">{t(`clean.why.${s.why as 'stopped'}`, { code: s.code ?? 0 })}{s.at && <> · <Time at={s.at} /></>}{k === 'volumes' && ` · ${s.data ? (s.holds ? holds({ seen: { kind: s.holds, files: 1, sure: true, at: '', names: [] } }) : t('clean.holdsData')) : t('volumes.empty')}`}</p>
                            </div>
                            {s.keep && <Badge tone="info">{t(t.has(`clean.keep.${s.keep}`) ? `clean.keep.${s.keep as 'marked'}` : 'clean.keep.marked')}</Badge>}
                            <span className="text-small text-soft">{s.size < 0 ? '–' : format.bytes(s.size)}</span>
                            {(!s.keep || s.mine) && !why && <IconButton icon={s.mine ? PinOff : Pin} label={t(s.mine ? 'clean.unpin' : 'clean.pin', { name: s.label || s.name })} onClick={() => { if (!s.mine) toggle([s], false); void keep.run({ engine, kind: s.kind, id: s.id, name: s.name, keep: !s.mine }); }} />}
                          </div>
                        )} />
                      </Section>
                    );
                  })}
                  {d.store > 0 && <Section title={t('clean.store')} description={t('clean.storeBody')}><Checkbox checked={store} onChange={setStore} label={t('clean.storeDo', { size: format.bytes(d.store) })} /></Section>}
                  {loses && <Notice tone="warning" title={t('clean.loses', { names: picked.filter((s) => s.data).map((s) => s.label || s.name).join(', ') })}><Checkbox checked={data} onChange={setData} label={t('volumes.loseYes')} /></Notice>}
                </>
              )}
            </View>
          )}
        </div>
      </Scroll>
    </Page>
  );
}

const times = { weekly: '0 3 * * 0', monthly: '0 3 1 * *' } as const;

/** The same again by itself, only with what can be made again (CTR-24 through AUT). */
function Plan({ engine, days, onClose }: { engine: string; days: number; onClose: () => void }) {
  const t = useT('ctr');
  const e = useEngine();
  const [what, setWhat] = useState({ images: true, networks: false, store: true });
  const [often, setOften] = useState<keyof typeof times>('weekly');
  const go = useAction<object, { id: string }>('clean.schedule', {
    faults: 'inline', done: () => t('clean.plan.done'), onDone: (s) => { onClose(); openApp('automation', { schedule: s.id }); },
    ask: () => ({ title: t('clean.plan.ask', { name: e.engine?.name ?? '' }), body: t('clean.plan.askBody'), verb: t('clean.plan.go'), keep: t('clean.leave') }),
  });
  return (
    <Dialog open onClose={onClose} title={t('clean.plan.title')} description={t('clean.plan.body')}>
      <Form submit={t('clean.plan.go')} busy={go.busy} fault={go.fault} onCancel={onClose} disabledReason={!Object.values(what).some(Boolean) ? t('clean.choose') : undefined}
        onSubmit={() => go.run({ engine, days, ...what, when: times[often], zone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' })}>
        {(['images', 'networks', 'store'] as const).map((k) => <Checkbox key={k} checked={what[k]} onChange={(v) => setWhat((w) => ({ ...w, [k]: v }))} label={t(k === 'store' ? 'clean.store' : `section.${k}`)} hint={t(k === 'store' ? 'clean.storeBody' : `clean.about.${k}`)} />)}
        <Field label={t('clean.plan.often')} hint={t('clean.plan.oftenHint', { count: days })}><Select value={often} onChange={setOften} options={(['weekly', 'monthly'] as const).map((v) => ({ value: v, label: t(`clean.plan.${v}`) }))} /></Field>
      </Form>
    </Dialog>
  );
}
