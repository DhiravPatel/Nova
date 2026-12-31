import { ArrowRight, DatabaseZap, Plug, Plus, RefreshCw, ShieldAlert, Trash2, UserPlus } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useWindow } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Card, Checkbox, Choice, Dialog, Field, Form, List, Notice, Page, SearchInput, Section, Select, State, Table, TextInput, Time, Toolbar, type MenuItem } from '@/ui';
import { RemoveDialog } from './Settings.tsx';
import type { Connection, Found, Label, Overview } from './types.ts';
import { has, kindName, LabelMark, readable, StateMark, SupportMark, useParams } from './work.tsx';

/** Everything on one page: what is dangerous first, then the connected ones, then what was found. */
export function Home({ o }: { o: Overview }) {
  const t = useT('dbs');
  const { go, p } = useParams();
  const { phone } = useWindow();
  const [text, setText] = useState('');
  const look = useAction<Record<string, never>, { found: Found[]; partial: string[] }>('databases.find', { invalidate: 'databases.overview', done: (r) => t('find.done', { count: r.found.length }) });
  const [looked, setMissing] = useState<string[]>();
  const missing = looked ?? o.partial;
  const [remove, setRemove] = useState<Found>();
  const clean = useAction<{ installed: string; name: string; data: true }>('databases.remove', { invalidate: 'databases.overview', done: (_, i) => t('left.done', { name: i.name }), ask: (i) => ({ title: t('left.ask', { name: i.name }), body: t('left.askBody'), verb: t('left.verb'), keep: t('left.keep'), danger: true }) });
  const forget = useAction<{ connection: string }>('databases.forget', { invalidate: 'databases.overview', done: () => t('forget.done'), undo: (_, i) => ({ action: 'databases.forget.back', input: i }) });
  const words = text.trim().toLowerCase();
  const fits = (...s: string[]) => s.join(' ').toLowerCase().includes(words);
  const connections = o.connections.filter((c) => fits(c.name, kindName(t, c.kind), c.projectName, t(`label.${c.label}`), c.host, c.database))
    .sort((a, b) => urgency(a) - urgency(b));
  const found = o.found.filter((f) => !f.connection && fits(f.name, kindName(t, f.kind), f.projectName, f.path ?? ''));
  const nothing = !o.connections.length && !o.found.length && !o.left.length;
  const open = o.found.filter((f) => f.open);
  const search = () => void look.run({}).then((r) => r && setMissing(r.partial));
  const load = (c: Connection) => (c.load ? t('home.load', { used: c.load.connections, max: c.load.max }) : '');
  const menu = ([c]: Connection[]): MenuItem[] => (!c ? [] : [
    { label: t('home.open'), run: () => go({ db: c.id }) },
    ...(can('databases.connect') && c.via === 'network' ? [{ label: t('connect.edit'), run: () => go({ connect: true, edit: c.id }) }, { label: t('forget.verb'), run: () => forget.run({ connection: c.id }) }] : []),
  ]);
  const page = p.admit ? o.found.find((f) => f.id === p.admit) : undefined;
  return (
    <Page padded toolbar={
      <Toolbar label={t('app.title')}>
        {can('databases.connect') && <Button icon={Plug} variant="primary" onClick={() => go({ connect: true })}>{t('connect.open')}</Button>}
        {can('databases.create') && <Button icon={Plus} onClick={() => go({ install: true })}>{t('install.open')}</Button>}
        <Button icon={RefreshCw} variant="quiet" busy={look.busy} onClick={search}>{t('find.verb')}</Button>
        <Toolbar.Space />
        {!nothing && <SearchInput label={t('home.search')} value={text} onChange={setText} />}
      </Toolbar>
    }>
      <div className="mb-6 flex flex-col gap-3 empty:hidden">
        {open.map((f) => (
          <Notice key={f.id} tone="danger" title={t('internet.title', { name: display(f.name) })} action={f.connection ? { label: t('internet.close'), icon: ShieldAlert, run: () => go({ db: f.connection, tab: 'home' }) } : f.container && has('containers') ? { label: t('internet.container'), icon: ShieldAlert, run: () => openApp('containers', { container: f.container }) } : undefined}>
            {t('internet.body', { port: String(f.port) })} {!f.connection && t(f.container ? 'internet.howContainer' : 'internet.howService')}
          </Notice>
        ))}
        {missing.length > 0 && <Notice tone="warning" title={t('find.partial', { list: format.list(missing.map((m) => (t.has(`where.${m}`) ? t(`where.${m}`) : m))) })} action={{ label: t('find.again'), run: search }} />}
      </div>
      {nothing ? (
        <div className="py-10 text-center">
          <DatabaseZap size={28} aria-hidden strokeWidth={1.25} className="mx-auto mb-3 text-soft" />
          <h2 className="text-title font-semibold">{t('home.empty')}</h2>
          <p className="mt-1 text-soft">{t('home.emptyBody')}</p>
        </div>
      ) : words && !connections.length && !found.length ? (
        <div className="py-10 text-center"><h2 className="mb-3 text-title font-semibold">{t('home.noMatch')}</h2><Button onClick={() => setText('')}>{t('home.clear')}</Button></div>
      ) : (
        <>
          {(connections.length > 0 || !words) && (
            <Section title={t('home.connected')}>
              {!connections.length ? <p className="text-soft">{t('home.noneConnected')}</p> : phone ? (
                <div className="grid gap-3">{connections.map((c) => (
                  <Card key={c.id} title={display(c.name)} onOpen={() => go({ db: c.id })}>
                    <div className="flex flex-wrap items-center gap-3"><StateMark c={c} /><LabelMark label={c.label} /></div>
                    <p className="text-soft">{c.lastBackup ? <>{t('home.backup')} <Time at={c.lastBackup} /></> : c.copied && !c.restored && t('home.noBackup')}</p>
                  </Card>
                ))}</div>
              ) : (
                <div style={{ height: Math.min(520, 74 + connections.length * 40) }}>
                  <Table<Connection> label={t('home.connected')} rows={connections} rowKey={(c) => c.id} onOpen={(c) => go({ db: c.id })} menu={menu} fileName="databases" summary={t('home.count', { count: connections.length })} columns={[
                    { id: 'name', header: t('col.name'), value: (c) => c.name, cell: (c) => <span className="flex items-center gap-2"><strong className="truncate">{display(c.name)}</strong>{c.restored && <Badge tone="info">{t('restore.marked')}</Badge>}</span> },
                    { id: 'state', header: t('col.state'), value: (c) => c.state, width: 145, cell: (c) => <StateMark c={c} /> },
                    { id: 'label', header: t('col.label'), value: (c) => t(`label.${c.label}`), width: 120, cell: (c) => <LabelMark label={c.label} /> },
                    { id: 'kind', header: t('col.kind'), value: (c) => `${kindName(t, c.kind)} ${c.version}`, width: 150 },
                    { id: 'size', header: t('col.size'), value: (c) => (c.bytes < 0 ? null : c.bytes), width: 90, align: 'end', hideBelow: 620, cell: (c) => (c.bytes < 0 ? '–' : format.bytes(c.bytes)) },
                    { id: 'load', header: t('col.load'), value: (c) => (c.load ? c.load.connections / c.load.max : null), width: 130, hideBelow: 1180, cell: (c) => load(c) || '–' },
                    { id: 'backup', header: t('col.backup'), value: (c) => c.lastBackup, width: 130, hideBelow: 720, cell: (c) => (c.lastBackup ? <Time at={c.lastBackup} /> : !c.copied || c.restored ? '–' : <State tone="warning">{t('home.never')}</State>) },
                    { id: 'support', header: t('col.support'), value: (c) => c.support, width: 230, hideBelow: 900, cell: (c) => <SupportMark support={c.support} until={c.supportUntil} /> },
                  ]} />
                </div>
              )}
            </Section>
          )}
          {found.length > 0 && (
            <Section title={t('home.found')} description={t('home.foundBody')}>
              <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,19rem),1fr))] gap-3">{found.map((f) => <li key={f.id}><FoundCard f={f} onRemove={() => setRemove(f)} /></li>)}</ul>
            </Section>
          )}
        </>
      )}
      {!words && o.left.length > 0 && can('databases.create') && (
        <Section title={t('left.title')} description={t('left.body')}>
          <List label={t('left.title')} items={o.left} itemKey={(l) => l.installed} render={(l) => <div className="flex flex-wrap items-center gap-3"><strong>{display(l.name)}</strong><span className="text-soft">{kindName(t, l.kind)} · <Time at={l.at} /></span><span className="ml-auto"><Button small icon={Trash2} busy={clean.busy} onClick={() => clean.run({ installed: l.installed, name: l.name, data: true })}>{t('left.verb')}</Button></span></div>} />
        </Section>
      )}
      {remove && <RemoveDialog what={{ installed: remove.installed! }} name={remove.name} bytes={remove.bytes} onClose={() => setRemove(undefined)} onDone={() => setRemove(undefined)} />}
      {page && <Admit f={page} o={o} onClose={() => go({})} />}
    </Page>
  );
}

