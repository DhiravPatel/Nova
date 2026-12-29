import { useState } from 'react';
import { useT } from '@/i18n';
import { can, openApp, toFault, useWish, wish, isCancelled, type Fault } from '@/sdk';
import { AccessGate, AddressField, needsAccess, type Access } from '@/shared/git';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, Dialog, Field, Form, JobProgress, Notice, Segmented, TextInput, View } from '@/ui';
import { nameFits } from './Create.tsx';
import type { Evidence, Guess, Imported, Look } from './types.ts';
import { useRun, useStack } from './work.tsx';

type Source = 'folder' | 'repository' | 'archive';

export function ImportDialog({ folder, onClose, onOpen }: { folder: string; onClose: () => void; onOpen: (project: string) => void }) {
  const t = useT('prj');
  const [source, setSource] = useState<Source>('folder');
  const [seen, setSeen] = useState(folder);
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('import.title')} description={t('import.body')}>
      {seen ? <Found dir={seen} onClose={onClose} onOpen={onOpen} back={() => setSeen('')} /> : (
        <div className="flex flex-col gap-4">
          <Segmented label={t('import.source')} value={source} onChange={setSource} options={(['folder', 'repository', 'archive'] as const).map((value) => ({ value, label: t(`import.${value}`) }))} />
          {source === 'folder' ? <FolderForm onClose={onClose} onSeen={setSeen} /> : <FetchForm key={source} source={source} onClose={onClose} onOpen={onOpen} />}
        </div>
      )}
    </Dialog>
  );
}

function FolderForm({ onClose, onSeen }: { onClose: () => void; onSeen: (dir: string) => void }) {
  const t = useT('prj');
  const [dir, setDir] = useState('');
  return (
    <Form submit={t('import.look')} onCancel={onClose} onSubmit={() => onSeen(dir.trim())}>
      <Field label={t('import.path')} hint={t('import.pathHint')} required check={() => (dir && !dir.startsWith('/') ? t('import.pathWrong') : null)}><TextInput mono autoFocus value={dir} onChange={setDir} /></Field>
    </Form>
  );
}

function FetchForm({ source, onClose, onOpen }: { source: 'repository' | 'archive'; onClose: () => void; onOpen: (project: string) => void }) {
  const t = useT('prj');
  const [text, setText] = useState('');
  const [name, setName] = useState('');
  const [latest, setLatest] = useState(false);
  const run = useRun<Record<string, unknown>, Imported>('projects.import', (o) => o.projects[0] && onOpen(o.projects[0]));
  const go = (access?: Access) => run.go({ source, ...(source === 'repository' ? { address: text.trim(), latest } : { dir: text.trim() }), ...(name.trim() && { name: name.trim() }), ...(access && { access }) });
  if (run.fault && needsAccess(run.fault)) return <AccessGate key={String(run.fault.data?.['need'])} fault={run.fault} again={go} onClose={run.clear} />;
  if (run.job) return <JobProgress job={run.job} />;
  return (
    <Form submit={t(source === 'repository' ? 'import.fetch' : 'import.unpack')} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => go()}>
      {source === 'repository' ? <AddressField value={text} onChange={setText} />
        : <Field label={t('import.file')} hint={t('import.fileHint')} required check={() => (text && !text.startsWith('/') ? t('import.pathWrong') : null)}><TextInput mono autoFocus value={text} onChange={setText} /></Field>}
      <Field label={t('create.name')} hint={t('import.nameHint')} check={() => (name.trim() && !nameFits(name.trim()) ? t('create.nameWrong') : null)}><TextInput mono value={name} onChange={setName} /></Field>
      {source === 'repository' && <Checkbox checked={latest} onChange={setLatest} label={t('import.latest')} hint={t('import.latestHint')} />}
      <p className="text-small text-soft">{t('import.asleep')}</p>
    </Form>
  );
}

/** What was recognised in a folder, before anything is recorded. */
function Found({ dir, onClose, onOpen, back }: { dir: string; onClose: () => void; onOpen: (project: string) => void; back: () => void }) {
  const t = useT('prj');
  const look = useWish<Look>('projects.look', { dir });
  if (look.fault && !look.data) return <div className="flex flex-col gap-3"><Notice tone="danger" title={look.fault.message}>{look.fault.next}</Notice><div><Button onClick={back}>{t('import.other')}</Button></div></div>;
  return <View state={look} skeleton="text">{(l) => (l.existing ? <Notice title={t('import.exists')} action={{ label: t('import.show'), run: () => onOpen(l.existing!) }} /> : <Decide look={l} onClose={onClose} onOpen={onOpen} />)}</View>;
}

