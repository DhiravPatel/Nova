import { Cable, LogOut, Network, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Card, Checkbox, Code, Combobox, Dialog, Field, Form, IconButton, LinkButton, List, Menu, Notice, NumberInput, Page, SearchInput, State, TextInput, Toolbar, View } from '@/ui';
import { GuardReason } from '../Create.tsx';
import { EngineChoice, NoEngine, ProjectField, useEngine } from '../frame.tsx';
import { ref, type Row } from '../types.ts';
import type { Member, Net, Tested } from './types.ts';

/** Networks as a map: containers in the same box reach each other, all others do not. */
export default function NetworksPage() {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const e = useEngine();
  const [search, setSearch] = useState('');
  const [making, setMaking] = useState(false);
  const [testing, setTesting] = useState<{ from?: string; to?: string } | null>(null);
  const [joining, setJoining] = useState<Net | null>(null);
  const may = useCan('networks.manage');
  const engine = e.engine?.kind ?? '';
  const state = useWish<{ networks: Net[] }>('networks.list', { engine }, { on: ['network.*', 'container.*', 'engine.*'], enabled: !!engine });
  const why = !may ? t('no.right') : !e.full ? t('no.view') : undefined;
  const drop = useAction<{ engine: string; id: string; name: string }, object>('networks.remove', { invalidate: 'networks.list', done: (_, i) => t('nets.removed', { name: i.name }), ask: (i) => ({ title: t('nets.removeTitle', { name: i.name }), body: t('nets.removeBody'), verb: t('nets.removeVerb'), keep: t('nets.keep') }) });
  const leave = useAction<{ engine: string; id: string; name: string; container: object }, object>('networks.leave', { invalidate: 'networks.list', done: () => t('nets.left'), ask: (i) => ({ title: t('nets.leaveTitle', { name: (i.container as Member).name, net: i.name }), body: t('nets.leaveBody'), verb: t('nets.leaveVerb'), keep: t('nets.leaveKeep') }) });
  if (e.look.data && !e.engine) return <NoEngine />;
  return (
    <Page toolbar={(
      <Toolbar label={t('bar')}><EngineChoice of={e} /><SearchInput value={search} onChange={setSearch} label={t('nets.search')} /><Toolbar.Space />
        <Button icon={Cable} disabledReason={why} onClick={() => setTesting({})}>{t('nets.test')}</Button><Button variant="primary" icon={Plus} disabledReason={why} onClick={() => setMaking(true)}>{t('nets.new')}</Button>
      </Toolbar>
    )}>
      <View state={state} isEmpty={(d) => !d.networks.length} empty={{ icon: Network, title: t('nets.none'), body: t('nets.noneBody') }} search={search && state.data && !found(state.data.networks, search).length ? { text: search, clear: () => setSearch('') } : undefined}>
        {(d) => (
          <div className="p-(--pad)">
            <p className="mb-4 max-w-prose text-soft">{t('nets.body')}</p>
            <ul aria-label={t('section.networks')} className="grid gap-4 @2xl:grid-cols-2 @5xl:grid-cols-3">
              {found(d.networks, search).map((n) => (
                <li key={n.id} className="min-w-0">
                  <Card title={n.name} icon={Network} actions={(
                    <Menu align="end" trigger={<Button small aria-label={t('actionsFor', { name: n.name })}>{t('actions')}</Button>} items={[
                      { label: t('nets.join'), icon: Plus, run: () => setJoining(n), disabledReason: why ?? (n.server ? t('nets.ofServer') : n.release ? t('nets.ofRelease') : undefined) },
                      'divider', { label: t('nets.remove'), icon: Trash2, danger: true, run: () => void drop.run({ engine, id: n.id, name: n.name }), disabledReason: why ?? (n.common || n.server ? t('nets.ofEngine') : n.release ? t('nets.ofRelease') : n.members.length ? t('nets.inUse', { count: n.members.length }) : undefined) },
                    ]} />
                  )}>
                    <p className="flex flex-wrap gap-1.5">{n.common && <Badge>{t('nets.common')}</Badge>}{n.server && <Badge tone="warning">{t('nets.server')}</Badge>}{n.internal && <Badge tone="info">{t('nets.internal')}</Badge>}{n.release && <Badge>{t('images.release')}</Badge>}{n.ranges.map((r) => <Code key={r}>{r}</Code>)}</p>
                    {n.common && <p className="text-small text-soft">{t('nets.commonBody')}</p>}
                    {n.members.length ? (
                      <List label={t('nets.members', { name: n.name })} items={n.members} itemKey={(m) => m.id} render={(m) => (
                        <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                          <div className="min-w-0 flex-1"><LinkButton onClick={() => setParams({ container: m.id, tab: 'overview' })}>{m.name}</LinkButton>{!m.running && <span className="text-small text-soft"> {t('nets.off')}</span>}
                            <p className="text-small text-soft [overflow-wrap:anywhere]">{[m.address, m.aliases.length ? t('nets.foundAs', { names: m.aliases.join(', ') }) : '', m.ports.length ? t('nets.ports', { ports: m.ports.join(', '), count: m.ports.length }) : ''].filter(Boolean).join(' · ')}</p></div>
                          {!why && m.running && n.members.length > 1 && <IconButton icon={Cable} label={t('nets.testTo', { name: m.name })} onClick={() => setTesting({ to: m.id })} />}
                          {!why && !n.server && !n.release && <IconButton icon={LogOut} label={t('nets.leaveTitle', { name: m.name, net: n.name })} onClick={() => void leave.run({ engine, id: n.id, name: n.name, container: ref(m) })} />}
                        </div>
                      )} />
                    ) : <p className="text-small text-soft">{t('nets.nobody')}</p>}
                  </Card>
                </li>
              ))}
            </ul>
          </div>
        )}
      </View>
      {making && <New engine={engine} onClose={() => setMaking(false)} />}
      {joining && <Join engine={engine} net={joining} rows={e.rows.filter((r) => r.engine === engine)} onClose={() => setJoining(null)} />}
      {testing && <Test first={testing} nets={state.data?.networks ?? []} rows={e.rows.filter((r) => r.engine === engine && r.status === 'running')} onClose={() => setTesting(null)} />}
    </Page>
  );
}
const found = (l: Net[], text: string) => l.filter((n) => [n.name, ...n.ranges, ...n.members.flatMap((m) => [m.name, m.address ?? '', ...m.aliases])].some((x) => x.toLowerCase().includes(text.trim().toLowerCase())));

