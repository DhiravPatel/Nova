import { Pause, Pencil, Play, Plus, RefreshCw, Trash2 } from 'lucide-react';
import { useRef, useState } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, openApp, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Button, Checkbox, Combobox, Dialog, Field, Form, Graph, KeyValue, Notice, NumberInput, Page, PlainTable, Section, Select, Sparkline, State, Table, TextInput, Toolbar, View, type MenuItem, type Point } from '@/ui';
import { checkKinds, millis, type Answer, type Availability, type Check, type CheckOut, type CheckRow, type ChecksOut } from './types.ts';

const tones = { new: 'info', up: 'success', down: 'danger', unknown: 'warning', paused: 'off' } as const;
const reason = (t: T, r: string | undefined, status?: number) => (!r ? '' : r === 'status' && status ? t('check.reason.statusCode', { status }) : t(t.has(`check.reason.${r}`) ? `check.reason.${r}` : 'check.reason.broken'));
const fresh: Check = { id: '', name: '', kind: 'web', target: 'https://', port: 443, expect: '', everySeconds: 60, project: '', inner: false, paused: false, from: 'here' };
const reads = ['mon.checks', 'mon.check.get'];

function useChecks() {
  const t = useT('mon');
  const name = useRef('');
  const run = useAction<{ id: string }, Answer>('mon.check.run', { invalidate: reads, done: (a) => (a.ok ? t('check.answered', { name: name.current, time: millis(a.total) }) : t('check.notAnswered', { name: name.current, reason: reason(t, a.reason, a.status) })) });
  const pause = useAction<{ id: string; paused: boolean }>('mon.check.pause', { invalidate: reads, done: (_, i) => t(i.paused ? 'check.pausedNow' : 'check.goesOn', { name: name.current }), undo: (_, i) => ({ action: 'mon.check.pause', input: { id: i.id, paused: !i.paused } }) });
  const remove = useAction<{ id: string }>('mon.check.remove', { invalidate: 'mon.checks', done: () => t('check.removed', { name: name.current }), undo: (_, i) => ({ action: 'mon.check.restore', input: { id: i.id } }) });
  const go = (c: CheckRow, fn: () => unknown) => {
    name.current = c.name;
    void fn();
  };
  return {
    busy: run.busy || pause.busy || remove.busy,
    run: (c: CheckRow) => go(c, () => run.run({ id: c.id })), pause: (c: CheckRow) => go(c, () => pause.run({ id: c.id, paused: !c.paused })), remove: (c: CheckRow) => go(c, () => remove.run({ id: c.id })),
  };
}

