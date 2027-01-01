import { ArrowLeft } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useRun, useWindow, useWish } from '@/sdk';
import { Button, Checkbox, Choice, Code, Disclosure, Field, Form, IconButton, JobProgress, KeyValue, List, Notice, Page, Section, TextArea, Time, Toolbar, View } from '@/ui';
import { JobFault } from './Create.tsx';
import type { EngineDone, EngineLook } from './types.ts';

interface Input { kind: string; avoid?: string[]; replace?: string[] }
const names: Record<string, string> = { docker: 'Docker', podman: 'Podman' };

/** Chooses and installs an engine, after looking at what is there. */
export function Install({ back }: { back: () => void }) {
  const t = useT('ctr');
  const [avoid, setAvoid] = useState<string[]>([]);
  const state = useWish<EngineLook>('containers.engine.look', avoid.length ? { avoid } : {}, { on: ['engine.*'], keep: true });
  const [done, setDone] = useState<EngineDone & { removed?: boolean }>();
  return (
    <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('install.back')} onClick={back} /><h2 className="font-semibold">{t('install.title')}</h2></Toolbar>}>
      <View state={state} skeleton="cards">
        {(d) => (
          <div className="mx-auto max-w-3xl p-(--pad)">
            {done && <Done done={done} />}
            {d.made && <Remove d={d} onDone={(x) => { setDone({ ...x, removed: true }); state.retry(); }} />}
            {d.choices.some((c) => !c.why) ? <Choose d={d} avoid={avoid} setAvoid={setAvoid} again={state.retry} onDone={(x) => { setDone(x); state.retry(); }} /> : !done && !d.made && <Notice tone="warning" title={t('install.nothing', { system: d.system })}>{t('install.nothingBody')}</Notice>}
          </div>
        )}
      </View>
    </Page>
  );
}

function Done({ done }: { done: EngineDone & { removed?: boolean } }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const name = names[done.kind] ?? done.kind;
  if (done.removed) return <div className="mb-6"><Notice tone="success" title={t('install.removed', { name })}>{done.left.length > 0 && <>{t('install.left')} <Code>{done.left.map((x) => x.path).join(', ')}</Code></>}</Notice></div>;
  return (
    <div className="mb-6">
      <Notice tone={done.untested ? 'warning' : 'success'} title={t('install.done', { name: `${name} ${done.version ?? ''}`.trim() })} action={{ label: t('create.title'), run: () => setParams({ view: 'create', engine: done.kind }) }}>{t(done.untested ? 'install.untested' : 'install.tested')}</Notice>
    </div>
  );
}

