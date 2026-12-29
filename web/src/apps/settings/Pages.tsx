import { Copy as CopyIcon, ShieldCheck } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, isOver, openApp, useAction, useJob, useMe, useWish, type Job } from '@/sdk';
import { Button, Choice, Code, CodeBlock, Field, Form, JobProgress, KeyValue, Notice, Section, Segmented, Select, State, Table, TextInput, Time, View, type Column } from '@/ui';
import { Row } from './Row.tsx';
import type { Copy, Memory, Records, Report, Setting, Usage } from './types.ts';

const colours = ['graphite', 'blue', 'teal', 'green', 'amber', 'orange', 'red', 'magenta'];
const labels = { production: 'red', staging: 'amber', test: 'teal', personal: 'blue', own: 'graphite' } as const;
type Label = keyof typeof labels;
interface Mark { name: string; label: string; colour: string }

/** Name, label and colour that every window shows (DSK-11). */
export function MarkPage() {
  const t = useT('settings');
  const { server } = useMe();
  const known = Object.hasOwn(labels, server.label) && server.label !== 'own';
  const [name, setName] = useState(server.name);
  const [label, setLabel] = useState<Label>(known ? (server.label as Label) : 'own');
  const [custom, setCustom] = useState(known ? '' : server.label);
  const [colour, setColour] = useState(colours.includes(server.colour) ? server.colour : labels[label]);
  const save = useAction<Mark, { before: Mark }>('server.label.set', {
    faults: 'inline', done: (_, i) => t('mark.saved', { name: i.name }), undo: (out) => ({ action: 'server.label.set', input: out.before }),
  });
  return (
    <Section title={t('groups.mark')} description={t('mark.body')}>
      <Form submit={t('mark.save')} busy={save.busy} fault={save.fault} onSubmit={() => void save.run({ name: name.trim(), label: label === 'own' ? custom.trim() : label, colour })}>
        <Field label={t('mark.name')} hint={t('mark.nameHint')} required check={() => (name.trim().length > 40 ? t('mark.nameLong') : null)}><TextInput value={name} onChange={setName} /></Field>
        <Field label={t('mark.label')} required hint={label === 'production' ? t('mark.production') : undefined}>
          <Select value={label} onChange={(v) => { setLabel(v); setColour(labels[v]); }} options={(Object.keys(labels) as Label[]).map((v) => ({ value: v, label: v === 'own' ? t('mark.own') : t(`mark.labels.${v}`) }))} />
        </Field>
        {label === 'own' && <Field label={t('mark.custom')} required check={() => (custom.trim().length > 20 ? t('mark.customLong') : null)}><TextInput value={custom} onChange={setCustom} /></Field>}
        <Field label={t('mark.colour')} required><Select value={colour} onChange={setColour} options={colours.map((v) => ({ value: v, label: t(`mark.colours.${v}`) }))} /></Field>
      </Form>
    </Section>
  );
}