/** Regular questions to addresses (MON-13). */
export function Checks() {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const may = useCan('alerts.manage');
  const out = useWish<ChecksOut>('mon.checks', {}, { everyMs: 15_000, on: ['alert.*'], keep: true });
  const act = useChecks();
  const open = (c: CheckRow) => setParams({ check: c.id });
  const edit = typeof params.edit === 'string' ? params.edit : '';
  const offered = out.data?.suggestions.find((s) => s.target === params.target);
  const start = edit === 'new' ? { ...fresh, ...(offered ? { name: offered.name, target: offered.target, project: offered.project } : {}) } : out.data?.list.find((c) => c.id === edit);
  const close = () => setParams({ edit: undefined, target: undefined });
  const menu = (c: CheckRow): MenuItem[] => [
    { label: t('check.run'), icon: RefreshCw, run: () => act.run(c) },
    ...(c.may ? [
      { label: t('check.edit'), icon: Pencil, run: () => setParams({ edit: c.id }) },
      { label: t(c.paused ? 'check.continue' : 'check.pause'), icon: c.paused ? Play : Pause, run: () => act.pause(c) },
      'divider' as const,
      { label: t('check.remove'), icon: Trash2, danger: true, run: () => act.remove(c) },
    ] : []),
  ];
  const full = out.data && out.data.list.length >= out.data.most;
  return (
    <Page toolbar={may && (
      <Toolbar label={t('tab.checks')}>
        <Button icon={Plus} disabledReason={full ? t('check.full', { most: out.data!.most }) : undefined} onClick={() => setParams({ edit: 'new' })}>{t('check.add')}</Button>
      </Toolbar>)}>
      <div className="flex h-full min-h-0 flex-col">
        {out.data?.network && <div className="p-2"><Notice tone="warning" title={t('check.network')}>{t('check.networkHint')}</Notice></div>}
        {may && !!out.data?.suggestions.length && !full && (
          <div className="p-2">
            <Notice title={t('check.suggest', { count: out.data.suggestions.length })}>
              <div className="mt-2 flex flex-wrap gap-2">{out.data.suggestions.slice(0, 5).map((s) => <Button key={s.target} small icon={Plus} onClick={() => setParams({ edit: 'new', target: s.target })}>{t('check.addNamed', { name: s.name })}</Button>)}</div>
            </Notice>
          </div>
        )}
        <div className="min-h-0 flex-1">
          <View state={out} isEmpty={(c) => c.list.length === 0} empty={{ title: t('check.empty'), body: t('check.emptyBody'), action: may ? { label: t('check.add'), run: () => setParams({ edit: 'new' }) } : undefined }}>
            {(c) => (
              <Table label={t('tab.checks')} rows={c.list} rowKey={(r) => r.id} fileName={t('tab.checks')} onOpen={open} menu={may ? ([r]) => (r ? menu(r) : []) : undefined} summary={t('check.count', { count: c.list.length })}
                columns={[
                  { id: 'name', header: t('top.name'), value: (r) => r.name },
                  { id: 'state', header: t('programs.col.state'), value: (r) => t(`check.state.${r.state}`), cell: (r) => <State tone={tones[r.state]}>{t(`check.state.${r.state}`)}</State>, width: 150 },
                  { id: 'why', header: t('check.why'), value: (r) => (r.state === 'down' ? reason(t, r.last?.reason, r.last?.status) : r.notice?.message ?? ''), width: 220, hideBelow: 760 },
                  { id: 'time', header: t('check.time'), value: (r) => (r.last?.ok ? r.last.total : null), cell: (r) => millis(r.last?.ok ? r.last.total : undefined), align: 'end', width: 100 },
                  { id: 'recent', header: t('check.recent'), value: (r) => r.recent.at(-1), sortable: false, cell: (r) => <Sparkline points={r.recent.map((v, i): Point => [i, v < 0 ? null : v])} gapMs={1.5} />, width: 110, hideBelow: 640 },
                  { id: 'every', header: t('check.every'), value: (r) => r.everySeconds, cell: (r) => format.duration(r.everySeconds * 1000), align: 'end', width: 90, hideBelow: 860 },
                ]} />
            )}
          </View>
        </div>
        <p className="border-t border-line px-(--pad) py-2 text-small text-soft">
          {t('check.fromHere')} {can('alerts.manage') && <Button small variant="quiet" onClick={() => openApp('alerts', { tab: 'life' })}>{t('check.life')}</Button>}
        </p>
      </div>
      {start && may && <Edit key={edit + start.target} start={start} mayInner={!!out.data?.mayInner} onClose={close} />}
      {typeof params.check === 'string' && !edit && <Details key={params.check} id={params.check} act={act} may={may} onClose={() => setParams({ check: undefined })} />}
    </Page>
  );
}

const ends = (t: T, a: Answer) => (a.ends ? [{ label: t('check.ends'), value: format.dateTime(a.ends) }] : []);

function Parts({ a }: { a: Answer }) {
  const t = useT('mon');
  return (
    <KeyValue items={[
      ...(['name', 'connect', 'encrypt', 'wait', 'read'] as const).filter((k) => a[k] > 0).map((k) => ({ label: t(`check.part.${k}`), value: millis(a[k]) })),
      { label: t('check.part.total'), value: millis(a.total) }, ...(a.status ? [{ label: t('check.status'), value: String(a.status) }] : []), ...ends(t, a),
    ]} />
  );
}