function New({ engine, onClose }: { engine: string; onClose: () => void }) {
  const t = useT('ctr');
  const [name, setName] = useState('');
  const [range, setRange] = useState('');
  const [internal, setInternal] = useState(false);
  const [project, setProject] = useState('');
  const act = useAction<object, object>('networks.create', { faults: 'inline', invalidate: 'networks.list', done: () => t('nets.made', { name }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('nets.new')} description={t('nets.newBody')}>
      <Form submit={t('nets.make')} busy={act.busy} fault={act.fault} onCancel={onClose} onSubmit={() => void act.run({ engine, name, ...(range.trim() && { range: range.trim() }), ...(internal && { internal }), ...(project && { project }) })}>
        <Field label={t('col.name')} required hint={t('nets.nameHint')} check={() => (name && !/^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,127}$/.test(name) ? t('volumes.nameWrong') : null)}><TextInput mono autoFocus value={name} onChange={setName} /></Field>
        <Field label={t('nets.range')} hint={t('nets.rangeHint')}><TextInput mono value={range} onChange={setRange} /></Field>
        <Checkbox checked={internal} onChange={setInternal} label={t('nets.internal')} hint={t('nets.internalHint')} />
        <ProjectField value={project} onChange={setProject} hint={t('volumes.projectHint')} />
      </Form>
    </Dialog>
  );
}

