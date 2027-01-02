import { ExternalLink, KeyRound } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, openApp, useRun, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Choice, Dialog, Field, Form, JobProgress, Notice, Select, TextInput } from '@/ui';
import type { Done, EntryDetail, Installed, InstalledList } from './types.ts';
import { canOpen, changes, nameRule, openPage, planBackup, size } from './work.tsx';

interface Input { entry: string; version: string; name: string; project?: string; address?: string; anyway?: boolean }

/** The few questions before an installation, each with an answer that is fine (APP-02). */
export function Install({ e, onClose }: { e: EntryDetail; onClose: () => void }) {
  const t = useT('app');
  const { setParams } = useWindow();
  const [name, setName] = useState(e.free);
  const [project, setProject] = useState('');
  const [open, setOpen] = useState<'private' | 'address'>('private');
  const [address, setAddress] = useState('');
  const [done, setDone] = useState<Done>();
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list', {}, { enabled: can('projects.read') });
  const tight = e.why.filter((w) => w.what === 'memory' || w.what === 'space');
  const [anyway, setAnyway] = useState(false);
  const run = useRun<Input, Done>('store.install', setDone, (i) => ({ title: t('install.ask', { name: i.name }), body: t('install.askBody', { count: e.parts.length }), verb: t('install.do', { name: e.name }), keep: t('install.keep') }));
  const input = (): Input => ({ entry: e.id, version: e.version, name, ...(project && { project }), ...(open === 'address' && { address: address.trim() }), ...((anyway || tight.length > 0) && { anyway: true }) });
  const close = () => (run.job || done ? setParams({ install: undefined, entry: undefined, tab: 'installed' }) : onClose());
  const short = run.fault?.code === 'APP-ROOM' && !anyway;
  return (
    <Dialog open sticky onClose={close} title={done ? t('first.title', { name: display(done.name) }) : t('install.title', { name: e.name })}>
      {done ? <First id={done.app} done={done} onClose={close} /> : run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : (
        <Form submit={short ? t('install.anyway') : t('install.do', { name: e.name })} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => { if (short) setAnyway(true); void run.go({ ...input(), ...(short && { anyway: true }) }); }}>
          {tight.length > 0 && <Notice tone="warning" title={t('install.tight')}>{tight.map((w) => t(`why.${w.what}`, { need: size(w.need ?? 0), have: size(w.have ?? 0) })).join(' ')}</Notice>}
          <Field label={t('install.name')} hint={t('install.nameHint')} required check={() => (nameRule.test(name) && !name.startsWith('nova') ? null : t('install.nameRule'))}><TextInput value={name} onChange={setName} mono /></Field>
          <Field label={t('install.project')} hint={t('install.projectHint')}><Select value={project} onChange={setProject} options={[{ value: '', label: t('install.newProject') }, ...(projects.data?.projects ?? []).map((p) => ({ value: p.id, label: display(p.name) }))]} /></Field>
          <Field required label={t('install.reach')}><Choice label={t('install.reach')} value={open} onChange={setOpen} options={[{ value: 'private', label: t('install.private'), hint: t('install.privateHint') }, { value: 'address', label: t('install.address'), hint: t(e.account.kind === 'generated' ? 'install.addressHint' : 'install.addressLater') }]} /></Field>
          {open === 'address' && <Field label={t('install.addressName')} hint={t('install.addressExample')} required check={() => (/^[^\s/:]+\.[^\s/:]+$/.test(address.trim()) ? null : t('install.addressRule'))}><TextInput value={address} onChange={setAddress} mono /></Field>}
          {e.https && open === 'private' && <Notice title={t('https')} />}
          <ul className="ms-5 list-disc text-soft">
            <li>{t(e.volumes.length ? 'install.data' : 'data.none')}</li>
            <li>{t(e.account.kind === 'generated' ? 'install.password' : e.account.kind === 'setup' ? 'install.setup' : 'install.open')}</li>
            <li>{t('install.failed')}</li>
          </ul>
        </Form>
      )}
    </Dialog>
  );
}

/** What comes after the installation: getting in, and a backup. */
function First({ id, done, onClose }: { id: string; done: Done; onClose: () => void }) {
  const t = useT('app');
  const list = useWish<InstalledList>('store.installed', {}, { on: changes });
  const a = list.data?.apps.find((x) => x.id === id);
  const plan = a && planBackup(t, a.project);
  return (
    <div className="flex flex-col gap-4">
      <p role="status">{t('first.ready')}</p>
      {done.notes.includes('address') && <Notice tone="warning" title={t('first.noAddress')}>{t('first.noAddressBody')}</Notice>}
      {a && <SignIn a={a} />}
      {done.backup === 'none' && <Notice tone="warning" title={t('backup.none')} action={plan}>{t('backup.noneBody')}</Notice>}
      <div className="flex justify-end"><Button variant="primary" onClick={onClose}>{t('first.close')}</Button></div>
    </div>
  );
}

/** How somebody gets in the first time. */
export function SignIn({ a }: { a: Installed }) {
  const t = useT('app');
  const generated = a.account.kind === 'generated';
  return (
    <div className="flex flex-col gap-2">
      <p>{a.account.text}</p>
      {generated && a.account.user && <p>{t('first.user')} <strong>{a.account.user}</strong></p>}
      <div className="flex flex-wrap gap-2">
        {canOpen(a) && <Button icon={ExternalLink} onClick={() => openPage(a)}>{t('open', { name: display(a.name) })}</Button>}
        {generated && a.secret && can('secrets.read') && <Button icon={KeyRound} onClick={() => openApp('secrets', { secret: a.secret })}>{t('first.password')}</Button>}
      </div>
    </div>
  );
}
