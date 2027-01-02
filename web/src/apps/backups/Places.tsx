import { Pencil, Plus, Unplug } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction } from '@/sdk';
import { display } from '@/shared/names';
import { TestConnection } from '@/shared/network';
import { Bytes, Button, Card, Dialog, KeyValue, Notice, Page, Section, State, Time } from '@/ui';
import { ChangeKey, EnterWords, KeySteps, TryWords } from './Keys.tsx';
import { TargetForm } from './Target.tsx';
import type { Overview, Target } from './types.ts';
import { Rated, reachOf } from './work.tsx';

const address = (x: Target) => (x.place.kind === 's3' ? `${x.place.endpoint ?? ''}/${x.place.bucket ?? ''}` : x.place.kind === 'sftp' ? `${x.place.user ?? ''}@${x.place.host ?? ''}` : display(x.place.folder ?? ''));

/** Where copies lie, and the key that opens them. */
export function Places({ o }: { o: Overview }) {
  const t = useT('bkp');
  const [at, setAt] = useState<'add' | 'try' | 'change' | 'enter' | Target>();
  // A target that was just added and has copies that no known key opens. Each target is entered by itself.
  const [found, setFound] = useState<Target>();
  const may = can('backups.targets');
  const close = () => setAt(undefined);
  const k = o.key;
  return (
    <Page padded>
      <Section title={t('places.title')} description={t('places.body')} actions={may && <Button icon={Plus} onClick={() => setAt('add')}>{t('target.add')}</Button>}>
        {o.targets.length === 0 ? <p className="text-soft">{t('places.none')}</p> : <div className="grid gap-4 @min-[720px]:grid-cols-2">{o.targets.map((x) => <TargetCard key={x.id} x={x} may={may} onEdit={() => setAt(x)} />)}</div>}
      </Section>
      <Section title={t('key.title')} description={t('key.body')} actions={may && o.targets.length > 0 && <Button onClick={() => { setFound(undefined); setAt('enter'); }}>{t('key.enterOpen')}</Button>}>
        {!k?.confirmedAt ? (may ? <div className="max-w-2xl"><KeySteps known={k} /></div> : <p>{t(k ? 'key.unchecked' : 'key.none')}</p>) : (
          <>
            {k.try && <div className="mb-3"><Notice title={t('key.time')}>{t('key.timeBody')}</Notice></div>}
            <KeyValue items={[
              { label: t('key.created'), value: <Time at={k.createdAt} as="date" /> },
              { label: t('key.triedAt'), value: <Time at={k.triedAt ?? k.confirmedAt} as="date" /> },
              { label: t('key.opens'), value: t('count.copies', { count: k.copies }) },
              { label: t('key.password'), value: t(k.password ? 'key.hasPassword' : 'key.noPassword') },
            ]} />
            {may && <div className="mt-3 flex flex-wrap gap-2"><Button onClick={() => setAt('try')}>{t('key.tryOpen')}</Button><Button onClick={() => setAt('change')}>{t('key.changeOpen')}</Button></div>}
          </>
        )}
        {o.old.length > 0 && <div className="mt-4"><h3 className="font-semibold">{t('key.old')}</h3><ul>{o.old.map((x) => <li key={x.id}>{t('key.oldOne', { date: format.date(x.createdAt), count: x.copies })}</li>)}</ul></div>}
      </Section>
      {at === 'add' && <Dialog open sticky onClose={close} title={t('target.add')} description={t('target.firstBody')}><TargetForm onDone={(x, n) => { setFound(n > 0 ? x : undefined); setAt(n > 0 ? 'enter' : undefined); }} onCancel={close} /></Dialog>}
      {typeof at === 'object' && <Dialog open sticky onClose={close} title={t('target.editTitle', { name: at.name })}><TargetForm target={at} onDone={(x, n) => { setFound(n > 0 ? x : undefined); setAt(n > 0 ? 'enter' : undefined); }} onCancel={close} /></Dialog>}
      {at === 'try' && k && <TryWords known={k} onClose={close} />}
      {at === 'change' && <ChangeKey onClose={close} />}
      {at === 'enter' && <EnterWords targets={o.targets} at={found} onClose={close} />}
    </Page>
  );
}

function TargetCard({ x, may, onEdit }: { x: Target; may: boolean; onEdit: () => void }) {
  const t = useT('bkp');
  const drop = useAction<{ target: string; name: string }>('backups.target.remove', {
    invalidate: 'backups.overview', done: (_, i) => t('target.dropped', { name: i.name }),
    ask: (i) => ({ title: t('target.dropAsk', { name: i.name }), body: t('target.dropBody', { count: x.copies }), verb: t('target.drop'), keep: t('target.dropKeep'), danger: true }),
  });
  return (
    <Card title={x.name} actions={<State tone={x.error ? 'danger' : 'success'}>{t(x.error ? 'target.fails' : 'target.answers')}</State>}>
      <p className="text-small text-soft [overflow-wrap:anywhere]">{t(`target.is.${x.place.kind}`)} · {address(x)}</p>
      {x.error && <Notice tone="danger" title={x.error.message}>{x.error.next} {x.errorAt && <Time at={x.errorAt} />}</Notice>}
      {x.error && <div><TestConnection {...reachOf(x.place)} /></div>}
      <p>{t('count.copies', { count: x.copies })} · <Bytes value={x.bytes} />{x.look && x.look.free >= 0 && ` · ${t('target.free', { size: format.bytes(x.look.free) })}`}</p>
      {x.expires > 0 && <p>{t('target.expiresAfter', { count: x.expires })}</p>}
      <Rated rating={x.rating} />
      {may && <div className="flex flex-wrap gap-2"><Button small icon={Pencil} onClick={onEdit}>{t('target.edit')}</Button><Button small icon={Unplug} busy={drop.busy} onClick={() => drop.run({ target: x.id, name: x.name })}>{t('target.drop')}</Button></div>}
    </Card>
  );
}