/** What needs somebody stands first; otherwise the order of the server stays. */
const urgency = (c: Connection) => (c.state === 'failing' ? 0 : c.stage || c.support === 'ended' ? 1 : c.support === 'ending' ? 2 : 3);

/** NOVA goes in without a password only at services of this server; a container has no such entrance. */
export const mayAdmit = (f: Found) => f.where === 'service' && f.running && readable(f.kind) && can('databases.accounts') && can('databases.connect');

function FoundCard({ f, onRemove }: { f: Found; onRemove: () => void }) {
  const t = useT('dbs');
  const { go } = useParams();
  const file = f.where === 'file';
  const known = f.access.length > 0;
  return (
    <Card title={display(f.name)} actions={f.backupCopy ? <Badge tone="info">{t('home.copyFile')}</Badge> : undefined}>
      <p className="text-soft">{kindName(t, f.kind)} {f.version} · {t(`where.${f.where}`)}{f.projectName && ` · ${f.projectName}`}{f.bytes >= 0 && ` · ${format.bytes(f.bytes)}`}</p>
      {f.path && <p className="font-mono text-small [overflow-wrap:anywhere]">{display(f.path)}</p>}
      {!file && !f.running && <State tone="off">{t('home.stopped')}</State>}
      {!file && <SupportMark support={f.support} until={f.supportUntil} />}
      {f.backupCopy ? <p>{t('home.copyFileBody')}</p> : file || !readable(f.kind) ? null : known ? <p>{t('home.access', { project: f.access[0]!.projectName, name: f.access[0]!.name })}</p> : <p>{t('home.noAccess', { kind: kindName(t, f.kind) })}</p>}
      <div className="mt-auto flex flex-wrap gap-2 pt-1">
        {file && f.kind === 'sqlite' && <Button small icon={ArrowRight} onClick={() => go({ file: f.path })}>{t('home.openFile')}</Button>}
        {!file && readable(f.kind) && can('databases.connect') && <Button small icon={Plug} onClick={() => go({ connect: true, from: f.id })}>{t(known ? 'home.useAccess' : 'home.enterAccess')}</Button>}
        {!file && readable(f.kind) && !known && mayAdmit(f) && <Button small icon={UserPlus} onClick={() => go({ admit: f.id })}>{t('admit.open')}</Button>}
        {f.installed && !readable(f.kind) && can('databases.create') && <Button small icon={Trash2} onClick={onRemove}>{t('remove.verb')}</Button>}
        {!readable(f.kind) && f.container && has('containers') && <Button small icon={ArrowRight} onClick={() => openApp('containers', { container: f.container })}>{t('home.container')}</Button>}
      </div>
    </Card>
  );
}