function Details({ id, act, may, onClose }: { id: string; act: ReturnType<typeof useChecks>; may: boolean; onClose: () => void }) {
  const t = useT('mon');
  const { setParams } = useWindow();
  const [days, setDays] = useState('7');
  const out = useWish<CheckOut>('mon.check.get', { id, days: Number(days) }, { everyMs: 15_000, keep: true });
  const c = out.data;
  const upText = (a: Availability) => (a.percent === undefined ? t('check.noAnswerYet') : format.percent(a.percent / 100, 2));
  return (
    <Dialog open onClose={onClose} size="large" title={c?.name ?? t('tab.checks')} description={c?.target}
      footer={<>
        <Button onClick={onClose}>{t('details.close')}</Button>
        {c?.may && may && <Button icon={Pencil} onClick={() => setParams({ edit: id })}>{t('check.edit')}</Button>}
        {c && may && <Button variant="primary" icon={RefreshCw} busy={act.busy} onClick={() => act.run(c)}>{t('check.run')}</Button>}
      </>}>
      <View state={out} skeleton="text">
        {(d) => (
          <div className="flex flex-col gap-4">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <State tone={tones[d.state]}>{t(`check.state.${d.state}`)}</State>
              {d.since && d.state !== 'new' && <span className="text-soft">{t('since', { time: format.dateTime(d.since) })}</span>}
              {d.state === 'down' && <span>{reason(t, d.last?.reason, d.last?.status)}</span>}
            </div>
            {d.notice && <Notice tone="warning" title={d.notice.message}>{d.notice.next}</Notice>}
            {d.last?.reason === 'sign-in' && <Notice title={t('check.signIn')}>{t('check.signInHint')}</Notice>}
            <div className="flex flex-wrap items-center justify-between gap-2">
              <Select small label={t('history.period')} value={days} onChange={setDays} options={['1', '7', '30', '90'].map((v) => ({ value: v, label: t('check.days', { count: Number(v) }) }))} />
              <p>{t('check.available', { value: upText(d.period) })}</p>
            </div>
            {d.hours.length > 1 && (
              <Graph label={t('check.graph')} height={150} min={0} value={millis} gapMs={2.5 * 3_600_000}
                series={[{ id: 'total', name: t('check.average'), points: d.hours.map((h): Point => [h[0], h[1] < 0 ? null : h[1] + h[2] + h[3] + h[4] + h[5]]), band: d.hours.map((h) => [h[0], h[1] < 0 ? null : 0, h[6] < 0 ? null : h[6]] as const) }]} />
            )}
            {d.last?.ok && <Section title={t('check.last', { time: format.dateTime(d.last.at) })}><Parts a={d.last} /></Section>}
            {d.months.length > 0 && (
              <Section title={t('check.months')}>
                <PlainTable label={t('check.months')} head={[t('check.month'), t('check.availability'), t('check.down'), t('check.gap')]}
                  rows={d.months.map((m) => ({ key: m.month!, cells: [m.month, upText(m), m.downMs ? format.duration(m.downMs) : '–', m.gapMs > 60_000 ? format.duration(m.gapMs) : '–'] }))} />
                <p className="mt-2 text-small text-soft">{t('check.gapHint')}</p>
              </Section>
            )}
            <Section title={t('check.failures')}>
              {d.failures.length === 0 ? <p className="text-soft">{t('check.noFailures')}</p> : (
                <PlainTable label={t('check.failures')} head={[t('check.began'), t('check.lasted'), t('check.why')]}
                  rows={d.failures.map((f) => ({ key: f.began, cells: [format.dateTime(f.began), f.ended ? format.duration(Date.parse(f.ended) - Date.parse(f.began)) : t('check.still'), reason(t, f.reason, f.status)] }))} />
              )}
            </Section>
          </div>
        )}
      </View>
    </Dialog>
  );
}

