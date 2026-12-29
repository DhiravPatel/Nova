import { Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, openApp, useAction, useUnsaved, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Dialog, Field, Form, NumberInput, Page, PasswordInput, Section, Switch, TextInput, View, Notice } from '@/ui';
import { nameFits } from './Create.tsx';
import { Guesses } from './Import.tsx';
import type { Found, Part, Project, Variable } from './types.ts';
import { isUp, useStack } from './work.tsx';

const plain = ({ id, name, kind, command, dir, port, health, memoryMB }: Part): Part => ({ id, name, ...(kind && { kind }), command, ...(dir && { dir }), port, ...(health && { health }), ...(memoryMB && { memoryMB }) });

export function SettingsTab({ p }: { p: Project }) {
  const t = useT('prj');
  const may = can('projects.edit');
  const trust = useAction<{ project: string; trusted: boolean }>('projects.trust', { done: (_, i) => t(i.trusted ? 'trust.done' : 'trust.gone') });
  const auto = useAction<{ project: string; autoStart: boolean }>('projects.edit', { undo: (_, i) => ({ action: 'projects.edit', input: { ...i, autoStart: !i.autoStart } }), done: (_, i) => t(i.autoStart ? 'settings.autoOn' : 'settings.autoOff') });
  const name = useAction<{ project: string; name: string }>('projects.edit', { faults: 'inline', done: () => t('settings.renamed'), undo: (_, i) => ({ action: 'projects.edit', input: { ...i, name: p.name } }) });
  const [title, setTitle] = useState(p.name);
  if (!may) return <div className="p-(--pad)"><Notice title={t('settings.denied')} /></div>;
  return (
    <Page padded>
      {p.missing === 'choice' && <Stack p={p} />}
      <Variables p={p} />
      <Parts key={JSON.stringify(p.parts.map(plain))} p={p} />
      <Ports p={p} />
      <Section title={t('settings.project')}>
        <div className="flex max-w-xl flex-col gap-4">
          <Form submit={t('settings.rename')} busy={name.busy} fault={name.fault} onSubmit={() => name.run({ project: p.id, name: title.trim() })}>
            <Field label={t('create.name')} hint={t('settings.renameHint')} required check={() => (nameFits(title.trim()) ? null : t('create.nameWrong'))}><TextInput mono value={title} onChange={setTitle} /></Field>
          </Form>
          <Switch checked={p.trusted} onChange={(trusted) => trust.run({ project: p.id, trusted })} label={t('settings.trusted')} hint={t('import.trustHint')} />
          <Switch checked={p.autoStart} onChange={(autoStart) => auto.run({ project: p.id, autoStart })} label={t('settings.auto')} hint={t('settings.autoHint')} />
        </div>
      </Section>
    </Page>
  );
}

function Stack({ p }: { p: Project }) {
  const t = useT('prj');
  const found = useWish<{ apps: Found[] }>('projects.detect', { project: p.id });
  const set = useAction<{ project: string; language: string; framework: string; parts: Part[] }>('projects.edit', { done: () => t('settings.saved') });
  return (
    <Section title={t('settings.stack')} description={t('settings.stackBody')}>
      <View state={found} skeleton="text">{(d) => <Guesses busy={set.busy} guesses={d.apps.flatMap((a) => [a, ...a.others])} onChoose={(g) => set.run({ project: p.id, language: g.language, framework: g.framework, parts: g.parts.map(plain) })} />}</View>
    </Section>
  );
}

