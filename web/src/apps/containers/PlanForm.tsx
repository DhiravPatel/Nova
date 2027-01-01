import { Plus, Trash2 } from 'lucide-react';
import type { ReactNode } from 'react';
import { useT } from '@/i18n';
import { format, useCan, useWish } from '@/sdk';
import { Button, Checkbox, Combobox, Disclosure, Field, IconButton, Notice, NumberInput, Section, Select, Switch, TextArea, TextInput } from '@/ui';
import type { ImageFacts, Plan, PlanCheck, PlanMount, PlanPort, PlanVariable } from './types.ts';

export const MB = 1 << 20;
export const emptyPlan = (): Plan => ({ name: '', image: '', variables: [], ports: [], mounts: [], networks: [], memory: 512 * MB, cpus: 0, restart: 'unless-stopped', check: { kind: 'image' } });
const plain = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
/** A volume for a folder in which the image keeps data. */
export const volumeFor = (name: string, folder: string): PlanMount => ({ kind: 'volume', source: plain(`${name || 'data'}-${folder.split('/').filter(Boolean).at(-1) ?? 'data'}`), target: folder });
/** "redis:7" and "ghcr.io/x/redis@sha256:…" are both about redis. */
export const nameOf = (image: string) => plain((image.split('/').at(-1) ?? '').replace(/[:@].*$/, ''));
/** No version, or one that moves. */
export const loose = (image: string) => {
  const last = image.trim().split('/').at(-1) ?? '';
  return !!last && !image.includes('@') && (!last.includes(':') || last.endsWith(':latest'));
};
/** What is sent while somebody types: covered values are not needed for a judgement. */
export const quiet = (p: Plan): Plan => ({ ...p, variables: p.variables.map((v) => (v.secret ? { ...v, value: '' } : v)) });

const lines = (s: string) => s.split('\n').map((x) => x.trim()).filter(Boolean);

function Rows<T>({ label, items, make, add, render, onChange }: { label: string; items: T[]; make: () => T; add: string; render: (x: T, put: (more: Partial<T>) => void, n: number) => ReactNode; onChange: (l: T[]) => void }) {
  const t = useT('ctr');
  return (
    <div role="group" aria-label={label} className="flex flex-col gap-3">
      {items.map((x, n) => (
        // A row has no identity of its own; only the last ones are added or removed by hand.
        <div key={n} className="flex flex-wrap items-end gap-2 rounded-md border border-line p-2">
          {render(x, (more) => onChange(items.map((y, i) => (i === n ? { ...y, ...more } : y))), n + 1)}
          <IconButton icon={Trash2} label={t('form.drop', { what: label, number: n + 1 })} onClick={() => onChange(items.filter((_, i) => i !== n))} />
        </div>
      ))}
      <div><Button small icon={Plus} onClick={() => onChange([...items, make()])}>{add}</Button></div>
    </div>
  );
}

const Cell = ({ wide, children }: { wide?: boolean; children: ReactNode }) => <div className={wide ? 'min-w-40 flex-[2]' : 'min-w-28 flex-1'}>{children}</div>;

interface Props { plan: Plan; set: (more: Partial<Plan>) => void; image?: ImageFacts; project?: string; /** What is there now, if this changes a container. */ now?: PlanMount[] }