function Decide({ look, onClose, onOpen }: { look: Look; onClose: () => void; onOpen: (project: string) => void }) {
  const t = useT('prj');
  const stackOf = useStack();
  const [name, setName] = useState(look.name.replace(/[^A-Za-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 63) || 'project');
  const [split, setSplit] = useState<'one' | 'several'>('one');
  const [trusted, setTrusted] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);
  const go = async () => {
    setBusy(true);
    try {
      const o = await wish<Imported>('projects.import', { source: 'folder', dir: look.path, trusted, ...(split === 'several' ? { split } : { name: name.trim() }) });
      onOpen(o.projects[0]!);
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) setFault(f);
    } finally {
      setBusy(false);
    }
  };
  const missing = look.variables.filter((v) => v.needed && !v.set);
  return (
    <Form submit={t('import.add')} busy={busy} fault={fault} onCancel={onClose} onSubmit={go}>
      <p className="font-mono text-small [overflow-wrap:anywhere]">{display(look.path)}</p>
      {!look.mine && <Notice tone="warning" title={t('import.foreign', { owner: look.owner })}>{t(look.writable ? 'import.foreignWrite' : 'import.foreignRead')}</Notice>}
      {look.within && <Notice>{t('import.within', { name: look.within })}</Notice>}
      {look.partial && <Notice tone="warning">{t('import.partial')}</Notice>}
      {look.apps.length === 0 ? <Notice title={t('import.nothing')}>{t('import.nothingBody')}</Notice> : (
        <ul className="flex flex-col gap-2">
          {look.apps.map((a) => (
            <li key={a.dir + a.name} className="rounded-md border border-line p-3">
              <p className="font-semibold">{look.apps.length > 1 && `${display(a.dir || a.name)}: `}{stackOf(a)}{a.others.length > 0 && ` ${t('import.or', { other: stackOf(a.others[0]!) })}`}</p>
              <Because evidence={a.evidence} />
              {(a.services.length > 0 || a.compose) && <p className="mt-1 flex flex-wrap gap-1">{a.services.map((s) => <Badge key={s}>{s}</Badge>)}{a.compose && <Badge>{display(a.compose)}</Badge>}</p>}
            </li>
          ))}
        </ul>
      )}
      {look.running.map((r) => <Notice key={r.port} title={t('import.running', { name: r.name, port: String(r.port) })}
        {...(can('previews.open') && { action: { label: t('home.page'), run: () => openApp('previews', { port: r.port }) } })}>{t('import.runningBody')}</Notice>)}
      {missing.length > 0 && <Notice tone="warning" title={t('import.variables', { count: missing.length })}>{missing.map((v) => v.name).join(', ')}</Notice>}
      {look.apps.length > 1 && <Choice label={t('import.split')} value={split} onChange={setSplit} options={[{ value: 'one', label: t('import.one'), hint: t('import.oneHint') }, { value: 'several', label: t('import.several', { count: look.apps.length }), hint: t('import.severalHint') }]} />}
      {split === 'one' && <Field label={t('create.name')} required check={() => (nameFits(name.trim()) ? null : t('create.nameWrong'))}><TextInput mono value={name} onChange={setName} /></Field>}
      {look.mine && <Checkbox checked={trusted} onChange={setTrusted} label={t('import.trust')} hint={t('import.trustHint')} />}
    </Form>
  );
}

/** Why something was recognised. */
export function Because({ evidence }: { evidence: Evidence[] }) {
  const t = useT('prj');
  return <ul className="mt-1 text-small text-soft">{evidence.slice(0, 5).map((e, i) => <li key={i} className="[overflow-wrap:anywhere]">{t(`says.${e.says}`, { file: display(e.file), value: display(e.value ?? '') })}</li>)}</ul>;
}

/** Two answers are nearly as likely, so the person chooses. */
export function Guesses({ guesses, onChoose, busy }: { guesses: Guess[]; onChoose: (g: Guess) => void; busy: boolean }) {
  const t = useT('prj');
  const stackOf = useStack();
  return (
    <div className="flex flex-wrap gap-3">
      {guesses.map((g) => (
        <div key={g.language + g.framework} className="min-w-52 flex-1 rounded-md border border-line p-3">
          <p className="font-semibold">{stackOf(g)}</p><Because evidence={g.evidence} />
          <div className="mt-2"><Button small busy={busy} onClick={() => onChoose(g)}>{t('settings.isIt', { name: stackOf(g) })}</Button></div>
        </div>
      ))}
    </div>
  );
}