function Choose({ d, avoid, setAvoid, again, onDone }: { d: EngineLook; avoid: string[]; setAvoid: (l: string[]) => void; again: () => void; onDone: (x: EngineDone) => void }) {
  const t = useT('ctr');
  const can = d.choices.filter((c) => !c.why);
  const [kind, setKind] = useState(can.some((c) => c.kind === d.advice) ? d.advice : can[0]!.kind);
  const [ranges, setRanges] = useState(avoid.join('\n'));
  const [replace, setReplace] = useState(false);
  const run = useRun<Input, EngineDone>('containers.engine.install', onDone, (i) => ({ title: t('install.askTitle', { name: names[i.kind]! }), body: t('install.askBody'), verb: t('install.askVerb', { name: names[i.kind]! }), keep: t('guard.leave') }));
  const older = kind === 'docker' ? d.older : [];
  const short = d.free < d.need;
  const list = ranges.split('\n').map((x) => x.trim()).filter(Boolean);
  const pending = list.join() !== avoid.join();
  const chosen = d.choices.find((c) => c.kind === kind)!;
  const why = short ? t('install.short') : pending ? t('install.checkFirst') : older.length && !replace ? t('install.confirmOlder') : undefined;
  return (
    <Form submit={t('install.askVerb', { name: names[kind]! })} busy={run.busy} fault={null} disabledReason={why} onSubmit={() => void run.go({ kind, ...(avoid.length && { avoid }), ...(older.length && { replace: older.map((o) => o.name) }) })}>
      <Section title={t('install.choose')}>
        <Choice label={t('install.choose')} value={kind} onChange={setKind} options={can.map((c) => ({ value: c.kind, label: `${names[c.kind]}${c.kind === d.advice ? ` (${t('install.advised')})` : ''}`, hint: t(`install.hint.${c.kind as 'docker'}`) }))} />
        {d.advice === 'podman' && <p className="mt-3">{t('install.small', { memory: format.bytes(d.memory, { binary: true }) })}</p>}
        {d.choices.filter((c) => c.why).map((c) => <p key={c.kind} className="mt-2 text-soft">{t(`install.why.${c.why as 'old'}`, { name: names[c.kind]!, system: d.system })}</p>)}
      </Section>
      <Section title={t('install.what')}>
        <KeyValue items={[
          { label: t('install.system'), value: d.system }, { label: t('install.source'), value: chosen.source ? <Code>{chosen.source}</Code> : t('install.ownSource') }, ...(chosen.version ? [{ label: t('engine.version'), value: chosen.version }] : []),
          { label: t('install.disk'), value: t('install.diskText', { need: format.bytes(d.need, { binary: true }), free: format.bytes(d.free, { binary: true }) }) }, { label: t('install.range'), value: <Code>{d.range || '–'}</Code> },
        ]} />
        {short && <div className="mt-3"><Notice tone="danger" title={t('install.short')}>{t('install.shortBody')}</Notice></div>}
        {d.used.length > 0 && d.range !== d.usual && <div className="mt-3"><Notice title={t('install.collides', { usual: d.usual })}>{t('install.collidesBody', { range: d.range, used: d.used.join(', ') })}</Notice></div>}
        <div className="mt-3"><Disclosure title={t('install.more')} open={avoid.length > 0}>
          <div className="flex flex-col gap-3 py-2"><Field label={t('install.avoid')} hint={t('install.avoidHint')}><TextArea mono rows={2} value={ranges} onChange={setRanges} /></Field><div><Button small disabledReason={pending ? undefined : t('install.avoidSame')} onClick={() => setAvoid(list)}>{t('install.check')}</Button></div></div>
        </Disclosure></div>
      </Section>
      {older.length > 0 && (
        <Notice tone="warning" title={t('install.older', { names: older.map((o) => o.name).join(', ') })}>
          <p>{t('install.olderBody')}</p>
          {d.containers.length > 0 && <List label={t('install.containers')} items={d.containers} itemKey={(c) => c.name} render={(c) => <span>{c.name}</span>} />}
          <Checkbox checked={replace} onChange={setReplace} label={t('install.replace')} />
        </Notice>
      )}
      <Notice tone={d.firewall ? 'warning' : 'info'} title={t(d.firewall ? 'install.firewall' : 'install.ports', { name: d.firewall ?? '' })}>{t('install.portsBody')}</Notice>
      {run.fault && <><JobFault fault={run.fault} />{run.fault.code.startsWith('CTR-02') && <div><Button small onClick={() => { run.clear(); again(); }}>{t('install.lookAgain')}</Button></div>}</>}
      {run.job && <JobProgress job={run.job} />}
    </Form>
  );
}

/** The way back: only for an engine that NOVA installed. The data stay. */
function Remove({ d, onDone }: { d: EngineLook; onDone: (x: EngineDone) => void }) {
  const t = useT('ctr');
  const kind = d.made!.kind;
  const name = names[kind] ?? kind;
  const run = useRun<{ kind: string }, EngineDone>('containers.engine.remove', onDone, () => ({ title: t('install.removeTitle', { name }), body: t('install.removeBody'), verb: t('install.removeVerb', { name }), keep: t('install.removeKeep'), danger: true }));
  const on = d.containers.filter((c) => c.engine === kind && c.status === 'running');
  return (
    <Section title={t('install.made', { name })} description={<Time at={d.made!.at} as="dateTime" />}>
      {!d.made!.ready && <div className="mb-3"><Notice tone="warning" title={t('install.half')}>{t('install.halfBody')}</Notice></div>}
      <p className="mb-3 max-w-prose">{t('install.removeBody')}</p>
      {on.length > 0 && <div className="mb-3"><Notice tone="warning" title={t('install.stops', { count: on.length })}>{on.map((c) => c.name).join(', ')}</Notice></div>}
      <Button variant="danger" busy={run.busy} onClick={() => void run.go({ kind })}>{t('install.removeVerb', { name })}</Button>
      {run.job && <div className="mt-3"><JobProgress job={run.job} /></div>}
      {run.fault && <div className="mt-3"><JobFault fault={run.fault} /></div>}
    </Section>
  );
}
