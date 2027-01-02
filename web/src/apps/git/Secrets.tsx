import { KeyRound, ScanSearch } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Code, Dialog, Field, Form, JobProgress, Notice, Section, Table, TextInput, Time, View } from '@/ui';
import type { Finds, Found, Where } from './types.ts';

const words = (kind: string) => kind.replaceAll('-', ' ');
const envs = ['production', 'test', 'development'] as const;
const all = ['git.finds', 'git.status', 'git.diff'];

export function SecretsTab({ where, root }: { where: Where; root: string }) {
  const t = useT('git');
  const list = useWish<Finds>('git.finds', where, { on: 'git.*' });
  const scan = useRun<Where>('git.finds.scan', () => list.retry());
  const [excuse, setExcuse] = useState<Found[]>();
  const [moving, setMoving] = useState<Found>();
  const again = useAction<Where & { marks: string[]; off: true }>('git.finds.harmless', { invalidate: all, done: () => t('finds.counts') });
  return (
    <div className="h-full overflow-auto p-(--pad)">
      <Section title={t('tab.secrets')} description={t('finds.body')} actions={<Button icon={ScanSearch} busy={scan.busy} onClick={() => scan.go(where)}>{t('finds.scan')}</Button>}>
        {scan.job && <JobProgress job={scan.job} />}
        {scan.fault && <Notice tone="danger" title={scan.fault.message} onClose={scan.clear}>{scan.fault.next}</Notice>}
        <View state={list}>
          {(l) => (
            <div className="flex flex-col gap-4">
              {l.at ? <p className="text-soft">{t('finds.last', { count: l.commits })} <Time at={l.at} /></p> : <Notice tone="info">{t('finds.never')}</Notice>}
              {l.at && !l.whole && <Notice tone="warning">{t('finds.notWhole')}</Notice>}
              {l.at && l.findings.length === 0 && <Notice tone="success" title={t('finds.none')}>{t('finds.noneBody')}</Notice>}
              {l.findings.length > 0 && <>
                <Notice tone="danger" title={t('finds.found', { count: l.findings.length })}>{t('finds.first')}</Notice>
                <div className="h-80"><Table label={t('finds.list')} rows={l.findings} rowKey={(f) => `${f.mark} ${f.path} ${f.commit ?? ''} ${f.line}`} fileName={false} onOpen={(f) => f.now && openApp('editor', { path: `${root}/${f.path}`, line: f.line })}
                  menu={(rows) => [
                    ...(rows.length === 1 && rows[0]!.now && where.project ? [{ label: t('finds.move'), icon: KeyRound, run: () => setMoving(rows[0]) }] : []),
                    { label: t('finds.harmless'), run: () => setExcuse(rows) },
                  ]}
                  columns={[
                    { id: 'kind', header: t('finds.kind'), value: (f) => words(f.kind), cell: (f) => <span className="flex items-center gap-2">{words(f.kind)}{!f.sure && <Badge>{t('finds.unsure')}</Badge>}</span>, width: 180 },
                    { id: 'path', header: t('file.name'), value: (f) => `${display(f.path)}${f.line ? `:${f.line}` : ''}`, mono: true },
                    { id: 'where', header: t('finds.where'), value: (f) => t(f.now ? 'finds.now' : 'finds.past'), cell: (f) => <span className="flex gap-1"><Badge tone={f.now ? 'danger' : 'neutral'}>{t(f.now ? 'finds.now' : 'finds.past')}</Badge>{f.sent && <Badge tone="warning">{t('finds.sent')}</Badge>}</span>, width: 190, hideBelow: 520 },
                  ]} /></div>
              </>}
              {l.harmless.length > 0 && <div><h3 className="mb-1 font-semibold">{t('finds.marked')}</h3><ul className="divide-y divide-line">{l.harmless.map((m) => (
                <li key={`${m.mark} ${m.path}`} className="flex flex-wrap items-center gap-2 py-2"><span className="min-w-0 flex-1"><span className="block [overflow-wrap:anywhere]">{words(m.kind)} · {display(m.path)}</span><span className="block text-small text-soft">{display(m.reason)} · {display(m.person)} · <Time at={m.at} /></span></span>
                  <Button small onClick={() => again.run({ ...where, marks: [m.mark], off: true })}>{t('finds.countAgain')}</Button></li>))}</ul></div>}
            </div>
          )}
        </View>
      </Section>
      {excuse && <Excuse where={where} finds={excuse} onClose={() => setExcuse(undefined)} />}
      {moving && <Move where={where} find={moving} onClose={() => setMoving(undefined)} />}
    </div>
  );
}

function Excuse({ where, finds, onClose }: { where: Where; finds: Found[]; onClose: () => void }) {
  const t = useT('git');
  const [reason, setReason] = useState('');
  const go = useAction<Record<string, unknown>>('git.finds.harmless', { faults: 'inline', invalidate: all, onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('finds.harmless')} description={t('finds.reasonBody')}>
      <Form submit={t('finds.harmless')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ ...where, marks: [...new Set(finds.map((f) => f.mark))], reason: reason.trim() })}>
        <Field label={t('finds.reason')} hint={t('finds.reasonHint')} required><TextInput autoFocus value={reason} onChange={setReason} /></Field>
      </Form>
    </Dialog>
  );
}

function Move({ where, find, onClose }: { where: Where; find: Found; onClose: () => void }) {
  const t = useT('git');
  const [name, setName] = useState('');
  const [on, setOn] = useState<string[]>([...envs]);
  const [out, setOut] = useState<{ reference: string; needs?: string; secret: string }>();
  const go = useAction<Record<string, unknown>, { reference: string; needs?: string; secret: string }>('git.finds.move', { faults: 'inline', invalidate: [...all, 'secrets.list'], onDone: setOut });
  return (
    <Dialog open onClose={onClose} title={t('finds.move')} description={t('finds.moveBody')}>
      {out ? (
        <div className="flex flex-col gap-3">
          <Notice tone="success" title={t('finds.moved', { name: out.secret })}>{t('finds.reads')} <Code>{out.reference}</Code></Notice>
          {out.needs && <Notice tone="info">{t('finds.needs')} <Code>{out.needs}</Code></Notice>}
          {(find.sent || find.commit) && <Notice tone="warning">{t('finds.first')}</Notice>}
          <div className="flex justify-end"><Button variant="primary" onClick={onClose}>{t('close')}</Button></div>
        </div>
      ) : (
        <Form submit={t('finds.moveGo')} busy={go.busy} fault={go.fault} disabledReason={on.length ? undefined : t('finds.noEnv')} onCancel={onClose} onSubmit={() => go.run({ ...where, path: find.path, mark: find.mark, name: name.trim(), envs: on })}>
          <p className="font-mono text-small">{display(find.path)}:{find.line}</p>
          <Field label={t('finds.name')} hint={t('finds.nameHint')} required check={() => (name && !/^[A-Za-z_][A-Za-z0-9_]{0,99}$/.test(name.trim()) ? t('finds.nameWrong') : null)}><TextInput mono autoFocus value={name} onChange={setName} /></Field>
          <fieldset className="flex flex-col gap-1"><legend className="mb-1 font-semibold">{t('finds.envs')}</legend>{envs.map((e) => <Checkbox key={e} checked={on.includes(e)} onChange={(v) => setOn((l) => (v ? [...l, e] : l.filter((x) => x !== e)))} label={t(`finds.env.${e}`)} />)}</fieldset>
        </Form>
      )}
    </Dialog>
  );
}
