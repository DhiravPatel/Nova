import { Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, toFault, useAction, useRun, useWindow, useWish, wish, type Fault } from '@/sdk';
import { Checkbox, Code, Dialog, DialogView, Field, Form, IconButton, JobProgress, KeyValue, List, Notice, TextInput, Time } from '@/ui';
import { ProjectField } from '../frame.tsx';
import { nameOf } from './Page.tsx';
import type { Image, Layers, Looked, Pulled } from './types.ts';

/** Fetches an image. What the registry says about the name is shown before anything is downloaded. */
export function Pull({ engine, first, onClose }: { engine: string; first: string; onClose: () => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const [image, setImage] = useState(first);
  const [project, setProject] = useState('');
  const [sure, setSure] = useState(false);
  const [seen, setSeen] = useState<Looked>();
  const [lookFault, setLookFault] = useState<Fault | null>(null);
  const [done, setDone] = useState<Pulled>();
  const run = useRun<{ engine: string; image: string; project?: string; sure?: boolean }, Pulled>('images.pull', setDone);
  const name = image.trim();
  // The registry counts such questions, so it is asked only after a pause.
  useEffect(() => {
    setSeen(undefined); setLookFault(null); setSure(false); setDone(undefined);
    if (name.length < 2) return;
    let over = false;
    const x = setTimeout(() => void wish<Looked>('images.look', { engine, image: name, ...(project && { project }) }).then((l) => { if (!over) setSeen(l); }, (e: unknown) => { if (!over) setLookFault(toFault(e)); }), 900);
    return () => { over = true; clearTimeout(x); };
  }, [engine, name, project]);
  const alike = seen?.alike ?? (run.fault?.code === 'CTR-IMAGE-ALIKE' ? String(run.fault.data?.['alike'] ?? '') : '');
  return (
    <Dialog open onClose={onClose} title={t('images.pull')} description={t('images.pullBody')}>
      <Form submit={t('images.pullDo')} busy={run.busy} fault={run.fault?.code === 'CTR-IMAGE-ALIKE' ? null : run.fault} onCancel={onClose} cancel={done ? t('guard.close') : undefined}
        disabledReason={seen && !seen.fits ? t('images.noFit', { server: seen.server }) : alike && !sure ? t('images.alikeFirst') : undefined} onSubmit={() => void run.go({ engine, image: name, ...(project && { project }), ...(sure && { sure }) })}>
        <Field label={t('images.name')} required hint={t('images.nameHint')}><TextInput mono autoFocus value={image} onChange={setImage} /></Field>
        <ProjectField value={project} onChange={setProject} hint={t('images.projectHint')} />
        <div aria-live="polite" className="flex flex-col gap-3">
          {lookFault && <Notice tone="warning" title={lookFault.message}>{lookFault.next}</Notice>}
          {seen && (
            <KeyValue items={[
              { label: t('images.full'), value: <Code>{seen.name}</Code> }, { label: t('images.from'), value: t(seen.official ? 'images.official' : 'images.notOfficial') }, { label: t('images.for'), value: seen.platforms.join(', ') || '–' },
              { label: t('images.here'), value: seen.same ? t('images.same') : seen.have ? t('images.older') : t('images.absent') },
            ]} />
          )}
          {seen && !seen.fits && <Notice tone="danger" title={t('images.noFit', { server: seen.server })}>{t('images.noFitBody', { list: seen.platforms.join(', ') })}</Notice>}
          {alike && <Notice tone="danger" title={t('images.alike', { name: alike })}><p>{t('images.alikeBody')}</p><Checkbox checked={sure} onChange={setSure} label={t('images.alikeSure', { name })} /></Notice>}
        </div>
        {run.job && <JobProgress job={run.job} />}
        {done && <Notice tone="success" title={done.same ? t('images.wasSame') : t('images.fetched', { name: done.name, size: format.bytes(done.size) })} action={{ label: t('images.run'), run: () => setParams({ fetch: undefined, view: 'create', engine, image: done.name }) }}>{done.before && t('images.hadBefore')}</Notice>}
      </Form>
    </Dialog>
  );
}

export function Inside({ engine, image, onClose }: { engine: string; image: Image; onClose: () => void }) {
  const t = useT('ctr');
  const state = useWish<Layers>('images.layers', { engine, id: image.id, name: nameOf(image) });
  return (
    <Dialog open size="large" onClose={onClose} title={nameOf(image)} description={t('images.insideBody')}>
      <DialogView state={state} skeleton="text">
        {(d) => (
          <div className="flex flex-col gap-4">
            <KeyValue items={[
              { label: t('images.fingerprint'), value: <Code>{image.id}</Code>, copy: image.id }, { label: t('images.allNames'), value: image.names.join(', ') || t('images.nameless') }, { label: t('images.processor'), value: d.arch }, { label: t('user'), value: d.user || t('rootUser') },
              { label: t('images.size'), value: format.bytes(image.size) }, { label: t('images.made'), value: <Time at={image.createdAt} as="dateTime" /> },
            ]} />
            <List label={t('images.steps')} items={d.layers.map((l, n) => ({ ...l, n }))} itemKey={(l) => String(l.n)} render={(l) => <div className="flex items-start gap-3"><span className="min-w-0 flex-1"><Code>{l.command || '–'}</Code></span><span className="shrink-0 text-small text-soft">{l.size ? format.bytes(l.size) : '–'}</span></div>} />
          </div>
        )}
      </DialogView>
    </Dialog>
  );
}

export function Names({ engine, image, onClose }: { engine: string; image: Image; onClose: () => void }) {
  const t = useT('ctr');
  const [add, setAdd] = useState('');
  const act = useAction<{ engine: string; id: string; name: string; add?: string; remove?: string }, object>('images.name', { faults: 'inline', invalidate: 'images.list', onDone: () => setAdd(''), ask: (i) => ({ title: t('images.dropName', { name: i.remove ?? i.add ?? '' }), body: t('images.dropNameBody'), verb: t('images.dropNameVerb'), keep: t('images.keepName') }) });
  const ref = { engine, id: image.id, name: nameOf(image) };
  return (
    <Dialog open onClose={onClose} title={t('images.names')} description={t('images.namesBody')}>
      <List label={t('images.allNames')} items={image.names} itemKey={(n) => n} render={(n) => (
        <div className="flex items-center gap-2"><span className="min-w-0 flex-1 [overflow-wrap:anywhere]"><Code>{n}</Code></span><IconButton icon={Trash2} label={t('images.dropNameOf', { name: n })} disabledReason={image.names.length < 2 ? t('images.lastName') : undefined} onClick={() => void act.run({ ...ref, remove: n })} /></div>
      )} />
      <Form submit={t('images.addName')} busy={act.busy} fault={act.fault} onCancel={onClose} cancel={t('guard.close')} onSubmit={() => void act.run({ ...ref, add: add.trim() })}><Field label={t('images.newName')} required hint={t('images.newNameHint')}><TextInput mono value={add} onChange={setAdd} /></Field></Form>
    </Dialog>
  );
}

export function Push({ engine, image, onClose }: { engine: string; image: Image; onClose: () => void }) {
  const t = useT('ctr');
  const [to, setTo] = useState(image.names.find((n) => /^[^/]+[.:][^/]*\//.test(n)) ?? '');
  const [project, setProject] = useState('');
  const [done, setDone] = useState<Pulled>();
  const run = useRun<object, Pulled>('images.push', setDone, () => ({ title: t('images.pushTitle', { name: to }), body: t('images.pushAsk'), verb: t('images.pushDo'), keep: t('images.pushKeep') }));
  return (
    <Dialog open onClose={onClose} title={t('images.pushTitle', { name: nameOf(image) })} description={t('images.pushBody')}>
      <Form submit={t('images.pushDo')} busy={run.busy} fault={run.fault} onCancel={onClose} cancel={done ? t('guard.close') : undefined} onSubmit={() => void run.go({ engine, id: image.id, name: nameOf(image), to: to.trim(), ...(project && { project }) })}>
        <Field label={t('images.to')} required hint={t('images.toHint')}><TextInput mono autoFocus value={to} onChange={setTo} /></Field>
        <ProjectField value={project} onChange={setProject} hint={t('images.projectHint')} />
        {run.job && <JobProgress job={run.job} />}
        {done && <Notice tone="success" title={t('images.pushed', { name: to })}>{done.digest && <Code>{done.digest}</Code>}</Notice>}
      </Form>
    </Dialog>
  );
}
