import { ArrowLeft, RefreshCw, Settings2, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useRun, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Code, Dialog, Field, Form, IconButton, JobProgress, List, Notice, NumberInput, Page, Section, State, TextInput, Time, Toolbar, View } from '@/ui';
import { Scroll } from '../frame.tsx';
import type { Follow, Newer, Update, Updated } from './types.ts';

interface Input { targets: { engine: string; id: string; name: string }[]; to?: string; large?: boolean; lose?: boolean }
const ref = (n: Newer) => ({ engine: n.engine, id: n.container, name: n.name });

/** Newer images for containers, one after another, and the way back. */
export function Updates({ back }: { back: () => void }) {
  const t = useT('ctr');
  const may = useCan('containers.update');
  const state = useWish<{ containers: Newer[]; next?: string }>('images.newer', {}, { on: ['container.*', 'image.*'] });
  const past = useWish<{ updates: Update[] }>('images.updates', {}, { on: ['container.*'] });
  const check = useAction<object, object>('images.newer.check', { done: () => t('updates.asked'), invalidate: 'images.newer' });
  const [chosen, setChosen] = useState<string[]>([]);
  const [rule, setRule] = useState<Newer | null>(null);
  const [to, setTo] = useState<{ of: Newer; version: string } | null>(null);
  const [backTo, setBackTo] = useState<Update | null>(null);
  const [done, setDone] = useState<Updated[] | null>(null);
  const words = (i: Input) => ({ title: t('updates.askTitle', { names: i.targets.map((x) => x.name).join(', '), count: i.targets.length }), body: t('updates.askBody'), verb: t('updates.askVerb', { count: i.targets.length, name: i.targets[0]!.name }), keep: t('guard.leave') });
  const run = useRun<Input, Updated[]>('images.update', (l) => { setDone(l); setChosen([]); setTo(null); }, words);
  const fits = (n: Newer) => !!n.target && !n.stack && !n.skipped;
  const go = (i: Input) => { setDone(null); void run.go(i); };
  const early = !!state.data?.next && Date.parse(state.data.next) > Date.now();
  return (
    <Page toolbar={(
      <Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('images.back')} onClick={back} /><h2 className="font-semibold">{t('images.updates')}</h2><Toolbar.Space />
        {may && <Button icon={RefreshCw} busy={check.busy} disabledReason={early && state.data!.containers.length ? t('updates.early', { at: format.time(state.data!.next!) }) : undefined} onClick={() => void check.run({})}>{t('updates.check')}</Button>}
        {may && <Button variant="primary" busy={run.busy} disabledReason={chosen.length ? undefined : t('updates.choose')} onClick={() => go({ targets: state.data!.containers.filter((n) => chosen.includes(n.container)).map(ref) })}>{t('updates.do', { count: chosen.length })}</Button>}
      </Toolbar>
    )}>
      <Scroll><div className="flex flex-col gap-4 p-(--pad)">
        {run.job && <JobProgress job={run.job} />}
        {run.fault && !to && <Notice tone="danger" title={run.fault.message} onClose={run.clear}>{run.fault.next}</Notice>}
        {done && <Notice tone="success" title={t('updates.done', { names: done.map((d) => d.name).join(', '), count: done.length })} onClose={() => setDone(null)}>{t('updates.doneBody')}</Notice>}
        <Section title={t('updates.title')} description={t('updates.body')}>
          <View state={state} isEmpty={(d) => !d.containers.length} empty={{ title: t('updates.none'), body: t('updates.noneBody') }}>
            {(d) => (
              <List label={t('updates.title')} items={d.containers} itemKey={(n) => n.container} render={(n) => (
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  {may && <Checkbox bare label={t('updates.pick', { name: n.name })} checked={chosen.includes(n.container)} onChange={(on) => setChosen((l) => (on ? [...l, n.container] : l.filter((x) => x !== n.container)))} />}
                  <div className="min-w-0 flex-1 basis-60">
                    <p className="flex flex-wrap items-center gap-2 font-semibold [overflow-wrap:anywhere]">{n.name}{n.stack && <Badge>{t('updates.stack', { name: n.stack })}</Badge>}{n.follow.how === 'window' && <Badge tone="info">{t('updates.auto', { from: n.follow.from, to: n.follow.to })}</Badge>}</p>
                    <p className="text-small text-soft"><Code>{n.image}</Code> {t('updates.at')} <Time at={n.at} /></p>
                    {n.fault ? <State tone="warning">{t(t.has(`updates.fault.${n.fault}`) ? `updates.fault.${n.fault as 'other'}` : 'updates.fault.other')}</State> : n.target ? <p className="text-small">{t(n.kind === 'same' ? 'updates.sameName' : n.kind === 'small' ? 'updates.small' : 'updates.fixes')} <Code>{n.target}</Code>{n.skipped && ` ${t('updates.skipped')}`}</p> : <State tone="success">{t('updates.newest')}</State>}
                    {n.notes && (n.target || n.large) && <p className="text-small"><a className="text-accent underline" href={n.notes} target="_blank" rel="noreferrer" aria-label={t('updates.notesOf', { name: n.name })}>{t('updates.notes')}</a></p>}
                    {n.large && <p className="text-small text-soft">{t('updates.large')} <Code>{n.large}</Code></p>}
                  </div>
                  {may && !n.stack && <Button small aria-label={t('updates.versionOf', { name: n.name })} onClick={() => { run.clear(); setTo({ of: n, version: n.large || n.target || n.image }); }}>{t('updates.version')}</Button>}
                  {may && <IconButton icon={Settings2} label={t('updates.ruleOf', { name: n.name })} onClick={() => setRule(n)} />}
                </div>
              )} />
            )}
          </View>
          {chosen.length > 0 && state.data?.containers.some((n) => chosen.includes(n.container) && !fits(n)) && <Notice tone="warning" title={t('updates.notFit', { names: state.data.containers.filter((n) => chosen.includes(n.container) && !fits(n)).map((n) => n.name).join(', ') })}>{t('updates.notFitBody')}</Notice>}
        </Section>
        <Section title={t('updates.past')} description={t('updates.pastBody')}>
          <View state={past} isEmpty={(d) => !d.updates.length} empty={{ title: t('updates.noPast') }}>
            {(d) => (
              <List label={t('updates.past')} items={d.updates} itemKey={(u) => u.id} render={(u) => (
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <div className="min-w-0 flex-1 basis-60"><p className="font-semibold">{u.name}</p><p className="text-small [overflow-wrap:anywhere]"><Code>{short(u.before)}</Code> → <Code>{short(u.after)}</Code></p><p className="text-small text-soft"><Time at={u.at} />, {u.by}</p></div>
                  <State tone={u.result === 'updated' ? 'success' : u.result === 'reversed' ? 'warning' : 'danger'}>{t(`updates.result.${u.result}`)}</State>
                  {may && u.back && u.container && <Button small icon={Undo2} aria-label={t('updates.backOf', { name: u.name })} onClick={() => setBackTo(u)}>{t('updates.back')}</Button>}
                </div>
              )} />
            )}
          </View>
        </Section>
      </div></Scroll>
      {rule && <Rule of={rule} onClose={() => setRule(null)} />}
      {to && <Version at={to} run={run} go={go} onClose={() => { run.clear(); setTo(null); }} />}
      {backTo && <Back of={backTo} onClose={() => setBackTo(null)} />}
    </Page>
  );
}
const short = (image: string) => image.replace(/@sha256:([0-9a-f]{12})[0-9a-f]*/, ' ($1)');

