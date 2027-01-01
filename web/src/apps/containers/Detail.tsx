import { ArrowLeft, Ellipsis, Eye } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, openObject, canOpenObject, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Code, CodeBlock, Dialog, Disclosure, Empty, Form, IconButton, KeyValue, List, LogView, Menu, Notice, Page, Section, Segmented, Select, Table, Tabs, Time, Toolbar, View, type ViewState } from '@/ui';
import { Reason } from './Act.tsx';
import { WayBack } from './Change.tsx';
import { Health } from './Health.tsx';
import { Limits } from './Limits.tsx';
import { Shell } from './Shell.tsx';
import type { Picture } from './App.tsx';
import { Findings, memory, portText, running, StateOf, useMenu } from './parts.tsx';
import { ref, type Changes, type Details, type Moment, type Ref, type Row } from './types.ts';

/** One container, sorted by questions: what runs, how is it reached, where are its data, what may it do, what happened. */
export function Detail({ id, state, back }: { id: string; state: ViewState<Picture>; back: () => void }) {
  const t = useT('ctr');
  const { params, setParams, setTitle } = useWindow();
  const live = state.data?.rows.find((r) => r.id === id);
  // A container that was removed is still asked for, so that its successor can be named.
  const [last, setLast] = useState<Row>();
  if (live && live !== last) setLast(live);
  const row = live ?? last;
  const engine = state.data?.engines.find((e) => e.kind === (row?.engine ?? ''));
  const logs = useCan('containers.logs');
  const exec = useCan('containers.exec');
  const update = useCan('containers.update');
  const create = useCan('containers.create');
  const name = row?.name ?? '';
  useEffect(() => {
    setTitle(name);
    return () => setTitle('');
  }, [name, setTitle]);
  const which: Ref = row ? ref(row) : { engine: state.data?.engines[0]?.kind ?? 'docker', id, name: '' };
  const details = useWish<Details>('containers.inspect', { ...which, view: params.raw ? 'raw' : 'explained' }, { enabled: !!state.data, keep: true });
  const { retry } = details;
  const mark = live ? `${live.state} ${live.status} ${live.startedAt} ${live.name} ${live.mark} ${live.allowed}` : 'gone';
  const [seen, setSeen] = useState(mark);
  useEffect(() => {
    if (seen === mark) return;
    setSeen(mark);
    retry();
  }, [mark, seen, retry]);
  const menu = useMenu((r, tab) => setParams({ container: r.id, tab }), () => engine?.use === 'view');
  const tabs = [{ id: 'overview', label: t('tab.overview') }, ...(logs ? [{ id: 'logs', label: t('tab.logs') }] : []), ...(exec && !row?.kept ? [{ id: 'shell', label: t('tab.shell') }] : []), ...(live && !live.kept ? [{ id: 'limits', label: t('tab.limits') }, { id: 'health', label: t('tab.health') }] : []), { id: 'settings', label: t('tab.settings') }, { id: 'rights', label: t('tab.rights') }, { id: 'history', label: t('tab.history') }];
  const tab = tabs.some((x) => x.id === params.tab) ? String(params.tab) : 'overview';
  const successor = details.fault?.data?.['successor'] as Ref | undefined;
  const acts = row && live ? [...menu.verbs([row]), ...menu.more(row)] : [];
  const locked = live ? menu.locked([live]) : undefined;
  return (
    <Page toolbar={(
      <Toolbar label={t('bar')}>
        <IconButton icon={ArrowLeft} label={t('back')} onClick={back} />
        <h2 className="min-w-0 truncate font-semibold">{name}</h2>
        {live && <StateOf state={live.state} reason={live.reason} code={live.exitCode} crashes={live.crashes} />}
        <Toolbar.Space />
        {acts.length > 0 && <Menu label={t('actionsFor', { name })} trigger={<Button icon={Ellipsis}>{t('actions')}</Button>} items={acts} align="end" />}
      </Toolbar>
    )}>
      <Tabs label={name || t('app.title')} tabs={tabs} value={tab} onChange={(v) => setParams({ tab: v, from: undefined })}>
        {tab === 'logs' && row ? <Logs row={row} live={!!live} /> : tab === 'history' ? <History which={which} /> : tab === 'shell' && row ? <Shell key={row.id} row={row} live={!!live} />
          : tab === 'limits' && live ? <Limits row={live} may={update ? locked : t('no.right')} /> : tab === 'health' && live ? <Health row={live} may={update ? locked : t('no.right')} /> : (
          <>
          {/* Outside of the view: the container can go before the job has told who took its place. */}
          {tab === 'overview' && row && <WayBack which={which} may={create && !locked} />}
          <View state={successor ? { data: undefined, fault: null, loading: false } : details} skeleton="text">
            {(d) => (
              <div className="p-(--pad)">
                {tab === 'overview' && <Facts d={d} live={live} use={state.data?.use[id]?.memory} />}
                {tab === 'settings' && <Settings d={d} />}
                {tab === 'rights' && <Rights d={d} />}
              </div>
            )}
          </View>
          </>
        )}
        {successor && tab !== 'logs' && tab !== 'history' && <Empty title={details.fault!.message} body={details.fault!.next} action={{ label: t('successor', { name: successor.name }), run: () => setParams({ container: successor.id }) }} />}
      </Tabs>
    </Page>
  );
}

