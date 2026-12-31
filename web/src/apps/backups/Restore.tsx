import { FolderOpen, FolderKanban, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useRun, useWish } from '@/sdk';
import { baseName, display, folderOf } from '@/shared/names';
import { Button, Checkbox, Choice, Dialog, Disclosure, Field, Form, JobProgress, Notice, TextInput, View } from '@/ui';
import type { Browse, Copy, FilesOut, Kind, Part, ProjectOut } from './types.ts';

/** Brings files back: beside the present ones, instead of them, or into another folder. */
export function RestoreFiles({ copy, kind, id, paths, onClose }: { copy: string; kind: Kind; id: string; paths: string[]; onClose: () => void }) {
  const t = useT('bkp');
  // The moment is named by the server, in its own time; it is what a person confirms.
  const above = paths.length ? folderOf(paths[0]!) : '';
  const state = useWish<Browse>('backups.browse', { copy, kind, id, ...(above && { path: above }) });
  const [how, setHow] = useState<'beside' | 'replace' | 'other'>('beside');
  const [to, setTo] = useState('');
  const [out, setOut] = useState<FilesOut>();
  const run = useRun<Record<string, unknown>, FilesOut>('backups.restore.files', setOut, (i) => ({ title: t('files.ask', { name: String(i['name']) }), body: t(how === 'replace' ? 'files.replaceHint' : 'files.askBody'), verb: t('files.verb'), keep: t('files.leave') }));
  const what = paths.length === 1 ? display(baseName(paths[0]!)) : '';
  return (
    <Dialog open sticky onClose={onClose} title={out ? t('files.over') : what ? t('files.one', { name: what }) : paths.length ? t('files.some', { count: paths.length }) : t('files.all')}>
      {out ? <Brought out={out} onClose={onClose} /> : run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('run.close')}</p></div> : (
        <View state={state} skeleton="text">
          {(d) => (
            <Form submit={t('files.verb')} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => run.go({ copy, name: d.copy.name, kind, id, paths, how: how === 'replace' ? 'replace' : 'beside', ...(how === 'other' && { to: to.trim() }) })}>
              <p>{t('files.from', { name: d.copy.name })}</p>
              <Field label={t('files.how')} required><Choice label={t('files.how')} value={how} onChange={setHow} options={(['beside', 'replace', 'other'] as const).map((value) => ({ value, label: t(`files.${value}`), hint: t(`files.${value}Hint`) }))} /></Field>
              {how === 'other' && <Field label={t('files.to')} hint={t('files.toHint')} required check={() => (/^\/[^/]/.test(to.trim()) ? null : t('folder.wrong'))}><TextInput mono value={to} onChange={setTo} /></Field>}
            </Form>
          )}
        </View>
      )}
    </Dialog>
  );
}

/** What came back, and honestly what did not. */
function Brought({ out, onClose, inside }: { out: FilesOut; onClose?: () => void; inside?: boolean }) {
  const t = useT('bkp');
  const undo = useAction<{ id: string }>('files.undo', { done: () => t('files.undone'), onDone: onClose });
  const names = out.names ?? [];
  const failed = out.failed ?? [];
  const missing = out.missing ?? [];
  const bad = out.failedN + out.missingN;
  return (
    <div className="flex flex-col gap-4">
      <Notice tone={bad ? 'warning' : 'success'} title={t('files.done', { count: out.files, size: format.bytes(out.bytes) })}>{bad ? t('files.partly', { count: bad }) : out.aside ? t('files.aside') : null}</Notice>
      {names.length > 0 && names.length <= 10 && <ul>{names.map((n) => <li key={n} className="font-mono text-small [overflow-wrap:anywhere]">{display(n)}</li>)}</ul>}
      {out.failedN > 0 && <Disclosure open title={t('files.failed', { count: out.failedN })}><ul>{failed.map((f) => <li key={f.path} className="[overflow-wrap:anywhere]">{display(f.path)}: {t(t.has(`failed.${f.error}`) ? `failed.${f.error}` : 'failed.other')}</li>)}</ul></Disclosure>}
      {out.missingN > 0 && <Disclosure open title={t('files.missing', { count: out.missingN })}><ul>{missing.map((m) => <li key={m} className="[overflow-wrap:anywhere]">{display(m)}</li>)}</ul></Disclosure>}
      <div className="flex flex-wrap gap-2">
        {names[0] && <Button icon={FolderOpen} onClick={() => openApp('files', { path: folderOf(names[0]!) || '/' })}>{t('files.show')}</Button>}
        {out.undo && <Button icon={Undo2} busy={undo.busy} onClick={() => undo.run({ id: out.undo! })}>{t('files.undo')}</Button>}
        {!inside && <Button variant="primary" onClick={onClose}>{t('files.close')}</Button>}
      </div>
    </div>
  );
}