/** Another version by hand. A new main version is a decision of its own. */
function Version({ at, run, go, onClose }: { at: { of: Newer; version: string }; run: ReturnType<typeof useRun<Input, Updated[]>>; go: (i: Input) => void; onClose: () => void }) {
  const t = useT('ctr');
  const [version, setVersion] = useState(at.version);
  const [large, setLarge] = useState(false);
  const [lose, setLose] = useState(false);
  const f = run.fault;
  return (
    <Dialog open onClose={onClose} title={t('updates.versionOf', { name: at.of.name })} description={t('updates.versionBody')}>
      <Form submit={t('updates.askVerb', { count: 1, name: at.of.name })} busy={run.busy} fault={f?.code === 'CTR-UPDATE-LARGE' || f?.code === 'CTR-10-E2' ? null : f} onCancel={onClose} onSubmit={() => go({ targets: [ref(at.of)], to: version.trim(), ...(large && { large }), ...(lose && { lose }) })}>
        <Field label={t('col.image')} required><TextInput mono autoFocus value={version} onChange={setVersion} /></Field>
        {(f?.code === 'CTR-UPDATE-LARGE' || large) && <Notice tone="warning" title={t('updates.largeTitle')}><p>{t('updates.largeBody')}</p><Checkbox checked={large} onChange={setLarge} label={t('updates.largeYes')} /></Notice>}
        {(f?.code === 'CTR-10-E2' || lose) && <Notice tone="warning" title={f?.message}><Checkbox checked={lose} onChange={setLose} label={t('create.lose')} /></Notice>}
        {run.job && <JobProgress job={run.job} />}
      </Form>
    </Dialog>
  );
}

