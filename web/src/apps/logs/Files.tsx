import { FileSearch, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWindow, useWish } from '@/sdk';
import { Badge, Button, CodeBlock, Dialog, Field, Form, KeyValue, Notice, NumberInput, Page, Section, Select, Table, TextInput, Time, Toolbar, View } from '@/ui';
import type { Added, All, Candidate, Listed, Look } from './types.ts';

const lists = ['logs.list', 'logs.files.find', 'logs.storage'];

/** Files that programs write by themselves (LOG-07). */
export function Files() {
  const t = useT('log');
  const { params, setParams } = useWindow();
  const all = useWish<All>('logs.list', {}, { keep: true, on: 'log.*' });
  const found = useWish<{ files: Candidate[] }>('logs.files.find');
  const [path, setPath] = useState<string | null>(typeof params.add === 'string' ? params.add : null);
  const [edit, setEdit] = useState<Listed>();
  const remove = useAction<{ id: string }, Added>('logs.files.remove', { invalidate: lists, done: (a) => t('files.removed', { name: a.name }), undo: (a) => ({ action: 'logs.files.restore', input: { id: a.id } }) });
  const id = (s: Listed) => s.key.slice(s.key.indexOf(':') + 1);
  return (
    <Page toolbar={<Toolbar label={t('tab.files')}><Button icon={Plus} onClick={() => setPath('')}>{t('files.add')}</Button></Toolbar>}>
      <div className="p-(--pad)">
        <Section title={t('files.have')}>
          <View state={all} isEmpty={(d) => !d.sources.some((s) => s.kind === 'added')} empty={{ title: t('files.none'), body: t('files.noneBody') }}>
            {(d) => <div className="h-60"><Table<Listed> label={t('files.have')} rows={d.sources.filter((s) => s.kind === 'added')} rowKey={(s) => s.key} fileName={false} onOpen={(s) => setParams({ view: undefined, sources: [s.key] })}
              menu={(rows) => [...(rows.length === 1 ? [{ label: t('files.change'), icon: Pencil, run: () => setEdit(rows[0]) }] : []), { label: t('files.remove'), icon: Trash2, danger: true, run: async () => { for (const r of rows) await remove.run({ id: id(r) }); } }]}
              columns={[
                { id: 'name', header: t('views.name'), value: (s) => s.name, cell: (s) => <span className="flex items-center gap-2"><span className="truncate">{s.name}</span>{s.helper && <Badge>{t('files.helper')}</Badge>}</span> },
                { id: 'path', header: t('files.path'), value: (s) => s.path, mono: true }, { id: 'project', header: t('files.project'), value: (s) => s.projectName ?? '', width: 140, hideBelow: 620 },
              ]} /></div>}
          </View>
        </Section>
        <Section title={t('files.found')} description={t('files.foundBody')}>
          <View state={found} isEmpty={(d) => !d.files.length} empty={{ icon: FileSearch, title: t('files.nothing'), body: t('files.nothingBody') }}>
            {(d) => <div className="h-80"><Table<Candidate> label={t('files.found')} rows={d.files} rowKey={(f) => f.path} fileName={false} onOpen={(f) => !f.added && setPath(f.path)}
              menu={(rows) => (rows.length !== 1 ? [] : [{ label: t('files.add'), icon: Plus, disabledReason: rows[0]!.added ? t('files.already') : undefined, run: () => setPath(rows[0]!.path) }])}
              columns={[
                { id: 'path', header: t('files.path'), value: (f) => f.path, mono: true },
                { id: 'state', header: t('errors.state'), value: (f) => t(f.added ? 'files.already' : f.growing ? 'files.growing' : 'files.still'), cell: (f) => (f.added ? <Badge tone="success">{t('files.already')}</Badge> : f.growing ? <Badge tone="info">{t('files.growing')}</Badge> : null), width: 130 },
                { id: 'program', header: t('files.program'), value: (f) => f.program ?? '', width: 130, hideBelow: 620 },
                { id: 'size', header: t('storage.size'), value: (f) => f.size, cell: (f) => format.bytes(f.size), width: 90, align: 'end' },
                { id: 'mod', header: t('files.mod'), value: (f) => f.mod, cell: (f) => <Time at={f.mod / 1e6} />, width: 120, hideBelow: 520 },
              ]} /></div>}
          </View>
        </Section>
      </div>
      {path !== null && <Add path={path} projects={all.data?.projects ?? []} onClose={() => { setPath(null); if (params.add) setParams({ add: undefined }, { replace: true }); }} />}
      {edit && <Change s={edit} id={id(edit)} projects={all.data?.projects ?? []} onClose={() => setEdit(undefined)} />}
    </Page>
  );
}

