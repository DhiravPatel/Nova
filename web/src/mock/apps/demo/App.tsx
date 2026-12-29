import { Pause, Play, RotateCw, Square, Trash2, Zap } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { format, NovaFault, useAction, useShortcut, useStream, useUnsaved, useDraft, useWindow, useWish, notify } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Combobox, Field, Form, Graph, JobProgress, KeyValue, Meter, NumberInput, Page, PasswordInput, SearchInput, Section, Segmented, Select, Skeleton, Sparkline, Split, State, Switch, Table, Tabs, TextArea, TextInput, Time, Toolbar, Tree, View, type Column, type Point, type TreeNode, type ViewProps } from '@/ui';
import { useJob } from '@/sdk';

interface Service {
  id: string;
  name: string;
  state: 'running' | 'stopped' | 'failed';
  memory: number;
  since: string;
  path: string;
}
const tones = { running: 'success', stopped: 'off', failed: 'danger' } as const;

export default function Demo() {
  const t = useT('dem');
  const { params, setParams, setTitle } = useWindow();
  const tab = String(params['tab'] ?? 'services');
  useEffect(() => setTitle(t(`tab.${tab}`)), [setTitle, t, tab]);
  return (
    <Tabs label={t('tabs')} value={tab} onChange={(v) => setParams({ tab: v })} tabs={['services', 'live', 'forms', 'states'].map((id) => ({ id, label: t(`tab.${id}`) }))}>
      {tab === 'services' ? <Services /> : tab === 'live' ? <Live /> : tab === 'forms' ? <Forms /> : <States />}
    </Tabs>
  );
}

function Services() {
  const t = useT('dem');
  const { params, setParams } = useWindow();
  const search = String(params['search'] ?? '');
  const chosen = typeof params['service'] === 'string' ? params['service'] : null;
  const list = useWish<Service[]>('demo.services', { search }, { on: 'service.*', keep: true });
  const box = useRef<HTMLInputElement>(null);
  useShortcut('mod+f', t('search'), () => box.current?.focus());
  const restart = useAction<{ id: string; name: string }>('demo.restart', {
    ask: (i) => ({ title: t('restartAsk', i), body: t('restartBody'), verb: t('restartVerb', i), keep: t('restartKeep') }),
    done: (_, i) => t('restarted', i),
  });
  const stop = useAction<{ id: string; name: string }>('demo.stop', { done: (_, i) => t('stopped', i), undo: (_, i) => ({ action: 'demo.start', input: i }) });
  const remove = useAction<{ id: string; name: string }>('demo.delete', {
    ask: (i) => ({ title: t('deleteAsk', i), body: t('deleteBody'), verb: t('deleteVerb', i), keep: t('deleteKeep'), losses: [{ name: t('settings', i), size: format.bytes(4200) }] }),
    done: (_, i) => t('deleted', i),
  });
  const columns: Column<Service>[] = [
    { id: 'name', header: t('name'), value: (s) => s.name },
    { id: 'state', header: t('state'), value: (s) => s.state, cell: (s) => <State tone={tones[s.state]}>{t(`states.${s.state}`)}</State>, width: 120 },
    { id: 'memory', header: t('memory'), value: (s) => s.memory, cell: (s) => format.bytes(s.memory), align: 'end', width: 100 },
    { id: 'since', header: t('since'), value: (s) => s.since, cell: (s) => <Time at={s.since} />, width: 140, hideBelow: 560 },
    { id: 'path', header: t('path'), value: (s) => s.path, mono: true, hideBelow: 760 },
  ];
  const one = list.data?.find((s) => s.id === chosen);
  return (
    <Page toolbar={<Toolbar label={t('tab.services')}><SearchInput ref={box} label={t('search')} value={search} onChange={(v) => setParams({ search: v }, { replace: true })} /></Toolbar>}>
      <View state={list} isEmpty={(l) => !l.length} empty={{ title: t('empty'), body: t('emptyBody') }} search={{ text: search, clear: () => setParams({ search: '' }) }}>
        {(l) => {
          const table = (
            <Table label={t('tab.services')} rows={l} rowKey={(s) => s.id} columns={columns} selectable summary={t('count', { count: l.length })} scope={search} onOpen={(s) => setParams({ service: s.id })}
              menu={(r) => [
                { label: t('restart'), icon: RotateCw, run: () => r.forEach((s) => void restart.run({ id: s.id, name: s.name })) },
                { label: t('stop'), icon: Square, run: () => r.forEach((s) => void stop.run({ id: s.id, name: s.name })) },
                'divider',
                { label: t('delete'), icon: Trash2, danger: true, run: () => remove.run({ id: r[0]!.id, name: r[0]!.name }) },
              ]} />
          );
          if (!one) return table;
          return (
            <Split label={t('split')} size={420} min={200} detail start={table} end={
              <div className="p-(--pad)">
                <Section title={one.name} actions={<Button onClick={() => setParams({ service: undefined })}>{t('back')}</Button>}>
                  <KeyValue items={[{ label: t('state'), value: <State tone={tones[one.state]}>{t(`states.${one.state}`)}</State> }, { label: t('memory'), value: format.bytes(one.memory) }, { label: t('path'), value: <code>{one.path}</code>, copy: one.path }]} />
                </Section>
              </div>
            } />
          );
        }}
      </View>
    </Page>
  );
}