function Rule({ of, onClose }: { of: Newer; onClose: () => void }) {
  const t = useT('ctr');
  const [rule, setRule] = useState<Follow>(of.follow);
  const act = useAction<object, Follow>('images.follow', { faults: 'inline', invalidate: 'images.newer', done: () => t('updates.saved'), onDone: onClose });
  const hour = (v: number | null, most: number) => (v === null || v < 0 || v > most || !Number.isInteger(v) ? t('updates.hourWrong') : rule.from === rule.to ? t('updates.hourSame') : null);
  return (
    <Dialog open onClose={onClose} title={t('updates.ruleOf', { name: of.name })} description={t('updates.ruleBody')}>
      <Form submit={t('health.save')} busy={act.busy} fault={act.fault} onCancel={onClose} onSubmit={() => void act.run({ ...ref(of), ...rule })}>
        <Choice label={t('updates.follow')} value={rule.follow} onChange={(follow) => setRule({ ...rule, follow })} options={(['fixes', 'small', 'exact'] as const).map((v) => ({ value: v, label: t(`updates.follows.${v}`), hint: t(`updates.followsHint.${v}`) }))} />
        <Choice label={t('updates.how')} value={rule.how} onChange={(how) => setRule({ ...rule, how })} options={[{ value: 'tell', label: t('updates.tell') }, { value: 'window', label: t('updates.window'), hint: t(of.stack ? 'updates.windowStack' : of.checked ? 'updates.windowHint' : 'updates.windowNoCheck') }]} />
        {rule.how === 'window' && <div className="grid grid-cols-2 gap-4"><Field label={t('updates.from')} check={() => hour(rule.from, 23)}><NumberInput value={rule.from} min={0} max={23} onChange={(v) => setRule({ ...rule, from: v ?? -1 })} /></Field><Field label={t('updates.to')} check={() => hour(rule.to, 24)}><NumberInput value={rule.to} min={0} max={24} onChange={(v) => setRule({ ...rule, to: v ?? -1 })} /></Field></div>}
      </Form>
    </Dialog>
  );
}

function Back({ of, onClose }: { of: Update; onClose: () => void }) {
  const t = useT('ctr');
  const [data, setData] = useState(false);
  const { setParams } = useWindow();
  const run = useRun<object, Updated[]>('images.update.back', onClose, () => ({ title: t('updates.backTitle', { name: of.name }), body: t(data ? 'updates.backData' : 'updates.backBody'), verb: t('updates.backDo'), keep: t('guard.leave') }));
  const copies = Object.entries(of.copies);
  return (
    <Dialog open onClose={onClose} title={t('updates.backTitle', { name: of.name })} description={t('updates.backBody')}>
      <Form danger={data} submit={t('updates.backDo')} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => void run.go({ engine: of.engine, id: of.container, name: of.name, update: of.id, ...(data && { data }) })}>
        <p><Code>{short(of.after)}</Code> → <Code>{short(of.before)}</Code></p>
        {copies.length > 0 && <Checkbox checked={data} onChange={setData} label={t('updates.withData', { names: copies.map(([v]) => v).join(', ') })} hint={t('updates.withDataHint')} />}
        {copies.length > 0 && <div><Button small onClick={() => setParams({ section: 'volumes', page: undefined })}>{t('updates.seeCopies')}</Button></div>}
        {run.job && <JobProgress job={run.job} />}
      </Form>
    </Dialog>
  );
}