function Edit({ start, mayInner, onClose }: { start: Check; mayInner: boolean; onClose: () => void }) {
  const t = useT('mon');
  const [c, setC] = useState<Check>(() => ({ id: start.id, name: start.name, kind: start.kind, target: start.target, port: start.port, expect: start.expect, everySeconds: start.everySeconds, project: start.project, inner: start.inner, paused: start.paused, from: 'here' }));
  const [port, setPort] = useState<number | null>(start.port || 443);
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list', {}, { enabled: can('projects.read') });
  const set = (more: Partial<Check>) => setC((x) => ({ ...x, ...more }));
  const input = (): Check => ({ ...c, target: c.target.trim(), port: c.kind === 'port' || c.kind === 'certificate' ? (port ?? 0) : 0, expect: c.kind === 'web' || c.kind === 'name' ? c.expect : '' });
  const save = useAction<Check, Check>('mon.check.save', { faults: 'inline', invalidate: reads, done: (o) => t('check.saved', { name: o.name }), onDone: onClose });
  const attempt = useAction<Check, Answer>('mon.check.try', { faults: 'inline' });
  const [answer, setAnswer] = useState<Answer | null>(null);
  const list = projects.data?.projects ?? [];
  return (
    <Dialog open sticky onClose={onClose} title={start.id ? t('check.editTitle', { name: start.name }) : t('check.add')}>
      <Form submit={t('check.save')} busy={save.busy} fault={save.fault ?? attempt.fault} onCancel={onClose} onSubmit={() => save.run(input())}>
        <Field label={t('check.question')}>
          <Select value={c.kind} onChange={(kind) => set({ kind, target: kind === 'web' ? (c.target.includes('://') ? c.target : `https://${c.target}`) : c.target.replace(/^https?:\/\//, '').replace(/[/:].*$/, '') })} options={checkKinds.map((k) => ({ value: k, label: t(`check.kind.${k}`), hint: t(`check.kindHint.${k}`) }))} />
        </Field>
        <Field label={t(c.kind === 'web' ? 'check.address' : 'check.host')} required hint={t(c.kind === 'web' ? 'check.addressHint' : 'check.hostHint')}><TextInput mono value={c.target} onChange={(target) => set({ target })} /></Field>
        {(c.kind === 'port' || c.kind === 'certificate') && <Field label={t('check.port')} required><NumberInput value={port} onChange={setPort} min={1} max={65_535} /></Field>}
        {(c.kind === 'web' || c.kind === 'name') && <Field label={t(`check.expect.${c.kind}`)} hint={t(`check.expectHint.${c.kind}`)}><TextInput value={c.expect} onChange={(expect) => set({ expect })} /></Field>}
        <Field label={t('check.nameLabel')} hint={t('check.nameHint')}><TextInput value={c.name} onChange={(name) => set({ name })} /></Field>
        <Field label={t('check.every')}><Select value={String(c.everySeconds)} onChange={(v) => set({ everySeconds: Number(v) })} options={[...new Set([30, 60, 120, 300, 600, 1800, 3600, c.everySeconds])].sort((a, b) => a - b).map((s) => ({ value: String(s), label: format.duration(s * 1000) }))} /></Field>
        <Field label={t('kind.project')} hint={t('check.projectHint')}>
          {list.length > 12 ? <Combobox strict value={c.project} onChange={(project) => set({ project })} options={list.map((p) => ({ value: p.id, label: p.name }))} />
            : <Select value={c.project} onChange={(project) => set({ project })} options={[{ value: '', label: t('check.noProject') }, ...list.map((p) => ({ value: p.id, label: p.name }))]} />}
        </Field>
        {mayInner && <Checkbox label={t('check.inner')} hint={t('check.innerHint')} checked={c.inner} onChange={(inner) => set({ inner })} />}
        <div className="flex flex-col gap-2">
          <Button icon={RefreshCw} busy={attempt.busy} onClick={async () => setAnswer((await attempt.run(input())) ?? null)}>{t('check.try')}</Button>
          {answer && <Notice tone={answer.ok ? 'success' : 'warning'} title={answer.ok ? t('check.tryGood', { time: millis(answer.total) }) : reason(t, answer.reason, answer.status)}>{answer.ok ? <Parts a={answer} /> : answer.reason === 'sign-in' ? t('check.signInHint') : answer.reason === 'robots' ? t('check.robotsHint') : undefined}</Notice>}
        </div>
      </Form>
    </Dialog>
  );
}