function Facts({ d, live, use }: { d: Details; live?: Row; use?: number }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const r = live ?? d;
  const project = { kind: 'project', id: d.project ?? '', name: d.project ?? '' };
  const app = d.release && { kind: 'app', id: d.release.app, name: d.application ?? '' };
  return (
    <>
      {app && <div className="mb-4"><Notice title={d.application ? t('release.title', { app: d.application }) : t('release.other')} action={d.application && canOpenObject(app) ? { label: t('release.open'), run: () => openObject(app) } : undefined}>{t('release.body')}</Notice></div>}
      {r.state === 'running' && !d.release && <div className="mb-4"><Notice title={t('noCheck')} action={{ label: t('noCheckDo'), run: () => setParams({ tab: 'health' }) }}>{t('noCheckBody')}</Notice></div>}
      {r.reason === 'forced' && <div className="mb-4"><Notice tone="warning" title={t('forced', { seconds: d.stopTimeoutSec })}>{t('forcedBody')}</Notice></div>}
      {r.error && <div className="mb-4"><Notice tone="danger" title={t('engineSays')}>{r.error}</Notice></div>}
      <Section title={t('q.what')}>
        <KeyValue items={[
          { label: t('col.image'), value: <Code>{d.image}</Code>, copy: d.image }, { label: t('command'), value: <Code>{d.command.join(' ')}</Code> },
          ...(d.project ? [{ label: t('project'), value: canOpenObject(project) ? <Button small variant="quiet" onClick={() => openObject(project)}>{d.project}</Button> : d.project }] : []),
          ...(d.tool ? [{ label: t('managedBy'), value: d.tool }] : []), ...(d.dependsOn?.length ? [{ label: t('needs'), value: d.dependsOn.join(', ') }] : []), ...(d.dependents.length ? [{ label: t('neededBy'), value: d.dependents.join(', ') }] : []),
          { label: t('user'), value: d.user || t('rootUser') }, { label: t('restartRule'), value: t(`restart.${(d.restart || 'no') as 'no'}`) }, { label: t('created'), value: <Time at={d.createdAt} as="dateTime" /> },
          ...(running(r) ? [{ label: t('started'), value: <Time at={r.startedAt} /> }] : []), ...(r.restarts ? [{ label: t('restarts'), value: format.number(r.restarts) }] : []),
        ]} />
      </Section>
      <Section title={t('q.reach')}>
        {d.ports.length ? <KeyValue items={d.ports.map((p) => ({ label: `${p.inside}/${p.protocol}`, value: p.port ? <span><Code>{portText(p)}</Code> {['0.0.0.0', '::', ''].includes(p.address ?? '') && t('everywhere')}</span> : t('insideOnly') }))} /> : <p className="text-soft">{t('noPorts')}</p>}
        <div className="mt-3"><KeyValue items={d.networks.map((n) => ({ label: t('network', { name: n.name }), value: [n.address, n.address6].filter(Boolean).join(', ') || '–' }))} /></div>
      </Section>
      <Section title={t('q.data')}>
        {d.mounts.length ? <KeyValue items={d.mounts.map((m) => ({ label: m.target, value: <span className="flex flex-wrap items-center gap-2"><Code>{m.name || m.source || m.kind}</Code>{m.readOnly && <Badge>{t('readOnly')}</Badge>}{m.kind === 'bind' && <Badge tone="warning">{t('hostFolder')}</Badge>}</span> }))} /> : <p className="text-soft">{t('noData')}</p>}
        <div className="mt-2"><Disclosure title={t('changed.title')}><ChangedFiles which={ref(d)} /></Disclosure></div>
      </Section>
      <Section title={t('q.limits')}>
        <KeyValue items={[{ label: t('col.memory'), value: memory(d, use) || (d.memoryLimit ? format.bytes(d.memoryLimit, { binary: true }) : t('noLimit')) }, { label: t('col.cpu'), value: d.cpus ? t('cpus', { count: d.cpus }) : t('noLimit') }, { label: t('logs.kind'), value: d.logLimited ? d.logDriver : t('logs.noLimit', { kind: d.logDriver }) }]} />
      </Section>
      {(d.check || !!d.probes?.length) && (
        <Section title={t('q.health')}>
          {d.check && <p className="mb-2">{t('checkCommand')} <Code>{d.check.filter((x) => !['CMD', 'CMD-SHELL'].includes(x)).join(' ')}</Code></p>}
          <List label={t('q.health')} items={[...(d.probes ?? [])].reverse()} itemKey={(p) => p.at} render={(p) => <div><span className="flex gap-2"><Time at={p.at} /><Badge tone={p.code ? 'danger' : 'success'}>{t(p.code ? 'probe.bad' : 'probe.good')}</Badge></span>{p.output && <pre className="mt-1 text-small whitespace-pre-wrap text-soft [overflow-wrap:anywhere]">{p.output}</pre>}</div>} />
        </Section>
      )}
    </>
  );
}

