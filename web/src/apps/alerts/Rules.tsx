import { History, Layers, Plus, Power, SlidersHorizontal, Trash2, Undo2 } from 'lucide-react';
import { useRef, useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Button, Choice, Dialog, Field, Form, List, NumberInput, Page, Section, Select, State, Switch, Table, Time, Toolbar, View, type MenuItem } from '@/ui';
import { OwnRule, sentence, useTest, Versions } from './Own.tsx';
import { amount, type Floods, type Report, type Rule, type Rules as RulesOut, type Search } from './types.ts';

interface RuleIn { id: string; on: boolean; threshold: number }
const sets = ['by-label', 'calm', 'normal', 'strict'];

const strings = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);
/** The Log Center opens this page with a search that shall become a rule. */
function asked(v: unknown): Search | undefined {
  if (typeof v !== 'object' || !v) return undefined;
  const s = v as Record<string, unknown>;
  return { sources: strings(s.sources), text: typeof s.text === 'string' ? s.text : '', levels: strings(s.levels) };
}

function limit(t: T, r: Rule) {
  if (r.own) return sentence(t, r.own);
  const l = r.unit === 'percent' ? t('rules.limitPercent', { value: r.threshold }) : r.unit === 'crashes' ? t('rules.limitCrashes', { value: r.threshold }) : '';
  if (!l) return t('rules.limitNone');
  return r.afterMs ? t('rules.after', { limit: l, time: format.duration(r.afterMs) }) : l;
}

export function Rules() {
  const t = useT('alr');
  const { params, setParams } = useWindow();
  const manage = useCan('alerts.manage');
  const rules = useWish<RulesOut>('alerts.rules', {}, { on: ['alert.*', 'setting.changed'], keep: true });
  const choose = useAction<{ set: string }, { before: string }>('alerts.set.choose', {
    invalidate: 'alerts.rules', done: (_, i) => t('rules.changedSet', { set: t(`rules.${i.set}`) }), undo: (o) => ({ action: 'alerts.set.choose', input: { set: o.before } }),
  });
  const name = useRef('');
  const change = useAction<RuleIn, { before: RuleIn }>('alerts.rule.set', {
    invalidate: 'alerts.rules', undo: (o) => ({ action: 'alerts.rule.set', input: o.before }), onDone: () => setParams({ rule: undefined }),
    done: (o, i) => t(o.before.on === i.on ? 'rules.saved' : i.on ? 'rules.wasOn' : 'rules.wasOff', { name: name.current }),
  });
  const set = (r: Rule, more: Partial<RuleIn>) => {
    name.current = r.name;
    return change.run({ id: r.id, on: r.on, threshold: r.threshold === r.standard ? 0 : r.threshold, ...more });
  };
  const test = useTest();
  const remove = useAction<{ id: string }>('alerts.own.remove', { invalidate: 'alerts.rules', done: () => t('own.removed', { name: name.current }), undo: (_, i) => ({ action: 'alerts.own.restore', input: { id: i.id, version: 0 } }) });
  const [older, setOlder] = useState<Rule | null>(null);
  const [combine, setCombine] = useState(false);
  const ownMenu = (r: Rule): MenuItem[] => [
    { label: t('rules.edit'), icon: SlidersHorizontal, run: () => setParams({ rule: r.id }) }, { label: test.label, icon: test.icon, run: () => test.run(r.id) }, { label: t('own.older'), icon: History, run: () => setOlder(r) }, 'divider',
    { label: t('own.remove'), icon: Trash2, danger: true, run: () => { name.current = r.name; void remove.run({ id: r.id }); } },
  ];
  const edited = rules.data?.rules.find((r) => r.id === params.rule);
  return (
    <Page toolbar={rules.data && (
      <Toolbar label={t('rules.strictness')}>
        <div className="w-56 max-w-full"><Select small label={t('rules.strictness')} value={rules.data.set} onChange={(s) => manage && choose.run({ set: s })} options={sets.map((s) => ({ value: s, label: t(`rules.${s}`) }))} /></div>
        <span className="text-small text-soft">{t(`rules.hint.${rules.data.set}`, { set: t(`rules.${rules.data.effective}`) })}</span>
        <Toolbar.Space />
        {manage && <Button icon={Layers} onClick={() => setCombine(true)}>{t('floods.open')}</Button>}
        {manage && <Button icon={Plus} variant="primary" onClick={() => setParams({ rule: 'new' })}>{t('own.add')}</Button>}
      </Toolbar>)}
      footer={rules.data?.missing ? t('rules.missing', { count: rules.data.missing }) : undefined}>
      <View state={rules}>
        {(d) => (
          <Table label={t('tab.rules')} rows={d.rules} rowKey={(r) => r.id} fileName={t('tab.rules')} summary={t('rules.count', { count: d.rules.length })} onOpen={manage ? (r) => r.change && setParams({ rule: r.id }) : undefined}
            menu={manage ? ([r]) => (r?.own ? (r.change ? ownMenu(r) : []) : r ? [
              { label: t('rules.edit'), icon: SlidersHorizontal, run: () => setParams({ rule: r.id }) },
              { label: r.on ? t('rules.switchOff') : t('rules.switchOn'), icon: Power, run: () => set(r, { on: !r.on }) },
              ...(r.changed && r.on ? [{ label: t('rules.reset'), icon: Undo2, run: () => set(r, { threshold: 0 }) }] : []),
            ] : []) : undefined}
            columns={[
              { id: 'name', header: t('rules.col.name'), value: (r) => r.name },
              { id: 'state', header: t('rules.col.state'), value: (r) => (r.on ? (r.learning ? 2 : 1) : 0), cell: (r) => (!r.on ? <State tone="neutral">{t('rules.off')}</State> : r.learning ? <State tone="info">{t('rules.learning')}</State> : <State tone="success">{t('rules.on')}</State>), width: 110 },
              { id: 'severity', header: t('rules.col.severity'), value: (r) => t(`severity.${r.severity}`), width: 100, hideBelow: 560 },
              { id: 'limit', header: t('rules.col.limit'), value: (r) => limit(t, r), width: 190, hideBelow: 640 },
              { id: 'last', header: t('rules.col.last'), value: (r) => r.lastAt, cell: (r) => (r.lastAt ? <Time at={r.lastAt} /> : t('rules.never')), width: 120, hideBelow: 760 },
            ]} />
        )}
      </View>
      {manage && (params.rule === 'new' || edited?.own) && <OwnRule key={String(params.rule)} rule={edited?.own} search={params.rule === 'new' ? asked(params.search) : undefined} onClose={() => setParams({ rule: undefined, search: undefined })} />}
      {older && <Versions id={older.id} name={older.name} onClose={() => setOlder(null)} />}
      {combine && rules.data && <Combine now={rules.data.floods} onClose={() => setCombine(false)} />}
      {edited && !edited.own && edited.change && manage && <Edit key={edited.id} r={edited} busy={change.busy} onClose={() => setParams({ rule: undefined })} onSave={(m) => set(edited, m)} />}
    </Page>
  );
}