/** SET-08: the mode, and every decision it consists of. */
export function MemoryPage() {
  const t = useT('settings');
  const memory = useWish<Memory>('settings.memory.get', {}, { on: 'setting.changed', everyMs: 15_000 });
  const mode = (m: string) => t(`option.set.low-memory-mode.${m}`);
  const set = useAction<{ mode: string }, Memory>('settings.memory.set', {
    invalidate: 'settings.*', done: (_, i) => t('memory.saved', { mode: mode(i.mode) }),
    undo: () => (memory.data ? { action: 'settings.memory.set', input: { mode: memory.data.mode } } : null),
  });
  return (
    <Section title={t('groups.memory')} description={t('memory.body')}>
      <View state={memory} skeleton="text">
        {(m) => (
          <div className="flex flex-col gap-4">
            {m.short && <Notice tone="danger" title={m.short.message} action={{ label: t('memory.look'), run: () => openApp('monitor') }}>{m.short.next}</Notice>}
            {m.suggest && <Notice action={{ label: t('memory.suggestDo'), run: () => set.run({ mode: 'automatic' }) }}>{t('memory.suggest')}</Notice>}
            <div>
              <Segmented label={t('memory.mode')} value={m.mode} onChange={(v) => void set.run({ mode: v })} options={(['automatic', 'on', 'off'] as const).map((v) => ({ value: v, label: mode(v) }))} />
              <p className="mt-1 text-soft">{t('memory.automatic', { size: format.bytes(m.below, { binary: true }) })}</p>
            </div>
            <State tone={m.low ? 'info' : 'success'}>{t(m.low ? 'memory.on' : 'memory.off')}</State>
            <KeyValue items={[
              { label: t('memory.total'), value: m.total ? format.bytes(m.total, { binary: true }) : t('memory.unknown') },
              ...(m.available ? [{ label: t('memory.free'), value: format.bytes(m.available, { binary: true }) }] : []),
              { label: t('memory.own'), value: format.bytes(m.own, { binary: true }) },
            ]} />
            <div>
              <h3 className="mb-1 font-semibold">{t('memory.what')}</h3>
              <KeyValue items={m.decisions.map((d) => {
                const unit = (n: number) => t(t.has(`unit.${d.unit}`) ? `unit.${d.unit}` : 'unit.none', { count: n });
                return { label: t(`memory.decisions.${d.id}`), value: t('memory.now', { normal: unit(d.normal), low: unit(d.low) }) };
              })} />
              <p className="mt-2 text-small text-soft">{t('memory.both')}</p>
            </div>
          </div>
        )}
      </View>
    </Section>
  );
}

/** BKP-14: the copies of NOVA's own records. */
export function RecordsPage({ keep, marked }: { keep?: Setting; marked: boolean }) {
  const t = useT('settings');
  const records = useWish<Records>('records.copies', {}, { on: ['backup.*', 'job.*', 'setting.changed'] });
  const [id, setId] = useState<string>();
  const [shown, setShown] = useState<{ copy: Copy; report: Report } | null>(null);
  const job = useJob(id);
  const copy = useAction<Record<string, never>, Job>('records.copy', { onDone: (j) => setId(j.id) });
  const check = useAction<{ name: string }, Report>('records.check');
  const running = !!job && !isOver(job);
  const { retry } = records;
  const [seen, setSeen] = useState('');
  if (job && isOver(job) && seen !== job.id) {
    setSeen(job.id);
    queueMicrotask(retry);
  }
  const columns: Column<Copy>[] = [
    { id: 'time', header: t('records.time'), value: (c) => c.at, cell: (c) => <Time at={c.at} as="dateTime" /> },
    { id: 'why', header: t('records.why'), value: (c) => (t.has(`records.whys.${c.why}`) ? t(`records.whys.${c.why}`) : c.why), width: 170 },
    { id: 'size', header: t('records.size'), value: (c) => c.size, cell: (c) => format.bytes(c.size), align: 'end', width: 100 },
  ];
  return (
    <>
      <Section title={t('groups.records')} description={t('records.body')} actions={<Button icon={CopyIcon} variant="primary" busy={copy.busy || running} onClick={() => void copy.run({})}>{t('records.copy')}</Button>}>
        <View state={records} skeleton="text">
          {(r) => {
            const good = r.copies.find((c) => c.why !== 'set-aside');
            const own = r.folder.replace(/\/core\/copies$/, '/keys/master.key');
            return (
              <div className="flex flex-col gap-4">
                {job && (job.state === 'succeeded' ? <Notice tone="success">{t('records.copied')}</Notice> : <JobProgress job={job} />)}
                {r.failed && <Notice tone="danger" title={t('records.failed')}>{t('records.failedAt', { message: [r.failed.error.message, r.failed.error.next].filter(Boolean).join(' '), time: format.dateTime(r.failed.at) })}</Notice>}
                {r.restored && <Notice>{t('records.restored', { time: format.dateTime(r.restored.at), copy: r.restored.copyAt ? format.dateTime(r.restored.copyAt) : r.restored.copy })}</Notice>}
                <KeyValue items={[
                  { label: t('records.last'), value: good ? <Time at={good.at} /> : t('records.never') },
                  { label: t('records.next'), value: <Time at={r.next} as="dateTime" /> },
                  { label: t('records.space'), value: format.bytes(r.bytes) },
                  { label: t('records.folder'), value: <Code>{r.folder}</Code>, copy: r.folder },
                ]} />
                <p className="max-w-prose text-soft">{t('records.local')}</p>
                <Notice tone="warning" title={t('records.keyTitle')}>{t('records.key', { path: own })}</Notice>
                {shown && <Checked copy={shown.copy} r={shown.report} onClose={() => setShown(null)} />}
                {r.copies.length > 0 && (
                  <div className="h-64 rounded-md border border-line">
                    <Table label={t('records.list')} rows={r.copies} rowKey={(c) => c.name} columns={columns} fileName={false}
                      menu={([c]) => (c && c.why !== 'set-aside' ? [{ label: t('records.check'), icon: ShieldCheck, run: async () => { const report = await check.run({ name: c.name }); if (report) setShown({ copy: c, report }); } }] : [])} />
                  </div>
                )}
              </div>
            );
          }}
        </View>
      </Section>
      {keep && <div className="mb-8"><Row s={keep} marked={marked} /></div>}
      <Section title={t('records.restore')} description={t('records.restoreBody')}><CodeBlock label={t('records.command')} text="sudo nova records restore" /></Section>
    </>
  );
}