function Variables({ p }: { p: Project }) {
  const t = useT('prj');
  const list = useWish<Variable[]>('projects.variables', { project: p.id }, { on: ['project.*', 'file.*'] });
  const [at, setAt] = useState<string>();
  if (list.data?.length === 0) return null;
  return (
    <Section title={t('settings.variables')} description={t('settings.variablesBody')}>
      <View state={list} skeleton="text">
        {(l) => (
          <ul className="flex flex-col divide-y divide-line">
            {l.map((v) => (
              <li key={v.name} className="flex flex-wrap items-center gap-3 py-1.5">
                <span className="min-w-0 flex-1"><span className="font-mono">{v.name}</span>{v.file && <span className="block text-small text-soft">{t('settings.asked', { place: v.line ? `${display(v.file)}:${v.line}` : display(v.file) })}</span>}</span>
                {v.set ? <Badge tone="success">{t('settings.set')}</Badge> : <Badge tone={v.needed ? 'danger' : 'neutral'}>{t(v.needed ? 'settings.needed' : 'settings.unset')}</Badge>}
                <Button small onClick={() => setAt(v.name)}>{t('settings.enter')}</Button>
              </li>
            ))}
          </ul>
        )}
      </View>
      {at && <Value p={p} name={at} onClose={() => { setAt(undefined); list.retry(); }} />}
    </Section>
  );
}

function Value({ p, name, onClose }: { p: Project; name: string; onClose: () => void }) {
  const t = useT('prj');
  const [value, setValue] = useState('');
  const set = useAction<{ project: string; name: string; value: string }>('projects.variables.set', { faults: 'inline', done: (_, i) => t('settings.valueSaved', { name: i.name }), onDone: onClose });
  return (
    <Dialog open sticky onClose={onClose} title={name} description={t('settings.valueBody')}>
      <Form submit={t('settings.save')} busy={set.busy} fault={set.fault} onCancel={onClose} onSubmit={() => set.run({ project: p.id, name, value })}>
        <Field label={t('settings.value')} required><PasswordInput autoFocus value={value} onChange={setValue} autoComplete="off" /></Field>
      </Form>
    </Dialog>
  );
}

function Parts({ p }: { p: Project }) {
  const t = useT('prj');
  const stackOf = useStack();
  const first = p.parts.map(plain);
  const [parts, setParts] = useState<Part[]>(first);
  const changed = JSON.stringify(parts) !== JSON.stringify(first);
  useUnsaved(changed ? { name: p.name } : null);
  const save = useAction<Record<string, unknown>>('projects.edit', { faults: 'inline', done: () => t('settings.saved') });
  const again = useAction<{ project: string; detected: true }>('projects.edit', { faults: 'inline', done: () => t('settings.detected') });
  const unsure = again.fault?.code === 'PRJ-05-E1' ? (again.fault.data?.['apps'] as Found[]) : undefined;
  const put = (i: number, more: Partial<Part>) => setParts((l) => l.map((x, j) => (j === i ? { ...x, ...more } : x)));
  const add = () => setParts((l) => { let n = l.length + 1; while (l.some((x) => x.id === `part${n}`)) n++; return [...l, { id: `part${n}`, name: t('settings.newPart'), command: '', port: true }]; });
  return (
    <Section title={t('settings.parts')} description={t('settings.partsBody', { stack: stackOf(p) || t('settings.noStack') })} actions={<Button busy={again.busy} onClick={() => again.run({ project: p.id, detected: true })}>{t('settings.detect')}</Button>}>
      {unsure && <div className="mb-3"><p className="mb-2">{again.fault?.message}</p><Guesses busy={save.busy} guesses={unsure.flatMap((a) => [a, ...a.others])} onChoose={(g) => { again.clear(); void save.run({ project: p.id, language: g.language, framework: g.framework, parts: g.parts.map(plain) }); }} /></div>}
      {again.fault && !unsure && <Notice tone="danger" title={again.fault.message}>{again.fault.next}</Notice>}
      {isUp(p) && <Notice>{t('settings.stopFirst')}</Notice>}
      <Form submit={t('settings.saveParts')} busy={save.busy} fault={save.fault} onSubmit={() => save.run({ project: p.id, parts })} {...(changed && { onCancel: () => setParts(first), cancel: t('settings.discard') })}>
        {parts.map((x, i) => (
          <fieldset key={x.id} className="flex flex-col gap-3 rounded-md border border-line p-3">
            <legend className="px-1 font-semibold">{x.name}</legend>
            <div className="grid gap-3 @min-[560px]:grid-cols-2">
              <Field label={t('settings.partName')} required><TextInput value={x.name} onChange={(name) => put(i, { name })} /></Field>
              <Field label={t('settings.dir')} hint={t('settings.dirHint')}><TextInput mono value={x.dir ?? ''} onChange={(dir) => put(i, { dir })} /></Field>
            </div>
            {x.kind === 'static' ? <p className="text-soft">{t('create.static')}</p> : <Field label={t('settings.command')} hint={t('settings.commandHint')} required><TextInput mono value={x.command} onChange={(command) => put(i, { command })} /></Field>}
            <Checkbox checked={x.port} onChange={(port) => put(i, { port })} label={t('settings.listens')} />
            <div className="grid gap-3 @min-[560px]:grid-cols-2">
              {x.port && <Field label={t('settings.health')} hint={t('settings.healthHint')} check={() => (x.health && !x.health.startsWith('/') ? t('settings.healthWrong') : null)}><TextInput mono value={x.health ?? ''} onChange={(health) => put(i, { health })} /></Field>}
              <Field label={t('settings.memory')} hint={t('settings.memoryHint')}><NumberInput value={x.memoryMB ?? null} min={64} max={65536} onChange={(n) => put(i, { memoryMB: n ?? undefined })} /></Field>
            </div>
            <div><Button small icon={Trash2} onClick={() => setParts((l) => l.filter((_, j) => j !== i))}>{t('settings.removePart', { name: x.name })}</Button></div>
          </fieldset>
        ))}
        <div><Button icon={Plus} onClick={add}>{t('settings.addPart')}</Button></div>
      </Form>
    </Section>
  );
}