function Edit({ r, busy, onClose, onSave }: { r: Rule; busy: boolean; onClose: () => void; onSave: (m: Partial<RuleIn>) => unknown }) {
  const t = useT('alr');
  const [on, setOn] = useState(r.on);
  const [v, setV] = useState<number | null>(r.threshold);
  const bad = r.max > 0 && (v === null || v < r.min || v > r.max);
  return (
    <Dialog open onClose={onClose} title={r.name} description={t('first', { step: r.first })} size="small">
      <Form submit={t('rules.save')} busy={busy} onCancel={onClose} onSubmit={() => !bad && onSave({ on, threshold: v === r.standard || !r.max ? 0 : (v ?? 0) })}>
        <Switch checked={on} onChange={setOn} label={t('rules.active')} hint={r.learning ? t('rules.learningHint') : undefined} />
        {r.max > 0 && <Field required label={t('rules.threshold')} hint={t('rules.standard', { value: r.standard })}><NumberInput value={v} onChange={setV} min={r.min} max={r.max} unit={t(`rules.${r.unit}`)} /></Field>}
      </Form>
    </Dialog>
  );
}

/** How equal and connected alerts become one message, and which rules nobody listens to (ALR-08). */
function Combine({ now, onClose }: { now: Floods; onClose: () => void }) {
  const t = useT('alr');
  const { setParams } = useWindow();
  const [f, setF] = useState(now);
  const [minutes, setMinutes] = useState<number | null>(now.minutes);
  const report = useWish<Report>('alerts.report');
  const save = useAction<Floods, { before: Floods }>('alerts.floods.set', { faults: 'inline', invalidate: 'alerts.rules', done: () => t('floods.saved'), undo: (o) => ({ action: 'alerts.floods.set', input: o.before }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('floods.title')} description={t('floods.hint')}>
      <Form submit={t('floods.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => minutes !== null && save.run({ ...f, minutes })}>
        <Choice label={t('floods.by')} value={f.by} onChange={(by) => setF({ ...f, by })} options={(['cause', 'project', 'time', 'off'] as const).map((v) => ({ value: v, label: t(`floods.way.${v}`), hint: t(`floods.wayHint.${v}`) }))} />
        <Switch label={t('floods.repeat')} hint={t('floods.repeatHint')} checked={f.repeat === 'often'} onChange={(on) => setF({ ...f, repeat: on ? 'often' : 'never' })} />
        {f.repeat === 'often' && <Field label={t('floods.every')} required><NumberInput value={minutes} onChange={setMinutes} min={15} max={1440} unit={t('floods.minutes')} /></Field>}
      </Form>
      <Section title={t('floods.report')}>
        <View state={report} skeleton="text">
          {(r) => r.noisy.length === 0 ? <p className="text-soft">{t('floods.quiet', { count: r.total })}</p> : (
            <List label={t('floods.report')} items={r.noisy} itemKey={(n) => n.rule}
              render={(n) => (
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="min-w-0 flex-1 basis-52">{t('floods.noisy', { name: n.name, times: n.times, ignored: n.ignored })}{n.better !== undefined && ` ${t('floods.better', { value: amount('percent', n.better) })}`}</span>
                  <Button small onClick={() => { onClose(); setParams({ rule: n.rule }); }}>{t('floods.change', { name: n.name })}</Button>
                </div>
              )} />
          )}
        </View>
      </Section>
    </Dialog>
  );
}
