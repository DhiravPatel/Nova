import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { format, isOver, openApp, openObject, can, useAction, useJob, useWish, type Fault, type Job } from '@/sdk';
import { AccessGate, AddressField, needsAccess, type Access } from '@/shared/git';
import { display } from '@/shared/names';
import { Button, Checkbox, Dialog, Field, Form, JobProgress, Notice, TextInput, View } from '@/ui';
import type { Author, Cloned, Where } from './types.ts';

/** The name under which commits are recorded. It belongs to the person and not to the server. */
export function AuthorDialog({ onDone, onClose }: { onDone: () => unknown; onClose: () => void }) {
  const t = useT('git');
  const now = useWish<Author>('git.author');
  return (
    <Dialog open onClose={onClose} title={t('author.title')} description={t('author.body')}>
      <View state={now} skeleton="text">{(a) => <AuthorForm first={a} onDone={onDone} onClose={onClose} />}</View>
    </Dialog>
  );
}
function AuthorForm({ first, onDone, onClose }: { first: Author; onDone: () => unknown; onClose: () => void }) {
  const t = useT('git');
  const [name, setName] = useState(first.name);
  const [email, setEmail] = useState(first.email);
  const save = useAction<Author>('git.author.set', { faults: 'inline', invalidate: 'git.author', onDone: () => { onClose(); void onDone(); } });
  const wrong = (f: string) => (save.fault?.data?.['field'] === f ? save.fault.message : undefined);
  return (
    <Form submit={t('author.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ name: name.trim(), email: email.trim() })}>
      <Field label={t('author.name')} required error={wrong('name')}><TextInput autoFocus value={name} onChange={setName} autoComplete="name" /></Field>
      <Field label={t('author.email')} hint={t('author.emailHint')} required error={wrong('email')}><TextInput type="email" value={email} onChange={setEmail} autoComplete="email" /></Field>
    </Form>
  );
}

export function ConnectDialog({ where, onDone, onClose }: { where: Where; onDone: () => unknown; onClose: () => void }) {
  const t = useT('git');
  const [address, setAddress] = useState('');
  const save = useAction<Where & { address: string }>('git.connect', { faults: 'inline', invalidate: 'git.status', onDone: () => { onClose(); void onDone(); } });
  return (
    <Dialog open onClose={onClose} title={t('connect.title')} description={t('connect.body')}>
      <Form submit={t('connect.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ ...where, address: address.trim() })}>
        <AddressField value={address} onChange={setAddress} />
      </Form>
    </Dialog>
  );
}

/** Fetches a repository into a new folder. Making a project of it is a step of its own. */
export function CloneDialog({ onOpen, onClose }: { onOpen: (dir: string) => void; onClose: () => void }) {
  const t = useT('git');
  const [address, setAddress] = useState('');
  const [name, setName] = useState('');
  const [latest, setLatest] = useState(false);
  const [first, setFirst] = useState<Job | null>(null);
  const [fault, setFault] = useState<Fault | null>(null);
  const job = useJob(first?.id) ?? first;
  const seen = useRef('');
  const clone = useAction<Record<string, unknown>, Job>('git.clone', { faults: 'inline', onDone: setFirst });
  const input = { address: address.trim(), ...(name.trim() && { name: name.trim() }), latest };
  useEffect(() => {
    if (!job?.error || seen.current === job.id) return;
    seen.current = job.id;
    setFault(job.error);
    setFirst(null);
  }, [job]);
  const go = (access?: Access) => { setFault(null); return clone.run({ ...input, ...(access && { access }) }); };
  const out = job?.state === 'succeeded' ? (job.result as Cloned) : undefined;
  const open = fault ?? clone.fault;
  if (open && needsAccess(open)) return <AccessGate key={String(open.data?.['need'])} fault={open} again={go} onClose={() => { setFault(null); clone.clear(); }} />;
  return (
    <Dialog open sticky onClose={onClose} title={t('clone.title')} description={t('clone.body')}>
      {out ? <Done out={out} onOpen={onOpen} onClose={onClose} /> : job && !isOver(job) ? <JobProgress job={job} /> : (
        <Form submit={t('clone.go')} busy={clone.busy} fault={open} onCancel={onClose} onSubmit={() => go()}>
          <AddressField value={address} onChange={setAddress} />
          <Field label={t('clone.name')} hint={t('clone.nameHint')} check={() => (name && !/^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$/.test(name.trim()) ? t('clone.nameWrong') : null)}>
            <TextInput mono value={name} onChange={setName} />
          </Field>
          <Checkbox checked={latest} onChange={setLatest} label={t('clone.latest')} hint={t('clone.latestHint')} />
        </Form>
      )}
    </Dialog>
  );
}

function Done({ out, onOpen, onClose }: { out: Cloned; onOpen: (dir: string) => void; onClose: () => void }) {
  const t = useT('git');
  return (
    <div className="flex flex-col gap-3">
      <Notice tone="success" title={t(out.empty ? 'clone.empty' : 'clone.done', { folder: display(out.path) })}>{out.modules.length > 0 && t('clone.modules', { count: out.modules.length })}</Notice>
      {out.left.length > 0 && <Notice tone="warning" title={t('clone.left', { count: out.left.length })}>{out.left.map(display).join(', ')}</Notice>}
      {out.largeCount > 0 && <Notice tone="info" title={t('clone.large', { count: out.largeCount, size: format.bytes(out.largeBytes) })}>{t('clone.largeBody')}</Notice>}
      <div className="flex flex-wrap justify-end gap-2">
        <Button onClick={() => { onClose(); openObject({ kind: 'folder', id: out.path, name: '' }); }}>{t('clone.folder')}</Button>
        <Button onClick={() => { onClose(); onOpen(out.path); }}>{t('clone.open')}</Button>
        {can('projects.create') && <Button variant="primary" onClick={() => { onClose(); openApp('projects', { import: true, folder: out.path }); }}>{t('clone.project')}</Button>}
      </div>
    </div>
  );
}