function Checked({ copy, r, onClose }: { copy: Copy; r: Report; onClose: () => void }) {
  const t = useT('settings');
  const time = format.dateTime(copy.at);
  if (!r.sound) return <Notice tone="danger" title={t('records.unsound', { time })} onClose={onClose}>{r.problem}</Notice>;
  return (
    <Notice tone={r.chainOK && (r.keyFits || !r.keyKnown) ? 'success' : 'warning'} title={t('records.sound', { time, count: r.entries })} onClose={onClose}>
      {!r.chainOK && <p>{t('records.chain')}</p>}
      {r.keyKnown && !r.keyFits && <p>{t('records.otherKey')}</p>}
    </Notice>
  );
}

/** UPD-09: the decision, and exactly what it is about. */
export function PrivacyPage() {
  const t = useT('settings');
  const usage = useWish<Usage>('settings.usage.get', {}, { on: 'setting.changed' });
  return (
    <Section title={t('groups.privacy')}>
      <View state={usage} skeleton="text">{(u) => <Decision key={`${u.choice}${u.at}`} u={u} />}</View>
    </Section>
  );
}

function Decision({ u }: { u: Usage }) {
  const t = useT('settings');
  const [choice, setChoice] = useState<Usage['choice']>(u.choice);
  const save = useAction<{ choice: string }, Usage>('settings.usage.set', {
    invalidate: 'settings.*', done: () => t('privacy.saved'), undo: () => ({ action: 'settings.usage.set', input: { choice: u.choice } }),
  });
  return (
    <div className="flex flex-col gap-4">
      {!u.sending && <Notice tone="success" title={t('privacy.title')}>{t('privacy.body')}</Notice>}
      {u.added.length > 0 && <Notice tone="warning">{t('privacy.added', { list: format.list(u.added.map((f) => t(`privacy.fields.${f}`))) })}</Notice>}
      <div>
        <h3 className="font-semibold">{t('privacy.ask')}</h3>
        <p className="mb-2 text-soft">{u.ask && !u.added.length ? t('privacy.asked') : u.at ? t('privacy.at', { ago: format.ago(u.at) }) : ''}</p>
        <Choice label={t('privacy.choice')} value={choice} onChange={setChoice} options={[
          { value: 'nothing', label: t('privacy.nothing'), hint: t('privacy.nothingHint') },
          { value: 'anonymous-facts', label: t('privacy.facts'), hint: t('privacy.factsHint') },
        ]} />
        {(u.ask || choice !== u.choice) && <div className="mt-3"><Button variant="primary" busy={save.busy} onClick={() => void save.run({ choice })}>{t('privacy.save')}</Button></div>}
      </div>
      <div>
        <h3 className="mb-1 font-semibold">{t('privacy.content')}</h3>
        <CodeBlock label={t('privacy.content')} text={u.content} />
        <p className="mt-1 text-soft">{t('privacy.size', { count: u.bytes })} {t('privacy.later')}</p>
      </div>
    </div>
  );
}