/** Everything that can be chosen: first what matters for everybody, then the rest for experts. */
export function PlanFields({ plan, set, image, project, now }: Props) {
  const t = useT('ctr');
  const secrets = useCan('secrets.read');
  const known = useWish<{ secrets: { project: string; name: string }[] }>('secrets.list', {}, { enabled: secrets && !!project });
  const names = [...new Set((known.data?.secrets ?? []).filter((s) => s.project === project).map((s) => s.name))].sort();
  const memory = plan.memory ? Math.round(plan.memory / MB) : null;
  return (
    <>
      <Section title={t('form.storage')} description={t('form.storageBody')}>
        <Rows label={t('form.place')} items={plan.mounts} add={t('form.addPlace')} make={(): PlanMount => ({ kind: 'volume', source: '', target: '' })} onChange={(mounts) => set({ mounts })} render={(m, put, n) => (
          <>
            <Cell><Field label={t('form.kind')}><Select value={m.kind} onChange={(kind) => put({ kind, source: '' })} options={(['volume', 'folder', 'memory'] as const).map((v) => ({ value: v, label: t(`form.mount.${v}`) }))} /></Field></Cell>
            {m.kind !== 'memory' && <Cell wide><Field label={t(m.kind === 'volume' ? 'form.volume' : 'form.folder')} required={m.kind === 'folder'}><TextInput mono value={m.source ?? ''} onChange={(source) => put({ source })} /></Field></Cell>}
            <Cell wide><Field label={t('form.target')} required check={() => (m.target.startsWith('/') ? null : t('form.pathWrong'))}><TextInput mono value={m.target} onChange={(target) => put({ target })} /></Field></Cell>
            <Checkbox checked={!!m.readOnly} onChange={(readOnly) => put({ readOnly })} label={t('readOnly')} />
            {now && m.kind === 'volume' && !now.some((x) => x.target === m.target && x.kind === 'volume') && <Checkbox checked={!!m.fill} onChange={(fill) => put({ fill })} label={t('form.fill', { number: n })} />}
          </>
        )} />
      </Section>
      <Section title={t('form.reach')} description={t('form.reachBody')}>
        <Rows label={t('form.port')} items={plan.ports} add={t('form.addPort')} make={(): PlanPort => ({ inside: 80, protocol: 'tcp', reach: 'server' })} onChange={(ports) => set({ ports })} render={(p, put) => (
          <>
            <Cell><Field label={t('form.inside')} required check={() => (p.inside >= 1 && p.inside <= 65535 ? null : t('form.portWrong'))}><NumberInput value={p.inside || null} onChange={(v) => put({ inside: v ?? 0 })} min={1} max={65535} /></Field></Cell>
            <Cell wide><Field label={t('form.from')}><Select value={p.reach} onChange={(reach) => put({ reach })} options={(['none', 'server', 'all'] as const).map((v) => ({ value: v, label: t(`form.reachable.${v}`), hint: v === 'all' ? t('form.reachAll') : undefined }))} /></Field></Cell>
            {p.reach !== 'none' && <Cell><Field label={t('form.outside')} hint={t('form.outsideHint')}><NumberInput value={p.port || null} onChange={(v) => put({ port: v ?? undefined })} min={1} max={65535} /></Field></Cell>}
            <Cell><Field label={t('form.protocol')}><Select value={p.protocol} onChange={(protocol) => put({ protocol })} options={[{ value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]} /></Field></Cell>
          </>
        )} />
      </Section>
      <Section title={t('variables')}>
        <Rows label={t('form.variable')} items={plan.variables} add={t('form.addVariable')} make={(): PlanVariable => ({ name: '', value: '' })} onChange={(variables) => set({ variables })} render={(v, put) => (
          <>
            <Cell wide><Field label={t('col.name')} required><TextInput mono value={v.name} onChange={(name) => put({ name })} /></Field></Cell>
            <Cell wide>{v.from !== undefined
              ? <Field label={t('form.fromSecret')} required hint={names.length ? undefined : t('form.noSecrets')}><Combobox mono value={v.from} onChange={(from) => put({ from })} options={names.map((n) => ({ value: n, label: n }))} /></Field>
              : v.keep ? <div className="flex items-center gap-2"><span className="text-soft">{t('form.keeps', { name: v.name })}</span><Button small onClick={() => put({ keep: false, value: '' })}>{t('form.replace')}</Button></div>
                : <Field label={t('form.value')}><TextInput mono value={v.value} onChange={(value) => put({ value })} /></Field>}</Cell>
            {project && secrets && !v.keep && <Checkbox checked={v.from !== undefined} onChange={(on) => put(on ? { from: '', value: '' } : { from: undefined })} label={t('form.useSecret')} />}
            {v.from === undefined && !v.keep && <Checkbox checked={!!v.secret} onChange={(secret) => put({ secret })} label={t('form.cover')} />}
          </>
        )} />
      </Section>
      <Section title={t('q.limits')}>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t('limit.memory')} hint={t('limit.memoryHint')} check={() => (memory !== null && memory < 6 ? t('limit.memoryWrong') : null)}><NumberInput value={memory} onChange={(v) => set({ memory: Math.round((v ?? 0) * MB) })} min={6} unit="MB" /></Field>
          <Field label={t('limit.cpus')} hint={t('limit.cpusHint')}><NumberInput value={plan.cpus || null} onChange={(v) => set({ cpus: v ?? 0 })} min={0} step={0.25} /></Field>
        </div>
        <div className="mt-4"><Field label={t('restartRule')}><Select value={plan.restart} onChange={(restart) => set({ restart })} options={(['never', 'failure', 'unless-stopped', 'always'] as const).map((v) => ({ value: v, label: t(`restart.${({ never: 'no', failure: 'on-failure', 'unless-stopped': 'unless-stopped', always: 'always' } as const)[v]}`) }))} /></Field></div>
      </Section>
      <Disclosure title={t('form.experts')}>
        <div className="flex flex-col gap-4 pt-2 pb-4">
          <Section title={t('q.health')}><CheckFields check={plan.check} set={(check) => set({ check })} hasOwn={image?.hasCheck} /></Section>
          <Section title={t('form.program')}>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={t('user')} hint={t('form.userHint')}><Combobox mono value={plan.user ?? ''} onChange={(user) => set({ user })} options={(image?.users ?? []).map((u) => ({ value: u, label: u }))} /></Field>
              <Field label={t('form.workFolder')}><TextInput mono value={plan.workFolder ?? ''} onChange={(workFolder) => set({ workFolder })} /></Field>
              <Field label={t('command')} hint={t('form.linesHint')}><TextArea mono rows={3} value={(plan.command ?? []).join('\n')} onChange={(v) => set({ command: v ? v.split('\n') : [] })} /></Field>
              <Field label={t('form.entrypoint')} hint={t('form.linesHint')}><TextArea mono rows={3} value={(plan.entrypoint ?? []).join('\n')} onChange={(v) => set({ entrypoint: v ? v.split('\n') : [] })} /></Field>
              <Field label={t('form.stopSec')}><NumberInput value={plan.stopSec ?? null} onChange={(v) => set({ stopSec: v ?? undefined })} min={0} max={600} unit={t('ask.seconds')} /></Field>
              <Field label={t('form.processes')}><NumberInput value={plan.processes || null} onChange={(v) => set({ processes: v ?? undefined })} min={1} /></Field>
              <Field label={t('form.logMB')} hint={t('form.logHint')}><NumberInput value={plan.logMB || null} onChange={(v) => set({ logMB: v ?? undefined })} min={1} max={500} unit="MB" /></Field>
            </div>
            <Switch checked={!!plan.init} onChange={(init) => set({ init })} label={t('form.init')} hint={t('form.initHint')} />
            <Switch checked={!!plan.readOnly} onChange={(readOnly) => set({ readOnly })} label={t('form.readOnly')} hint={t('form.readOnlyHint')} />
          </Section>
          <Section title={t('form.networks')}>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={t('form.names')} hint={t('form.networksHint')}><TextArea mono rows={2} value={plan.networks.join('\n')} onChange={(v) => set({ networks: lines(v) })} /></Field>
              <Field label={t('form.hostname')}><TextInput mono value={plan.hostname ?? ''} onChange={(hostname) => set({ hostname })} /></Field>
            </div>
          </Section>
          <Section title={t('form.danger')} description={t('form.dangerBody')}>
            <Switch checked={!!plan.privileged} onChange={(privileged) => set({ privileged })} label={t('rule.privileged.title')} hint={t('rule.privileged.risk')} />
            <Switch checked={!!plan.hostNetwork} onChange={(hostNetwork) => set({ hostNetwork })} label={t('rule.host-network.title')} hint={t('rule.host-network.risk')} />
            <Switch checked={!!plan.gainRights} onChange={(gainRights) => set({ gainRights })} label={t('rule.gain-rights.title')} hint={t('rule.gain-rights.risk')} />
            <div className="mt-3 grid gap-4 sm:grid-cols-2">
              <Field label={t('rule.kernel-rights.title')} hint={t('form.rightsHint')}><TextArea mono rows={2} value={(plan.rights ?? []).join('\n')} onChange={(v) => set({ rights: lines(v) })} /></Field>
              <Field label={t('rule.devices.title')} hint={t('form.devicesHint')}><TextArea mono rows={2} value={(plan.devices ?? []).join('\n')} onChange={(v) => set({ devices: lines(v) })} /></Field>
            </div>
          </Section>
        </div>
      </Disclosure>
    </>
  );
}