/** Nobody knows a password any more: an account of its own through the entrance on the server. */
function Admit({ f, o, onClose }: { f: Found; o: Overview; onClose: () => void }) {
  const t = useT('dbs');
  const { go } = useParams();
  const [rights, setRights] = useState<'read' | 'write' | 'admin'>('read');
  const [name, setName] = useState(f.name);
  const [label, setLabel] = useState<Label>('production');
  const [project, setProject] = useState(f.project);
  const [database, setDatabase] = useState('');
  const [sure, setSure] = useState(false);
  const make = useAction<Record<string, unknown>, { connection: Connection }>('databases.admit', {
    faults: 'inline', invalidate: 'databases.overview', done: () => t('connect.done', { name }), onDone: (r) => go({ db: r.connection.id }),
    ask: () => ({ title: t('admit.ask', { name }), body: t('admit.askBody'), verb: t('admit.verb'), keep: t('admit.keep') }),
  });
  return (
    <Dialog open sticky onClose={onClose} title={t('admit.title', { name: display(f.name) })} description={t('admit.body')}>
      <Form submit={t('admit.verb')} busy={make.busy} fault={make.fault} onCancel={onClose} onSubmit={() => make.run({ found: f.id, rights, name: name.trim(), label, ...(project && { project }), ...(database.trim() && { database: database.trim() }) })}>
        <Field label={t('admit.rights')} required><Choice label={t('admit.rights')} value={rights} onChange={setRights} options={(['read', 'write', 'admin'] as const).map((value) => ({ value, label: t(`rights.${value}`), hint: t(`rights.${value}Hint`) }))} /></Field>
        <Field label={t('connect.name')} required><TextInput value={name} onChange={setName} /></Field>
        <Field label={t('connect.database')} hint={t('admit.databaseHint')}><TextInput mono value={database} onChange={setDatabase} /></Field>
        <LabelField value={label} onChange={setLabel} />
        {o.projects.length > 0 && <ProjectField o={o} value={project} onChange={setProject} />}
        {rights === 'admin' && <Field label={t('admit.sure')} required check={() => (sure ? null : t('admit.sureNeeded'))}><Checkbox label={t('admit.sureText')} checked={sure} onChange={setSure} /></Field>}
      </Form>
    </Dialog>
  );
}

export function LabelField({ value, onChange }: { value: Label; onChange: (l: Label) => void }) {
  const t = useT('dbs');
  return <Field label={t('connect.label')} required><Choice label={t('connect.label')} value={value} onChange={onChange} options={(['production', 'test', 'own'] as const).map((v) => ({ value: v, label: t(`label.${v}`), hint: t(`label.${v}Hint`) }))} /></Field>;
}
export function ProjectField({ o, value, onChange }: { o: Overview; value: string; onChange: (p: string) => void }) {
  const t = useT('dbs');
  return <Field label={t('connect.project')} hint={t('connect.projectHint')}><Select label={t('connect.project')} value={value} onChange={onChange} options={[{ value: '', label: t('connect.noProject') }, ...o.projects.map((x) => ({ value: x.id, label: x.name }))]} /></Field>;
}
