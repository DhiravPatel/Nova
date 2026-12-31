import { ArrowLeft, DatabaseBackup, FolderKanban } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useRun, useWish, type Job } from '@/sdk';
import { Button, Checkbox, Choice, Field, Form, JobProgress, Notice, NumberInput, Page, Select, TextInput, Toolbar, View } from '@/ui';
import { LabelField, ProjectField } from './Overview.tsx';
import type { Installed, Kind, Label, Offer, Overview } from './types.ts';
import { has, kindName, useParams } from './work.tsx';

export function InstallPage({ o }: { o: Overview }) {
  const t = useT('dbs');
  const { go } = useParams();
  const offer = useWish<Offer>('databases.offer', {});
  return (
    <Page padded toolbar={<Toolbar label={t('install.title')}><Button icon={ArrowLeft} onClick={() => go({})}>{t('back')}</Button><h1 className="font-semibold">{t('install.title')}</h1></Toolbar>}>
      <div className="mx-auto max-w-2xl"><View state={offer} skeleton="text" isEmpty={(d) => !d.kinds.length} empty={{ title: t('install.nothing'), body: t('install.nothingBody') }}>{(d) => <Fields d={d} o={o} />}</View></div>
    </Page>
  );
}

const variableOf = (k: Kind) => (k === 'redis' || k === 'valkey' ? 'REDIS_URL' : k === 'mongodb' ? 'MONGODB_URL' : 'DATABASE_URL');