function ChangedFiles({ which }: { which: Ref }) {
  const t = useT('ctr');
  const state = useWish<Changes>('containers.changes', which);
  return (
    <View state={state} skeleton="text" isEmpty={(c) => !c.files.length} empty={{ title: t('changed.none') }} tooMuch={state.data && state.data.total > state.data.files.length ? { shown: state.data.files.length, total: state.data.total, hint: '' } : null}>
      {(c) => <List label={t('changed.title')} items={c.files} itemKey={(f) => f.path} render={(f) => <span className="flex gap-2"><Badge>{t(`changed.${f.kind}`)}</Badge><Code>{f.path}</Code></span>} />}
    </View>
  );
}

function Settings({ d }: { d: Details }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const reveal = useCan('secrets.reveal');
  const raw = !!params.raw;
  return (
    <>
      <div className="mb-4"><Segmented label={t('view.label')} value={raw ? 'raw' : 'explained'} onChange={(v) => setParams({ raw: v === 'raw' || undefined })} options={[{ value: 'explained', label: t('view.explained') }, { value: 'raw', label: t('view.raw') }]} /></div>
      {raw ? <CodeBlock text={d.raw ? JSON.stringify(d.raw, null, 2) : ''} label={t('view.raw')} maxHeight="none" /> : (
        <>
          <Section title={t('variables')} description={d.variables.some((v) => v.secret) ? t('variablesHidden') : undefined}>
            {d.variables.length ? <KeyValue items={d.variables.map((v) => ({ label: v.name, value: v.secret ? <Secret which={ref(d)} name={v.name} may={reveal} /> : <Code>{v.value || '–'}</Code> }))} /> : <p className="text-soft">{t('noVariables')}</p>}
          </Section>
          <Section title={t('labels')}><KeyValue items={Object.entries(d.labels).sort(([a], [b]) => a.localeCompare(b)).map(([k, v]) => ({ label: k, value: <Code>{v || '–'}</Code> }))} /></Section>
        </>
      )}
    </>
  );
}

/** A covered value. Showing it needs a right and a fresh identity check, and is recorded. */
function Secret({ which, name, may }: { which: Ref; name: string; may: boolean }) {
  const t = useT('ctr');
  const show = useAction<Ref & { variable: string }, { value: string }>('containers.reveal');
  const [value, setValue] = useState<string | null>(null);
  useEffect(() => {
    if (value === null) return;
    const x = setTimeout(() => setValue(null), 30_000);
    return () => clearTimeout(x);
  }, [value]);
  if (value !== null) return <Code>{value}</Code>;
  return (
    <span className="flex items-center gap-2"><span className="text-soft">{t('hidden')}</span>
      {may && <Button small variant="quiet" icon={Eye} busy={show.busy} aria-label={t('revealName', { name })} onClick={async () => setValue((await show.run({ ...which, variable: name }))?.value ?? null)}>{t('reveal')}</Button>}
    </span>
  );
}

function Rights({ d }: { d: Details }) {
  const t = useT('ctr');
  const manage = useCan('engine.manage');
  const [ask, setAsk] = useState(false);
  const refused = d.findings.some((f) => f.others === 'refused');
  return (
    <>
      <div className="mb-4">
        {d.exception ? <Notice title={t('rights.allowed', { name: d.exception.by })}>{d.exception.reason} <Time at={d.exception.at} as="dateTime" /></Notice>
          : refused ? <Notice tone="warning" title={t(d.findings.some((f) => f.critical) ? 'rights.fullTitle' : 'rights.moreTitle')} action={manage ? { label: t('rights.allow'), run: () => setAsk(true) } : undefined}>{t('rights.runs')}</Notice>
            : <Notice tone="success" title={t('rights.good')} />}
      </div>
      {d.findings.length > 0 && <Findings list={d.findings} />}
      {ask && <Allow d={d} onClose={() => setAsk(false)} />}
    </>
  );
}

