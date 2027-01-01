import { Activity, Calculator, History, KeyRound, RefreshCw } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useStream, useWish } from '@/sdk';
import { Button, Code, CopyButton, Dialog, FaultNotice, Field, KeyValue, Notice, Progress, Section, Select, TextInput, Time, View } from '@/ui';
import { display } from './names.ts';
import type { Measured, Properties, Sizing, Summing } from './types.ts';
import { has, name, programs, type Task } from './work.tsx';

/** Everything about one item, or the sum of several (FIL-14). */
export function FactsDialog({ paths, open, onClose }: { paths: string[]; open: (t: Task) => void; onClose: () => void }) {
  return paths.length === 1 ? <One path={paths[0]!} open={open} onClose={onClose} /> : <Many paths={paths} open={open} onClose={onClose} />;
}

function Many({ paths, open, onClose }: { paths: string[]; open: (t: Task) => void; onClose: () => void }) {
  const t = useT('fil');
  const m = useWish<Measured>('files.measure', { paths });
  return (
    <Dialog open onClose={onClose} title={t('facts.titleMany', { count: paths.length })} footer={can('files.permissions') && <Button icon={KeyRound} onClick={() => open({ is: 'rights', paths })}>{t('do.rights')}</Button>}>
      <View state={m} skeleton="text">{(x) => <KeyValue items={[
        { label: t('facts.content'), value: t(x.partial ? 'facts.atLeast' : 'facts.holds', { files: x.files, folders: x.folders }) },
        { label: t('size'), value: `${format.bytes(x.bytes)} (${format.exactBytes(x.bytes)})` },
        { label: t('facts.used'), value: format.bytes(x.used) },
        ...(x.openBy.length ? [{ label: t('facts.openBy'), value: programs(x) }] : []),
      ]} />}</View>
    </Dialog>
  );
}

function One({ path, open, onClose }: { path: string; open: (t: Task) => void; onClose: () => void }) {
  const t = useT('fil');
  const facts = useWish<Properties>('files.stat', { path }, { on: ['file.*'] });
  return (
    <Dialog open onClose={onClose} size="large" title={t('facts.title', { name: name(path) })}>
      <View state={facts} skeleton="text">
        {(x) => {
          const folder = x.kind === 'folder';
          return (
            <div className="flex flex-col gap-4">
              <KeyValue items={[
                { label: t('path.label'), value: <Code>{display(x.path)}</Code>, copy: display(x.path) },
                ...(x.real !== x.path ? [{ label: t('facts.real'), value: <Code>{display(x.real)}</Code> }] : []),
                { label: t('kind'), value: t(`kinds.${x.kind}`) },
                ...(folder ? [{ label: t('size'), value: <FolderSize path={path} /> }] : [
                  { label: t('size'), value: `${format.bytes(x.size)} (${format.exactBytes(x.size)})` },
                  { label: t('facts.used'), value: x.used < x.size * 0.9 ? t('facts.thin', { used: format.bytes(x.used) }) : format.bytes(x.used) },
                ]),
                { label: t('changed'), value: format.exact(x.modifiedAt) },
                { label: t('owner'), value: `${x.owner} · ${x.group}` },
                { label: t('mode'), value: <span className="inline-flex flex-wrap items-center gap-2"><Code>{x.mode}</Code>{can('files.permissions') && <Button small icon={KeyRound} onClick={() => open({ is: 'rights', paths: [path] })}>{t('do.rights')}</Button>}</span> },
                ...(x.target ? [{ label: t('target'), value: <Code>{display(x.target)}</Code> }] : []),
                ...(!folder && x.links > 1 ? [{ label: t('facts.links'), value: t('facts.linksNote', { count: x.links }) }] : []),
                ...(x.disk ? [{ label: t('facts.disk'), value: t('disk.free', { free: format.bytes(x.disk.free), total: format.bytes(x.disk.total) }) + ` · ${x.disk.type}` }] : []),
              ]} />
              <Section title={t('facts.openBy')}>
                {x.openBy.length
                  ? <ul>{x.openBy.map((p) => <li key={p.pid} className="flex flex-wrap items-center gap-2 py-1"><span className="font-semibold">{p.name}</span><span className="text-small text-soft">{t('facts.number', { pid: p.pid })}</span>{has('monitor') && can('processes.read') && <Button small icon={Activity} onClick={() => openApp('monitor', { tab: 'programs', view: 'list', show: 'all', search: p.name })}>{t('facts.program')}</Button>}</li>)}</ul>
                  : <p className="text-soft">{t('facts.notOpen')}</p>}
              </Section>
              {x.kind === 'file' && <Sums path={path} version={x.version} />}
              {has('backups') && can('backups.read') && <div><Button icon={History} onClick={() => openApp('backups', { file: path, copy: undefined, kind: undefined, part: undefined, path: undefined, plan: undefined, project: undefined, start: undefined })}>{t('do.versions')}</Button></div>}
            </div>
          );
        }}
      </View>
    </Dialog>
  );
}