function Add({ path: first, projects, onClose }: { path: string; projects: { id: string; name: string }[]; onClose: () => void }) {
  const t = useT('log');
  const [path, setPath] = useState(first);
  const [look, setLook] = useState<Look & { path: string }>();
  const ask = useAction<{ path: string; helper?: boolean }, Look>('logs.files.look', { faults: 'inline', onDone: (l, i) => setLook({ ...l, path: i.path }) });
  return (
    <Dialog open sticky onClose={onClose} title={t('files.add')} description={t('files.addBody')}>
      {look ? <Details look={look} projects={projects} onBack={() => setLook(undefined)} onClose={onClose} /> : (
        <Form submit={t('files.look')} busy={ask.busy} fault={ask.fault?.data?.helper ? null : ask.fault} onCancel={onClose} onSubmit={() => ask.run({ path: path.trim() })}>
          <Field label={t('files.path')} hint={t('files.pathHint')} required check={() => (path && !path.startsWith('/') ? t('files.pathWrong') : null)}><TextInput mono autoFocus value={path} onChange={(v) => { setPath(v); ask.clear(); }} /></Field>
          {!!ask.fault?.data?.helper && <Notice tone="warning" title={ask.fault.message} action={{ label: t('files.throughHelper'), run: () => ask.run({ path: path.trim(), helper: true }) }}>{ask.fault.next}</Notice>}
        </Form>
      )}
    </Dialog>
  );
}

function Details({ look, projects, onBack, onClose }: { look: Look & { path: string }; projects: { id: string; name: string }[]; onBack: () => void; onClose: () => void }) {
  const t = useT('log');
  const [name, setName] = useState(look.name);
  const [project, setProject] = useState(look.project ?? '');
  const [age, setAge] = useState<number | null>(look.age ?? null);
  const choices = look.project && !projects.some((p) => p.id === look.project) ? [...projects, { id: look.project, name: look.projectName ?? look.project }] : projects;
  const many = look.path.split('/').at(-1)!.includes('*');
  const add = useAction<Record<string, unknown>, Added>('logs.files.add', { faults: 'inline', invalidate: lists, done: (a) => t('files.added', { name: a.name }), undo: (a) => ({ action: 'logs.files.remove', input: { id: a.id } }), onDone: onClose });
  return (
    <Form submit={t('files.add')} busy={add.busy} fault={add.fault} cancel={t('files.again')} onCancel={onBack} onSubmit={() => add.run({ path: look.path, name: name.trim(), project, helper: look.helper, ...(many && age && { age }) })}>
      <KeyValue items={[{ label: t('files.path'), value: <span className="font-mono text-small">{look.path}</span> }, { label: t('storage.size'), value: look.files > 1 ? t('files.sizeOf', { size: format.bytes(look.size), count: look.files }) : format.bytes(look.size) }, { label: t('format.choose'), value: t('format.fits', { name: t(`format.is.${look.format || 'plain'}`), fits: look.fits, of: look.of }) }]} />
      {look.helper && <Notice>{t('files.helperBody')}</Notice>}
      {look.large && <Notice tone="warning" title={t('files.large')}>{t('files.largeBody')}</Notice>}
      {!look.zoned && look.of > 0 && <Notice tone="warning" title={t('noZone')}>{t('files.zoneLater')}</Notice>}
      {look.sample.length > 0 && <CodeBlock label={t('files.sample')} text={look.sample.join('\n')} maxHeight="8rem" />}
      <Field label={t('views.name')} required><TextInput value={name} onChange={setName} maxLength={80} /></Field>
      <Field label={t('files.project')} hint={t('files.projectHint')}><Select value={project} onChange={setProject} options={[{ value: '', label: t('files.noProject') }, ...choices.map((p) => ({ value: p.id, label: p.name }))]} /></Field>
      {many && <Field label={t('files.age')} hint={t('files.ageHint')}><NumberInput min={1} max={3650} value={age} onChange={setAge} unit={t('days')} /></Field>}
    </Form>
  );
}

function Change({ s, id, projects, onClose }: { s: Listed; id: string; projects: { id: string; name: string }[]; onClose: () => void }) {
  const t = useT('log');
  const [name, setName] = useState(s.name);
  const [project, setProject] = useState(s.project ?? '');
  const [age, setAge] = useState<number | null>(s.age ?? null);
  const save = useAction<Record<string, unknown>>('logs.files.change', { faults: 'inline', invalidate: lists, done: () => t('files.changed', { name }), undo: () => ({ action: 'logs.files.change', input: { id, name: s.name, project: s.project ?? '', age: s.age ?? 0 } }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('files.change')}>
      <Form submit={t('files.changeGo')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ id, name: name.trim(), project, age: age ?? 0 })}>
        <Field label={t('views.name')} required><TextInput autoFocus value={name} onChange={setName} maxLength={80} /></Field>
        <Field label={t('files.project')} hint={t('files.projectHint')}><Select value={project} onChange={setProject} options={[{ value: '', label: t('files.noProject') }, ...projects.map((p) => ({ value: p.id, label: p.name }))]} /></Field>
        {s.path?.split('/').at(-1)?.includes('*') && <Field label={t('files.age')} hint={t('files.ageHint')}><NumberInput min={1} max={3650} value={age} onChange={setAge} unit={t('days')} /></Field>}
      </Form>
    </Dialog>
  );
}