export const standardCheck = (kind: PlanCheck['kind']): PlanCheck => (kind === 'none' || kind === 'image' ? { kind } : { kind, everySec: 30, timeoutSec: 10, failures: 3, graceSec: 30, ...(kind === 'web' ? { port: 80, path: '/' } : kind === 'port' ? { port: 80 } : { command: '' }) });

/** What tells whether a program works. */
export function CheckFields({ check, set, hasOwn }: { check: PlanCheck; set: (c: PlanCheck) => void; hasOwn?: boolean }) {
  const t = useT('ctr');
  const put = (more: Partial<PlanCheck>) => set({ ...check, ...more });
  const own = check.kind === 'web' || check.kind === 'port' || check.kind === 'command';
  const time = (v: number | undefined, min: number) => (v !== undefined && v >= min && v <= 600 ? null : t('check.timeWrong'));
  return (
    <div className="flex flex-col gap-4">
      <Field label={t('check.kind')}><Select value={check.kind} onChange={(k) => set(standardCheck(k))} options={(['image', 'web', 'port', 'command', 'none'] as const).map((v) => ({ value: v, label: t(`check.${v}`), hint: v === 'image' && hasOwn === false ? t('check.imageNone') : undefined }))} /></Field>
      {check.words?.length ? <Notice title={t('check.words')}>{check.words.join(' ')}</Notice> : null}
      {own && (
        <>
          <div className="grid gap-4 sm:grid-cols-2">
            {check.kind !== 'command' && <Field label={t('form.inside')} required check={() => ((check.port ?? 0) >= 1 && (check.port ?? 0) <= 65535 ? null : t('form.portWrong'))}><NumberInput value={check.port || null} onChange={(v) => put({ port: v ?? 0 })} min={1} max={65535} /></Field>}
            {check.kind === 'web' && <Field label={t('check.path')} hint={t('check.pathHint')} required check={() => (check.path?.startsWith('/') ? null : t('form.pathWrong'))}><TextInput mono value={check.path ?? ''} onChange={(path) => put({ path })} /></Field>}
            {check.kind === 'command' && !check.words?.length && <Field label={t('command')} hint={t('check.commandHint')} required><TextInput mono value={check.command ?? ''} onChange={(command) => put({ command })} /></Field>}
          </div>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label={t('check.every')} required check={() => time(check.everySec, 5)}><NumberInput value={check.everySec ?? null} onChange={(v) => put({ everySec: v ?? undefined })} min={5} max={600} unit={t('ask.seconds')} /></Field>
            <Field label={t('check.patience')} required check={() => time(check.timeoutSec, 1)}><NumberInput value={check.timeoutSec ?? null} onChange={(v) => put({ timeoutSec: v ?? undefined })} min={1} max={600} unit={t('ask.seconds')} /></Field>
            <Field label={t('check.failures')} required check={() => ((check.failures ?? 0) >= 1 && (check.failures ?? 0) <= 20 ? null : t('check.failuresWrong'))}><NumberInput value={check.failures ?? null} onChange={(v) => put({ failures: v ?? undefined })} min={1} max={20} /></Field>
            <Field label={t('check.grace')} hint={t('check.graceHint')}><NumberInput value={check.graceSec ?? null} onChange={(v) => put({ graceSec: v ?? undefined })} min={0} max={3600} unit={t('ask.seconds')} /></Field>
          </div>
        </>
      )}
    </div>
  );
}

/** What the image says, and what is worth a look before it runs. */
export function ImageHints({ plan, image, set }: { plan: Plan; image?: ImageFacts; set: (more: Partial<Plan>) => void }) {
  const t = useT('ctr');
  const other = !!image?.arch && !!image.serverArch && image.arch !== image.serverArch;
  const root = !!image?.present && !plan.user && (!image.user || image.user === 'root' || image.user === '0');
  return (
    <>
      {loose(plan.image) && <Notice tone="warning" title={t('form.loose')}>{t('form.looseBody')}</Notice>}
      {other && <Notice tone="danger" title={t('form.arch', { image: image.arch!, server: image.serverArch! })}>{t('form.archBody')}</Notice>}
      {image && !image.present && <Notice title={t('form.absent')}>{t('form.absentBody')}</Notice>}
      {image?.present && <p className="text-small text-soft">{t('form.present', { size: format.bytes(image.size ?? 0) })}</p>}
      {root && <Notice title={t('form.rootImage')} action={image.users[0] ? { label: t('form.asUser', { user: image.users[0] }), run: () => set({ user: image.users[0] }) } : undefined}>{t('form.rootBody')}</Notice>}
    </>
  );
}