/** Counted in the background and kept with its time. */
function FolderSize({ path }: { path: string }) {
  const t = useT('fil');
  const [again, setAgain] = useState(0);
  const [now, setNow] = useState<Sizing | null>(null);
  const s = useStream<Sizing>('files.size', { path, ...(again ? { again: true } : {}) }, setNow, { enabled: !now?.done });
  if (s.fault) return <span className="text-danger">{s.fault.message}</span>;
  if (!now) return <span role="status">{t('facts.counting')}</span>;
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span role="status">{format.bytes(now.bytes)} · {t('facts.holds', { files: now.files, folders: now.folders })}{now.done ? '' : ` · ${t('facts.counting')}`}</span>
      {now.used < now.bytes * 0.9 && <span className="text-soft">{t('facts.thin', { used: format.bytes(now.used) })}</span>}
      {now.unread > 0 && <span className="text-soft">{t('facts.unread', { count: now.unread })}</span>}
      {now.mounts > 0 && <span className="text-soft">{t('facts.mounts', { count: now.mounts })}</span>}
      {now.done && <><span className="text-small text-soft">{t('facts.counted')} <Time at={now.at} /></span><Button small variant="quiet" icon={RefreshCw} onClick={() => { setNow(null); setAgain((n) => n + 1); }}>{t('facts.again')}</Button></>}
    </span>
  );
}

const kinds = { sha256: 'SHA-256', sha512: 'SHA-512', sha384: 'SHA-384', sha1: 'SHA-1', md5: 'MD5' } as const;
/** sha256sum writes the name behind the sum, and some pages write "sha256:" before it. */
const plain = (s: string) => s.trim().toLowerCase().replace(/^[a-z0-9-]+:\s*/, '').split(/\s+/)[0] ?? '';

function Sums({ path, version }: { path: string; version: string }) {
  const t = useT('fil');
  const [kind, setKind] = useState<keyof typeof kinds>('sha256');
  const [run, setRun] = useState(0);
  const [now, setNow] = useState<Summing | null>(null);
  const [expected, setExpected] = useState('');
  const s = useStream<Summing>('files.checksum', { path, kinds: [kind] }, setNow, { enabled: run > 0 && !now?.sums });
  const reset = () => { setRun(0); setNow(null); };
  // A sum belongs to the content that was read.
  const [of, setOf] = useState(version);
  if (of !== version) { setOf(version); reset(); }
  const sum = now?.sums?.[kind];
  const want = plain(expected);
  return (
    <Section title={t('sum.title')} description={t('sum.note')}>
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-end gap-3">
          <Field label={t('sum.kind')} required><Select value={kind} onChange={(k) => { setKind(k); reset(); }} options={Object.entries(kinds).map(([value, label]) => ({ value: value as keyof typeof kinds, label, hint: value === 'sha1' || value === 'md5' ? t('sum.weak') : undefined }))} /></Field>
          {!run && <Button icon={Calculator} onClick={() => setRun(1)}>{t('sum.compute')}</Button>}
        </div>
        {run > 0 && !sum && !s.fault && <><Progress label={t('sum.computing')} done={now?.done} total={now?.total} step={t('sum.computing')} /><div><Button small onClick={reset}>{t('sum.stop')}</Button></div></>}
        {s.fault && <FaultNotice fault={s.fault} retry={() => { reset(); setRun(1); }} />}
        {sum && <p className="flex items-center gap-2"><span className="min-w-0 font-mono text-small [overflow-wrap:anywhere]">{sum}</span><CopyButton text={sum} label={t('sum.copy')} /></p>}
        <Field label={t('sum.expected')} hint={t('sum.expectedHint')}><TextInput mono value={expected} onChange={(v) => { setExpected(v); if (v.trim() && !run) setRun(1); }} /></Field>
        {sum && want && (sum.toLowerCase() === want ? <Notice tone="success" title={t('sum.same')} /> : <Notice tone="danger" title={t('sum.differs')}>{want.length === sum.length ? t('sum.differsNote') : t('sum.length', { kind: kinds[kind] })}</Notice>)}
      </div>
    </Section>
  );
}