interface Sample {
  at: number;
  cpu: number;
  rx: number;
  tx: number;
}
function Live() {
  const t = useT('dem');
  const { params, setParams } = useWindow();
  const [samples, setSamples] = useState<Sample[]>([]);
  const [job, setJob] = useState<string | null>(null);
  const [broken, setBroken] = useState(false);
  const s = useStream<Sample[]>('demo.live', {}, (m) => setSamples((l) => [...l, ...m].slice(-600)), { onGap: () => setSamples([]) });
  const start = useAction<Record<string, never>, { id: string }>('demo.job', { onDone: (j) => setJob(j.id) });
  const { run } = start;
  const wanted = params['start'] === true;
  useEffect(() => {
    if (!wanted) return;
    setParams({ start: undefined }, { replace: true });
    void run({});
  }, [wanted, run, setParams]);
  const now = useJob(job);
  if (broken) throw new Error('broken on purpose');
  const pick = (f: (x: Sample) => number): Point[] => samples.map((x) => [x.at, f(x)] as const);
  return (
    <Page toolbar={
      <Toolbar label={t('tab.live')}>
        <Button icon={s.paused ? Play : Pause} onClick={() => s.setPaused(!s.paused)}>{s.paused ? t('resume') : t('pause')}</Button>
        <Button onClick={() => void start.run({})} busy={start.busy}>{t('startJob')}</Button>
        <Toolbar.Space />
        <Button variant="quiet" icon={Zap} onClick={() => setBroken(true)}>{t('crash')}</Button>
      </Toolbar>
    } padded>
      <View state={{ data: samples.length ? samples : undefined, fault: s.fault, loading: s.status === 'opening', retry: s.retry }}>
        {() => (
          <div className="flex flex-col gap-6">
            {now && <JobProgress job={now} />}
            <Graph label={t('cpu')} value={(v) => format.percent(v)} min={0} max={1} area threshold={{ value: 0.9, label: t('limit') }} series={[{ id: 'cpu', name: t('cpu'), points: pick((x) => x.cpu) }]} />
            <Graph label={t('network')} value={(v) => format.rate(v)} series={[{ id: 'rx', name: t('received'), points: pick((x) => x.rx) }, { id: 'tx', name: t('sent'), points: pick((x) => x.tx) }]} />
            <div className="flex items-center gap-3"><Sparkline points={pick((x) => x.cpu)} max={1} />{format.percent(samples.at(-1)!.cpu)}</div>
            <Meter label={t('disk')} value={42} max={50} text={t('diskText')} />
          </div>
        )}
      </View>
    </Page>
  );
}

