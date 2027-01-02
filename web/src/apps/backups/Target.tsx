import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction } from '@/sdk';
import { TestConnection } from '@/shared/network';
import { Checkbox, Choice, Code, Disclosure, Field, Form, Notice, NumberInput, PasswordInput, Segmented, TextArea, TextInput } from '@/ui';
import type { LookOut, Place, PlaceIn, Target } from './types.ts';
import { Rated, reachOf } from './work.tsx';

const kinds = ['s3', 'sftp', 'folder'] as const;
/** Only what belongs to the chosen kind is sent. */
function sent(p: Place): Place {
  const own = { kind: p.kind, ...(p.prefix?.trim() && { prefix: p.prefix.trim() }), ...(p.ownNetwork && { ownNetwork: true }) };
  if (p.kind === 's3') return { ...own, endpoint: p.endpoint?.trim(), region: p.region?.trim(), bucket: p.bucket?.trim(), accessKey: p.accessKey?.trim(), secretKey: p.secretKey };
  if (p.kind === 'sftp') return { ...own, host: p.host?.trim(), port: p.port ?? 22, user: p.user?.trim(), password: p.password, privateKey: p.privateKey, hostKey: p.hostKey };
  return { kind: 'folder', folder: p.folder?.trim() };
}

/** Adds or changes a place for copies: enter it, let NOVA try it, look at what it means, save it. */
export function TargetForm({ target, onDone, onCancel }: { target?: Target; /** `foreign`: copies there that no known key opens. */ onDone: (saved: Target, foreign: number) => void; onCancel?: () => void }) {
  const t = useT('bkp');
  const [name, setName] = useState(target?.name ?? '');
  const [place, setPlace] = useState<Place>(target?.place ?? { kind: 's3', port: 22 });
  const [expires, setExpires] = useState<number | null>(target?.expires || null);
  const [by, setBy] = useState<'password' | 'key'>('password');
  const [seen, setSeen] = useState<LookOut>();
  const [print, setPrint] = useState<{ key: string; text: string }>();
  const input = (p: Place, anyway?: boolean): PlaceIn => ({ ...(target && { target: target.id }), name: name.trim() || t(`target.usual.${p.kind}`), place: sent(p), ...(expires && p.kind === 's3' && { expires }), ...(anyway && { anyway }) });
  const look = useAction<PlaceIn, LookOut>('backups.target.look', { faults: 'inline' });
  const save = useAction<PlaceIn, Target>('backups.target.set', {
    faults: 'inline', invalidate: 'backups.overview', done: (x) => t(target ? 'target.changed' : 'target.added', { name: x.name }), onDone: (x) => onDone(x, seen?.foreign ?? 0),
    ask: (i) => ({ title: t('target.ask', { name: i.name }), body: t('target.askBody'), verb: t('target.save') }),
  });
  const reset = () => { setSeen(undefined); setPrint(undefined); look.clear(); save.clear(); };
  const put = (patch: Partial<Place>) => { reset(); setPlace((p) => ({ ...p, ...patch, ...(('host' in patch || 'port' in patch) && { hostKey: undefined }) })); };
  const visit = async (p: Place) => {
    save.clear();
    const out = await look.run(input(p));
    if (!out) return;
    // Nothing was sent yet: first a person says that this is the right server.
    if (p.kind === 'sftp' && !p.hostKey && out.hostKey) return setPrint({ key: out.hostKey, text: out.fingerprint ?? '' });
    setSeen(out);
  };
  const submit = () => {
    if (seen) return save.run(input(place, save.fault?.code === 'BKP-02-E2'));
    if (!print) return visit(place);
    const known = { ...place, hostKey: print.key };
    setPlace(known);
    setPrint(undefined);
    return visit(known);
  };
  const same = save.fault?.code === 'BKP-02-E2';
  const stays = target ? t('target.stays') : undefined;
  const wrong = (field: string) => { const f = look.fault ?? save.fault; return f?.data?.['field'] === field ? f.message : undefined; };
  return (
    <Form submit={t(seen ? (same ? 'target.anyway' : 'target.save') : print ? 'target.same' : 'target.look')} busy={look.busy || save.busy} fault={same ? null : (look.fault ?? save.fault)} onCancel={onCancel} onSubmit={submit}>
      {!target && <Field label={t('target.kind')} required><Choice label={t('target.kind')} value={place.kind} onChange={(kind) => put({ kind })} options={kinds.map((value) => ({ value, label: t(`target.is.${value}`), hint: t(`target.hint.${value}`) }))} /></Field>}
      <Field label={t('target.name')} hint={t('target.nameHint', { name: t(`target.usual.${place.kind}`) })} error={wrong('name')}><TextInput value={name} onChange={(v) => { setName(v); save.clear(); }} maxLength={60} /></Field>
      {place.kind === 's3' && (
        <>
          <Field label={t('target.endpoint')} hint={t('target.endpointHint')} error={wrong('endpoint')} required><TextInput mono value={place.endpoint ?? ''} onChange={(endpoint) => put({ endpoint })} /></Field>
          <Field label={t('target.bucket')} error={wrong('bucket')} required><TextInput mono value={place.bucket ?? ''} onChange={(bucket) => put({ bucket })} /></Field>
          <Field label={t('target.region')} hint={t('target.regionHint')} error={wrong('region')}><TextInput mono value={place.region ?? ''} onChange={(region) => put({ region })} /></Field>
          <Field label={t('target.accessKey')} error={wrong('accessKey')} required><TextInput mono autoComplete="off" value={place.accessKey ?? ''} onChange={(accessKey) => put({ accessKey })} /></Field>
          <Field label={t('target.secretKey')} hint={stays} error={wrong('secretKey')} required={!target}><PasswordInput autoComplete="off" value={place.secretKey ?? ''} onChange={(secretKey) => put({ secretKey })} /></Field>
        </>
      )}
      {place.kind === 'sftp' && (
        <>
          <Field label={t('target.host')} hint={t('target.hostHint')} error={wrong('host')} required><TextInput mono value={place.host ?? ''} onChange={(host) => put({ host })} /></Field>
          <Field label={t('target.port')} error={wrong('port')} required><NumberInput min={1} max={65535} value={place.port ?? 22} onChange={(port) => put({ port: port ?? undefined })} /></Field>
          <Field label={t('target.user')} error={wrong('user')} required><TextInput mono autoComplete="off" value={place.user ?? ''} onChange={(user) => put({ user })} /></Field>
          <Field label={t('target.by')} required><Segmented label={t('target.by')} value={by} onChange={(v) => { setBy(v); put({ password: undefined, privateKey: undefined }); }} options={[{ value: 'password', label: t('target.password') }, { value: 'key', label: t('target.privateKey') }]} /></Field>
          {by === 'password' ? <Field label={t('target.password')} hint={stays} error={wrong('password')} required={!target}><PasswordInput autoComplete="off" value={place.password ?? ''} onChange={(password) => put({ password })} /></Field>
            : <Field label={t('target.privateKey')} hint={t('target.privateKeyHint')} error={wrong('privateKey')} required={!target}><TextArea mono rows={4} value={place.privateKey ?? ''} onChange={(privateKey) => put({ privateKey })} /></Field>}
        </>
      )}
      {place.kind === 'folder' && <Field label={t('target.folder')} hint={t('target.folderHint')} error={wrong('folder')} required check={() => (/^\/[^/]/.test((place.folder ?? '').trim()) ? null : t('folder.wrong'))}><TextInput mono value={place.folder ?? ''} onChange={(folder) => put({ folder })} /></Field>}
      {place.kind !== 'folder' && (
        <Disclosure title={t('target.more')}>
          <div className="flex flex-col gap-4">
            <Field label={t('target.prefix')} hint={t('target.prefixHint')} error={wrong('prefix')}><TextInput mono value={place.prefix ?? ''} onChange={(prefix) => put({ prefix })} /></Field>
            {place.kind === 's3' && <Field label={t('target.expires')} hint={t('target.expiresHint')} error={wrong('expires')}><NumberInput min={0} max={36500} unit={t('unit.days')} value={expires} onChange={(v) => { setExpires(v); save.clear(); }} /></Field>}
            <Checkbox label={t('target.ownNetwork')} hint={t('target.ownNetworkHint')} checked={!!place.ownNetwork} onChange={(ownNetwork) => put({ ownNetwork })} />
          </div>
        </Disclosure>
      )}
      {look.fault && <div><TestConnection {...reachOf(place)} /></div>}
      {print && (
        <Notice tone="warning" title={t('target.compare')}>
          <p className="my-1"><Code>{print.text}</Code></p>
          <p>{t('target.compareHow')}</p>
          <p className="my-1"><Code>{`ssh-keygen -lf /etc/ssh/ssh_host_${/^ssh-(ed25519|rsa)/.exec(print.key)?.[1] ?? (print.key.startsWith('ecdsa') ? 'ecdsa' : 'ed25519')}_key.pub`}</Code></p>
          <p>{t('target.compareNot')}</p>
        </Notice>
      )}
      {seen && (
        <div role="status" className="flex flex-col gap-3 rounded-md border border-line p-4">
          <p className="font-semibold">{t('target.works')}</p>
          <Rated rating={seen.rating} />
          <p className="text-soft">{seen.up > 0 && t('target.speed', { up: format.rate(seen.up), down: format.rate(seen.down) })} {seen.free >= 0 && t('target.free', { size: format.bytes(seen.free) })}</p>
          {seen.foreign > 0 && <p>{t('target.foreign', { count: seen.foreign })}</p>}
        </div>
      )}
      {same && <Notice tone="warning" title={save.fault!.message}>{t('target.sameDisk')}</Notice>}
    </Form>
  );
}