function Allow({ d, onClose }: { d: Details; onClose: () => void }) {
  const t = useT('ctr');
  const [reason, setReason] = useState('');
  const allow = useAction<Ref & { reason: string; mark: string }>('containers.guard.allow', { faults: 'inline', invalidate: ['containers.inspect', 'containers.guard'], done: () => t('rights.done', { name: d.name }), onDone: onClose, ask: () => ({ title: t('rights.askTitle', { name: d.name }), body: t('rights.askBody'), verb: t('rights.askVerb', { name: d.name }), keep: t('guard.leave') }) });
  return (
    <Dialog open onClose={onClose} title={t('rights.askTitle', { name: d.name })} description={t('rights.askBody')}>
      <Form submit={t('rights.allow')} busy={allow.busy} fault={allow.fault} cancel={t('guard.leave')} onCancel={onClose} onSubmit={() => void allow.run({ ...ref(d), reason: reason.trim(), mark: d.mark })}><Reason value={reason} onChange={setReason} /></Form>
    </Dialog>
  );
}

function History({ which }: { which: Ref }) {
  const t = useT('ctr');
  const state = useWish<Moment[]>('containers.history', which, { on: ['container.*'] });
  return (
    <View state={state} isEmpty={(l) => !l.length} empty={{ title: t('history.none'), body: t('history.noneBody') }}>
      {(l) => <Table label={t('tab.history')} rows={l} rowKey={(m) => `${m.at} ${m.state}`} columns={[
        { id: 'state', header: t('col.state'), value: (m) => t(`state.${m.state}`), cell: (m) => <StateOf state={m.state} reason={m.reason} code={m.exitCode} /> },
        { id: 'at', header: t('col.at'), value: (m) => m.at, cell: (m) => <Time at={m.at} as="dateTime" />, width: 180 }, { id: 'by', header: t('col.by'), value: (m) => m.by, width: 160 },
      ]} fileName="history" />}
    </View>
  );
}

type From = 'lines' | 'start' | '3600' | '86400';
function Logs({ row, live }: { row: Row; live: boolean }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const [show, setShow] = useState<'all' | 'output' | 'errors'>('all');
  const [stack, setStack] = useState(false);
  const from = (['lines', 'start', '3600', '86400'].includes(String(params.from)) ? params.from : 'lines') as From;
  // The time is fixed when it is chosen, not on every drawing.
  const [since, setSince] = useState(() => ({ from, at: new Date(Date.now() - (Number(from) || 0) * 1000).toISOString() }));
  if (since.from !== from) setSince({ from, at: new Date(Date.now() - (Number(from) || 0) * 1000).toISOString() });
  const rows = useStack(row, stack);
  if (!live) return <Empty title={t('logs.gone')} body={t('logs.goneBody')} />;
  const input = { targets: rows.map(ref), show, ...(Number(from) ? { from: 'time', since: since.at } : { from }) };
  return (
    <LogView label={t('logs.of', { name: row.name })} stream="containers.logs" input={input} fileName={row.name} again={row.startedAt} ended={t('logs.ended')} empty={{ title: t('logs.none'), body: t('logs.noneBody') }}>
      <Segmented label={t('logs.from')} value={from} onChange={(v) => setParams({ from: v === 'lines' ? undefined : v })} options={[{ value: 'start', label: t('logs.start') }, { value: 'lines', label: t('logs.lines') }, { value: '3600', label: t('logs.hour') }, { value: '86400', label: t('logs.day') }]} />
      <Select small label={t('logs.show')} value={show} onChange={setShow} options={(['all', 'output', 'errors'] as const).map((v) => ({ value: v, label: t(`logs.${v}`) }))} />
      {row.project && <Button small aria-pressed={stack} variant={stack ? 'primary' : undefined} onClick={() => setStack(!stack)}>{t('logs.stack')}</Button>}
      {!row.logLimited && <Badge tone="warning">{t('logs.unlimited')}</Badge>}
    </LogView>
  );
}

/** The containers of the same project, for one merged view. */
function useStack(row: Row, on: boolean): Row[] {
  const all = useWish<{ rows: Row[] }>('containers.list', {}, { enabled: on, keep: true });
  const mates = (all.data?.rows ?? []).filter((r) => r.project === row.project && r.engine === row.engine && r.id !== row.id).slice(0, 19);
  return on ? [row, ...mates] : [row];
}