function Fields({ d, o }: { d: Offer; o: Overview }) {
  const t = useT('dbs');
  const { go } = useParams();
  const [kind, setKind] = useState<Kind>(d.kinds[0]!.kind);
  const k = d.kinds.find((x) => x.kind === kind)!;
  const best = (x: Offer['kinds'][number]) => (x.versions.find((v) => !v.ending) ?? x.versions[0])!.version;
  const [version, setVersion] = useState(best(k));
  const container = !!d.engine;
  const service = d.service.includes(kind);
  const [asked, setHow] = useState<'container' | 'service'>(container ? 'container' : 'service');
  const how = asked === 'service' && service ? 'service' : container ? 'container' : 'service';
  const [size, setSize] = useState<'small' | 'normal' | 'large'>(d.totalMB < 2500 ? 'small' : d.totalMB > 12_000 ? 'large' : 'normal');
  const [name, setName] = useState('');
  const [project, setProject] = useState('');
  const [variable, setVariable] = useState<string>();
  const [env, setEnv] = useState('development');
  const [port, setPort] = useState<number | null>(null);
  const [extensions, setExtensions] = useState<string[]>([]);
  const [label, setLabel] = useState<Label>('production');
  const [out, setOut] = useState<{ made: Installed; job: Job }>();
  const run = useRun<Record<string, unknown>, Installed>('databases.install', (made, job) => setOut({ made, job }));
  const tight = d.freeMB < k.needsMB;
  if (out) {
    return (
      <div className="flex flex-col gap-4">
        <Notice tone="success" title={t('install.done', { name })}>{out.made.variable ? t('install.doneVariable', { variable: out.made.variable }) : t(out.made.connection ? 'install.doneBody' : 'install.doneAlone')}</Notice>
        {out.made.notes.includes('not-stored') && <Notice tone="warning">{t('install.notStored')}</Notice>}
        {out.made.notes.filter((n) => n.startsWith('extension:')).map((n) => <Notice key={n} tone="warning">{t('install.noExtension', { name: n.slice(10) })}</Notice>)}
        {out.made.connection && <Notice tone="warning" title={t('install.backup')} action={has('backups') && can('backups.manage') ? { label: t('install.backupVerb'), icon: DatabaseBackup, run: () => openApp('backups', { start: undefined, plan: undefined, tab: undefined, copy: undefined, file: undefined }) } : undefined}>{t('install.backupBody')}</Notice>}
        <div className="flex flex-wrap gap-2">{out.made.connection ? <Button variant="primary" onClick={() => go({ db: out.made.connection })}>{t('install.show')}</Button> : <Button variant="primary" onClick={() => go({})}>{t('home.all')}</Button>}{project && has('projects') && <Button icon={FolderKanban} onClick={() => openApp('projects', { project })}>{t('install.project')}</Button>}</div>
      </div>
    );
  }
  if (run.job) return <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div>;
  if (!container && !d.service.length) return <Notice tone="warning" title={t('install.noWay')}>{t('install.noWayBody')}</Notice>;
  return (
    <Form submit={t('install.verb', { kind: k.name || kindName(t, kind) })} busy={run.busy} fault={run.fault} onCancel={() => go({})}
      onSubmit={() => run.go({ kind, version, how, name: name.trim(), size, extensions, ...(project && { project, env, variable: (variable ?? variableOf(kind)).trim() }), label, ...(port && { port }) })}>
      <Field label={t('install.kind')} required><Select<Kind> label={t('install.kind')} value={kind} onChange={(v) => { setKind(v); setVersion(best(d.kinds.find((x) => x.kind === v)!)); setExtensions([]); }} options={d.kinds.map((x) => ({ value: x.kind, label: x.name || kindName(t, x.kind) }))} /></Field>
      <Field label={t('install.version')} required><Select label={t('install.version')} value={version} onChange={setVersion} options={k.versions.map((v) => ({ value: v.version, label: v.version, hint: v.until ? t(v.ending ? 'support.endingUntil' : 'support.supportedUntil', { date: format.date(v.until) }) : v.ending ? t('support.ending') : undefined }))} /></Field>
      <Field label={t('install.how')} required hint={<p>{t('install.compare1')} {t('install.compare2')} {t('install.compare3')}</p>}>
        <Choice label={t('install.how')} value={how} onChange={setHow} options={[...(container ? [{ value: 'container' as const, label: t('install.container'), hint: t('install.containerHint') }] : []), ...(service ? [{ value: 'service' as const, label: t('install.service'), hint: t('install.serviceHint') }] : [])]} />
      </Field>
      <Field label={t('install.memory')} required><Choice label={t('install.memory')} value={size} onChange={setSize} options={(['small', 'normal', 'large'] as const).map((value) => ({ value, label: t(`install.${value}`), hint: t(`install.${value}Hint`) }))} /></Field>
      <p className="text-soft">{t('install.needs', { need: format.bytes(k.needsMB * 1e6), free: format.bytes(d.freeMB * 1e6), disk: format.bytes(d.freeBytes) })}</p>
      {tight && <Notice tone="warning" title={t('install.tight')}>{t('install.tightBody')}</Notice>}
      {!!d.slowDisk && <Notice tone="warning">{t('install.slowDisk', { speed: format.rate(d.slowDisk) })}</Notice>}
      <Field label={t('install.name')} hint={t('install.nameHint')} required check={() => (!name.trim() || /^[a-z][a-z0-9-]{0,38}[a-z0-9]$/.test(name.trim()) ? null : t('install.nameWrong'))}><TextInput mono value={name} onChange={setName} /></Field>
      {o.projects.length > 0 && <ProjectField o={o} value={project} onChange={setProject} />}
      <LabelField value={label} onChange={setLabel} />
      {project && <Field label={t('account.env')} required><Select label={t('account.env')} value={env} onChange={setEnv} options={(['development', 'test', 'production'] as const).map((value) => ({ value, label: t(`env.${value}`) }))} /></Field>}
      {project && <Field label={t('install.variable')} hint={t('install.variableHint')} required check={() => (/^[A-Za-z_][A-Za-z0-9_]*$/.test((variable ?? variableOf(kind)).trim()) ? null : t('install.variableWrong'))}><TextInput mono value={variable ?? variableOf(kind)} onChange={setVariable} /></Field>}
      {kind === 'postgresql' && d.extensions.length > 0 && <fieldset><legend className="mb-1 font-semibold">{t('install.extensions')}</legend>{d.extensions.map((x) => <Checkbox key={x} label={x} checked={extensions.includes(x)} onChange={(on) => setExtensions(on ? [...extensions, x] : extensions.filter((y) => y !== x))} />)}</fieldset>}
      <Field label={t('install.port')} hint={t('install.portHint')}><NumberInput value={port} onChange={setPort} min={1024} max={65535} /></Field>
      <Notice>{t('install.inside')}</Notice>
    </Form>
  );
}