/** A whole project with its settings, as a second one or in the place of the present one. */
export function RestoreProject({ c, part, known, onClose }: { c: Copy; part: Part; known: boolean; onClose: () => void }) {
  const t = useT('bkp');
  const [as, setAs] = useState<'copy' | 'place'>('copy');
  const [name, setName] = useState(known ? `${part.name}-copy` : part.name);
  const [files, setFiles] = useState(true);
  const [settings, setSettings] = useState(true);
  const [secrets, setSecrets] = useState<'today' | 'old'>('today');
  const [start, setStart] = useState(false);
  const [out, setOut] = useState<ProjectOut>();
  const place = as === 'place';
  const run = useRun<Record<string, unknown>, ProjectOut>('backups.restore.project', setOut, () => ({ title: t('project.ask', { name: part.name, copy: c.name }), body: t(place ? 'project.placeHint' : 'project.copyHint'), verb: t('project.verb'), keep: t('files.leave'), danger: place }));
  const send = () => run.go({ copy: c.id, name: c.name, project: part.id, as, ...(place ? { files, settings } : { newName: name.trim(), files: true, settings: true }), ...(secrets === 'old' && { oldSecrets: true }), ...(start && { start }) });
  return (
    <Dialog open sticky onClose={onClose} title={out ? t('files.over') : t('project.title', { name: part.name })} description={out || run.job ? undefined : t('files.from', { name: c.name })}>
      {out ? (
        <div className="flex flex-col gap-4">
          <Notice tone="success" title={t('project.done', { name: out.name })}>{out.port ? t('project.port', { port: String(out.port) }) : null}</Notice>
          {(out.notes ?? []).map((n) => <Notice key={n}>{n.startsWith('database:') ? t('project.note.database', { name: display(n.slice(9)) }) : t(t.has(`project.note.${n.replace(':', '.')}`) ? `project.note.${n.replace(':', '.')}` : 'project.note.other')}</Notice>)}
          {out.start && <Notice tone="warning" title={t('project.notStarted')}>{out.start.message} {out.start.next}</Notice>}
          {out.files && <Brought inside out={out.files} />}
          <div className="flex flex-wrap justify-end gap-2"><Button icon={FolderKanban} onClick={() => openApp('projects', { project: out.project })}>{t('project.go')}</Button><Button variant="primary" onClick={onClose}>{t('files.close')}</Button></div>
        </div>
      ) : run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('run.close')}</p></div> : (
        <Form submit={t('project.verb')} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={send}>
          {known && <Field label={t('project.as')} required check={() => (place && !files && !settings ? t('project.nothing') : null)}><Choice label={t('project.as')} value={as} onChange={setAs} options={(['copy', 'place'] as const).map((value) => ({ value, label: t(`project.${value}`), hint: t(`project.${value}Hint`) }))} /></Field>}
          {place ? <div role="group" aria-label={t('project.what')}><Checkbox label={t('project.files')} checked={files} onChange={setFiles} /><Checkbox label={t('project.settings')} checked={settings} onChange={setSettings} /></div>
            : <Field label={t('project.newName')} required><TextInput value={name} onChange={setName} /></Field>}
          <Field label={t('project.secrets')} required><Choice label={t('project.secrets')} value={secrets} onChange={setSecrets} options={(['today', 'old'] as const).map((value) => ({ value, label: t(`project.${value}`), hint: t(`project.${value}Hint`) }))} /></Field>
          <Checkbox label={t('project.start')} checked={start} onChange={setStart} />
        </Form>
      )}
    </Dialog>
  );
}
