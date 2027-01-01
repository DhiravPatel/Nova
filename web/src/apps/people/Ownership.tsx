import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, useAction, useCan, useMe, useWish } from '@/sdk';
import { Button, Card, Choice, Dialog, DialogView, Field, Form, List, Notice, Page, Section, Select, View } from '@/ui';
import type { Offer, Ownership, Person } from './types.ts';
import { live, reads } from './work.tsx';

const change = (t: T, o: Pick<Offer, 'how' | 'role'>, name: string) => t(`owner.after.${o.how === 'add' ? 'add' : o.role || 'none'}`, { name });

/** Who owns the server, and how that changes with the agreement of both sides (PRM-13). */
export function OwnershipPage() {
  const t = useT('prm');
  const may = useCan('server.ownership');
  const { server } = useMe();
  const [give, setGive] = useState(false);
  const state = useWish<Ownership>('prm.ownership.get', {}, { on: live });
  return (
    <Page padded>
      <View state={state} skeleton="text">
        {(d) => {
          const open = d.offers.filter((o) => o.state === 'open');
          const past = d.offers.filter((o) => o.state !== 'open');
          return (
            <div className="mx-auto max-w-3xl">
              {open.length > 0 && <Section title={t('owner.open')}><div className="grid gap-3">{open.map((o) => <OfferCard key={o.id} o={o} server={server.name} />)}</div></Section>}
              <Section title={t('owner.title')} description={t('owner.about')} actions={may && !open.some((o) => o.fromMe) ? <Button variant="primary" onClick={() => setGive(true)}>{t('owner.offer')}</Button> : undefined}>
                <List label={t('owner.title')} items={d.owners} itemKey={(o) => o.id} render={(o) => <span className="[overflow-wrap:anywhere]">{o.name}</span>} />
                {d.owners.length === 1 && <div className="mt-3"><Notice>{t('owner.two')}</Notice></div>}
              </Section>
              <Section title={t('owner.not')} description={t('owner.notBody')}>
                <ul className="list-disc space-y-1 pl-5">{d.notIncluded.map((x) => <li key={x}>{t(`owner.part.${x}`)}</li>)}</ul>
              </Section>
              {past.length > 0 && <Section title={t('owner.past')}><List label={t('owner.past')} items={past} itemKey={(o) => o.id} render={(o) => <><p className="[overflow-wrap:anywhere]">{t('owner.line', { from: o.from.name, to: o.to.name })}</p><p className="text-small text-soft">{t(`owner.state.${o.state}`)} · {format.dateTime(o.at)}</p></>} /></Section>}
            </div>
          );
        }}
      </View>
      {give && state.data && <OfferDialog owners={state.data.owners.map((o) => o.id)} onClose={() => setGive(false)} />}
    </Page>
  );
}

function OfferCard({ o, server }: { o: Offer; server: string }) {
  const t = useT('prm');
  const accept = useAction<{ id: string; server: string }>('prm.ownership.accept', {
    invalidate: reads, done: () => t('owner.accepted', { server }),
    ask: () => ({ title: t('owner.acceptAsk', { server }), body: change(t, o, o.from.name), verb: t('owner.accept'), keep: t('owner.acceptKeep') }),
  });
  const decline = useAction<{ id: string }>('prm.ownership.decline', { invalidate: reads, done: () => t('owner.declined') });
  const withdraw = useAction<{ id: string }>('prm.ownership.withdraw', { invalidate: reads, done: () => t('owner.withdrawn') });
  return (
    <Card title={o.toMe ? t('owner.toMe', { name: o.from.name, server }) : t('owner.line', { from: o.from.name, to: o.to.name })}>
      <p className="font-semibold">{t('owner.changes')}</p>
      <ul className="list-disc pl-5 [overflow-wrap:anywhere]"><li>{t('owner.becomes', { name: o.to.name })}</li><li>{change(t, o, o.from.name)}</li></ul>
      {o.toMe && <p className="text-soft">{t('owner.alsoNot')}</p>}
      <p className="text-small text-soft">{t('owner.until', { time: format.dateTime(o.until) })}</p>
      <div className="flex flex-wrap gap-2">
        {o.toMe && <><Button variant="primary" busy={accept.busy} onClick={() => void accept.run({ id: o.id, server })}>{t('owner.accept')}</Button><Button busy={decline.busy} onClick={() => void decline.run({ id: o.id })}>{t('owner.decline')}</Button></>}
        {o.fromMe && <Button busy={withdraw.busy} onClick={() => void withdraw.run({ id: o.id })}>{t('owner.withdraw')}</Button>}
      </div>
    </Card>
  );
}

function OfferDialog({ owners, onClose }: { owners: string[]; onClose: () => void }) {
  const t = useT('prm');
  const people = useWish<Person[]>('prm.people.list', {}, { on: live });
  const [person, setPerson] = useState('');
  const [how, setHow] = useState<Offer['how']>('add');
  const [role, setRole] = useState<NonNullable<Offer['role']>>('Administrator');
  const { person: me } = useMe();
  const offer = useAction<{ person: string; name: string; how: string; role?: string }>('prm.ownership.offer', {
    faults: 'inline', invalidate: reads, onDone: onClose, done: (_, i) => t('owner.offered', { name: i.name }),
    ask: (i) => ({ title: t('owner.offerAsk', { name: i.name }), body: t('owner.offerBody'), verb: t('owner.offerSubmit'), keep: t('owner.offerKeep') }),
  });
  return (
    <Dialog open sticky onClose={onClose} title={t('owner.offer')} description={t('owner.offerAbout')}>
      <DialogView state={people} skeleton="text">
        {(all) => {
          const list = all.filter((x) => !x.self && x.state === 'active' && !owners.includes(x.id));
          if (!list.length) return <Notice>{t('owner.nobody')}</Notice>;
          const name = list.find((x) => x.id === person)?.name ?? '';
          return (
            <Form submit={t('owner.offerSubmit')} busy={offer.busy} fault={offer.fault} onCancel={onClose} onSubmit={() => offer.run({ person, name, how, role: how === 'replace' ? role : undefined })}>
              <Field label={t('owner.person')} required><Select value={person} onChange={setPerson} options={list.map((x) => ({ value: x.id, label: x.name, hint: x.login, disabledReason: x.strong ? undefined : t('owner.weak') }))} /></Field>
              <Field label={t('owner.how')} required><Choice label={t('owner.how')} value={how} onChange={setHow} options={(['add', 'replace'] as const).map((h) => ({ value: h, label: t(`owner.ways.${h}`), hint: t(`owner.waysHint.${h}`) }))} /></Field>
              {how === 'replace' && <Field label={t('owner.myRole')} required><Select value={role} onChange={setRole} options={(['Administrator', 'Viewer', ''] as const).map((r) => ({ value: r, label: r || t('owner.noRole') }))} /></Field>}
              {name && <Notice tone="neutral" title={t('owner.changes')}>{t('owner.becomes', { name })} {change(t, { how, role }, me.name)}</Notice>}
            </Form>
          );
        }}
      </DialogView>
    </Dialog>
  );
}