function Join({ engine, net, rows, onClose }: { engine: string; net: Net; rows: Row[]; onClose: () => void }) {
  const t = useT('ctr');
  const [id, setId] = useState('');
  const [alias, setAlias] = useState('');
  const free = rows.filter((r) => !r.release && !net.members.some((m) => m.id === r.id));
  const row = free.find((r) => r.id === id);
  const act = useAction<object, object>('networks.join', { faults: 'inline', invalidate: 'networks.list', done: () => t('nets.joined', { name: row?.name ?? '', net: net.name }), onDone: onClose, ask: () => ({ title: t('nets.join'), body: t('nets.joinBody'), verb: t('nets.joinDo'), keep: t('guard.leave') }) });
  const input = { engine, id: net.id, name: net.name, container: row && ref(row), ...(alias.trim() && { aliases: alias.split(',').map((a) => a.trim()).filter(Boolean) }) };
  const asks = act.fault?.code === 'CTR-GUARD-ASKS';
  return (
    <>
      <Dialog open onClose={onClose} title={t('nets.joinTo', { name: net.name })} description={t('nets.joinBody')}>
        <Form submit={t('nets.joinDo')} busy={act.busy} fault={asks ? null : act.fault} onCancel={onClose} onSubmit={() => void act.run(input)}>
          <Field label={t('nets.container')} required><Combobox strict autoFocus value={id} onChange={setId} options={free.map((r) => ({ value: r.id, label: r.name }))} /></Field>
          {!net.common && <Field label={t('nets.aliases')} hint={t('nets.aliasesHint')}><TextInput mono value={alias} onChange={setAlias} /></Field>}
        </Form>
      </Dialog>
      {asks && <GuardReason fault={act.fault!} name={row?.name ?? ''} verb={t('nets.joinDo')} onClose={act.clear} go={(reason) => void act.run({ ...input, reason })} />}
    </>
  );
}

/** Tries a connection from inside one container to another, and says which step fails. */
function Test({ first, nets, rows, onClose }: { first: { from?: string; to?: string }; nets: Net[]; rows: Row[]; onClose: () => void }) {
  const t = useT('ctr');
  const ports = (id: string) => [...new Set(nets.flatMap((n) => n.members.filter((m) => m.id === id).flatMap((m) => m.ports)))];
  const [from, setFrom] = useState(first.from ?? '');
  const [to, setTo] = useState(first.to ?? '');
  const [port, setPort] = useState<number | null>(ports(first.to ?? '')[0] ?? null);
  const [host, setHost] = useState('');
  const [out, setOut] = useState<Tested | null>(null);
  const act = useAction<object, Tested>('networks.test', { faults: 'inline', onDone: setOut });
  const a = rows.find((r) => r.id === from);
  const b = rows.find((r) => r.id === to);
  const bad = out?.steps.find((s) => !s.good);
  const options = rows.map((r) => ({ value: r.id, label: r.name }));
  return (
    <Dialog open onClose={onClose} title={t('nets.test')} description={t('nets.testBody')}>
      <Form submit={t('nets.testDo')} busy={act.busy} fault={act.fault} onCancel={onClose} cancel={t('guard.close')} onSubmit={() => { setOut(null); void act.run({ from: ref(a!), to: ref(b!), port, ...(host.trim() && { host: host.trim() }) }); }}>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t('nets.from')} required><Combobox strict autoFocus value={from} onChange={setFrom} options={options.filter((o) => o.value !== to)} /></Field>
          <Field label={t('nets.to')} required><Combobox strict value={to} onChange={(v) => { setTo(v); const p = ports(v)[0]; if (p) setPort(p); }} options={options.filter((o) => o.value !== from)} /></Field>
          <Field label={t('nets.port')} required hint={t('nets.portHint')} check={() => (port !== null && (port < 1 || port > 65535 || !Number.isInteger(port)) ? t('form.portWrong') : null)}><NumberInput value={port} min={1} max={65535} onChange={setPort} /></Field>
          <Field label={t('nets.host')} hint={t('nets.hostHint')}><TextInput mono value={host} onChange={setHost} /></Field>
        </div>
        <div aria-live="polite" className="flex flex-col gap-3">
          {out && <Notice tone={bad ? 'warning' : 'success'} title={bad ? t(`nets.why.${bad.why as 'refused'}`) : t('nets.works', { from: a?.name ?? '', to: b?.name ?? '' })}>{bad && (out.noNames ? t('nets.noNames') : !out.common.length ? t('nets.noCommon') : t(`nets.do.${bad.why as 'refused'}`))}</Notice>}
          {out && <List label={t('nets.steps')} items={out.steps} itemKey={(s) => `${s.step} ${s.detail}`} render={(s) => <div className="flex flex-wrap items-center gap-2"><State tone={s.good ? 'success' : 'danger'}>{t(`nets.step.${s.step}`)}</State>{s.detail && <Code>{s.detail}</Code>}</div>} />}
        </div>
      </Form>
    </Dialog>
  );
}