interface Draft {
  name: string;
  port: number | null;
  folder: string;
  kind: 'web' | 'worker';
  mode: string;
  secret: string;
  note: string;
}
const blank: Draft = { name: '', port: 8080, folder: '/srv', kind: 'web', mode: 'a', secret: '', note: '' };
function Forms() {
  const t = useT('dem');
  const d = useDraft<Draft>('demo.form', blank);
  const [tell, setTell] = useState(true);
  const [boot, setBoot] = useState(false);
  const put = (p: Partial<Draft>) => d.set((x) => ({ ...x, ...p }));
  const v = d.value;
  useUnsaved(v.name ? { name: v.name } : null);
  const create = useAction<{ name: string }>('demo.create', { faults: 'inline', done: (_, i) => t('form.created', i), onDone: d.clear });
  return (
    <div className="max-w-lg p-(--pad)">
      <Form submit={t('form.create')} busy={create.busy} fault={create.fault} onSubmit={() => create.run({ name: v.name.trim() })}>
        <Field label={t('form.name')} hint={t('form.nameHint')} required check={() => (/^[a-z0-9-]*$/.test(v.name.trim()) ? null : t('form.nameWrong'))}><TextInput value={v.name} onChange={(name) => put({ name })} /></Field>
        <Field label={t('form.port')} required><NumberInput value={v.port} onChange={(port) => put({ port })} min={1024} max={65535} /></Field>
        <Field label={t('form.region')} required><Combobox mono value={v.folder} onChange={(folder) => put({ folder })} options={['/srv', '/srv/shop', '/var/www', '/home/robin'].map((x) => ({ value: x, label: x }))} /></Field>
        <Field label={t('form.kind')} required><Choice label={t('form.kind')} value={v.kind} onChange={(kind) => put({ kind })} options={[{ value: 'web', label: t('kind.web'), hint: t('kind.webHint') }, { value: 'worker', label: t('kind.worker'), hint: t('kind.workerHint') }]} /></Field>
        <Field label={t('state')} required><Select value={v.mode} onChange={(mode) => put({ mode })} options={[{ value: 'a', label: t('states.running') }, { value: 'b', label: t('states.stopped') }]} /></Field>
        <Field label={t('form.secret')}><PasswordInput value={v.secret} onChange={(secret) => put({ secret })} autoComplete="new-password" /></Field>
        <Field label={t('form.note')}><TextArea value={v.note} onChange={(note) => put({ note })} /></Field>
        <Checkbox label={t('form.notify')} checked={tell} onChange={setTell} />
        <Switch label={t('form.start')} checked={boot} onChange={setBoot} />
      </Form>
    </div>
  );
}

const kinds = ['ok', 'empty', 'nothing', 'loading', 'partial', 'error', 'denied', 'old', 'tooMuch'] as const;
const folders: TreeNode[] = [{ id: 'srv', label: 'srv', children: [{ id: 'shop', label: 'shop', children: 'later' }, { id: 'blog', label: 'blog' }] }, { id: 'var', label: 'var', children: [{ id: 'log', label: 'log' }] }];
function States() {
  const t = useT('dem');
  const [k, setK] = useState<(typeof kinds)[number]>('ok');
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set(['srv']));
  const [node, setNode] = useState<string | null>(null);
  const state: ViewProps<string>['state'] = {
    data: ['loading', 'error', 'denied'].includes(k) ? undefined : 'x', loading: k === 'loading', old: k === 'old', updatedAt: Date.now() - 60_000,
    fault: k === 'error' ? new NovaFault({ code: 'DEM-01-E1', message: 'The list of services could not be read.', work: 'Nothing was changed.', next: 'Try again in a few seconds.', detail: 'dbus: connection refused' })
      : k === 'denied' ? new NovaFault({ code: 'NO-PERMISSION', message: 'Your role does not allow this.', data: { permission: 'services.read' } }) : null,
    retry: () => notify({ text: t('text') }),
  };
  return (
    <div className="flex h-full flex-col">
      <div className="border-b border-line p-2"><Select label={t('show')} value={k} onChange={setK} options={kinds.map((v) => ({ value: v, label: t(`demoStates.${v}`) }))} /></div>
      <div className="min-h-0 flex-1">
        <Split label={t('split')} size={180} start={<Tree label={t('tree')} nodes={folders} expanded={open} selected={node} onSelect={setNode} onExpand={(id, o) => setOpen((s) => { const n = new Set(s); if (o) n.add(id); else n.delete(id); return n; })} />} end={
          <View state={state} isEmpty={() => k === 'empty' || k === 'nothing'} empty={{ title: t('empty'), body: t('emptyBody') }} search={k === 'nothing' ? { text: 'ngnix', clear: () => setK('ok') } : undefined}
            partial={k === 'partial' ? { missing: t('missing'), retry: () => setK('ok') } : null} tooMuch={k === 'tooMuch' ? { shown: 1000, total: 48_213, hint: t('narrow') } : null} skeleton={<Skeleton shape="cards" />}>
            {() => <div className="p-(--pad)">{t('text')} <Badge tone="info">{t('demoStates.ok')}</Badge><div className="mt-4"><Segmented label={t('form.kind')} value="a" onChange={() => {}} options={[{ value: 'a', label: t('kind.web') }, { value: 'b', label: t('kind.worker') }]} /></div></div>}
          </View>
        } />
      </div>
    </div>
  );
}