function Ports({ p }: { p: Project }) {
  const t = useT('prj');
  const [at, setAt] = useState<{ part: string; name: string; port: number }>();
  if (!p.ports.length) return null;
  return (
    <Section title={t('settings.ports')} description={t('settings.portsBody')}>
      <ul className="flex flex-col divide-y divide-line">
        {p.ports.map((x) => (
          <li key={x.part} className="flex flex-wrap items-center gap-3 py-1.5">
            <strong className="font-mono">{x.port}</strong><span className="min-w-0 flex-1 truncate">{x.name}</span>
            {x.actual && x.actual !== x.port && <Badge tone="warning">{t('settings.actual', { port: String(x.actual) })}</Badge>}
            {can('ports.read') && <Button small variant="quiet" onClick={() => openApp('previews', { project: p.id })}>{t('settings.who')}</Button>}
            <Button small onClick={() => setAt(x)}>{t('settings.changePort')}</Button>
          </li>
        ))}
      </ul>
      {at && <PortDialog p={p} at={at} onClose={() => setAt(undefined)} />}
    </Section>
  );
}

function PortDialog({ p, at, onClose }: { p: Project; at: { part: string; name: string; port: number }; onClose: () => void }) {
  const t = useT('prj');
  const [port, setPort] = useState<number | null>(at.port);
  const set = useAction<{ project: string; part: string; port: number }, { port: number; restart: boolean }>('projects.ports.set', {
    faults: 'inline', onDone: onClose, done: (o) => t(o.restart ? 'settings.portLater' : 'settings.portSet', { port: String(o.port) }), undo: (_, i) => ({ action: 'projects.ports.set', input: { ...i, port: at.port } }),
  });
  return (
    <Dialog open size="small" onClose={onClose} title={t('settings.portOf', { name: at.name })}>
      <Form submit={t('settings.savePort')} busy={set.busy} fault={set.fault} onCancel={onClose} onSubmit={() => set.run({ project: p.id, part: at.part, port: port ?? 0 })}>
        <Field label={t('settings.port')} hint={t('settings.portHint')} required><NumberInput autoFocus value={port} min={1024} max={65535} onChange={setPort} /></Field>
        <div><Button small onClick={() => set.run({ project: p.id, part: at.part, port: 0 })}>{t('settings.anyPort')}</Button></div>
      </Form>
    </Dialog>
  );
}
