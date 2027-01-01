import { ChevronDown, Plus } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { askForAccess, format, useAction, useCan, useMe, useWindow, useWish } from '@/sdk';
import { Badge, Breadcrumbs, Button, Card, Code, KeyValue, List, Menu, Notice, Page, scopeInside, scopeLabel, Section, State, Time, Toolbar, View, type MenuItem } from '@/ui';
import { GroupsDialog, LinkAccount } from './Account.tsx';
import { EndDialog, GiveDialog, ScopeDialog } from './Give.tsx';
import { LeavePage } from './Leave.tsx';
import type { Access, LinuxAccount, Person, PersonPage } from './types.ts';
import { accessLine, accessName, FullControl, live, reads, StateMark, useParams, useRoles } from './work.tsx';
import { WhyDialog } from './Why.tsx';

/** One person, or with no `id` the person who looks. */
export function PersonView({ id }: { id?: string }) {
  const t = useT('prm');
  const { p, go } = useParams();
  const { setTitle } = useWindow();
  const state = useWish<PersonPage>('prm.person.get', id ? { person: id } : {}, { on: live });
  const name = state.data?.person.name ?? '';
  const manage = useCan('people.manage');
  useEffect(() => {
    if (id) setTitle(name);
    return () => setTitle('');
  }, [id, name, setTitle]);
  if (id && p.leave && state.data?.person.may) return <LeavePage person={state.data.person} how={p.leave === 'remove' ? 'remove' : 'suspend'} />;
  return (
    <Page padded toolbar={id ? <Toolbar label={t('person.place')}><Breadcrumbs label={t('person.place')} parts={[{ label: t(manage ? 'tabs.people' : 'tabs.access'), go: () => go({}) }, { label: name || t('person.one') }]} /></Toolbar> : undefined}>
      <View state={state} skeleton="text">{(d) => <Body d={d} />}</View>
    </Page>
  );
}

type Open = { kind: 'give' | 'link' | 'groups' | 'why' } | { kind: 'change' | 'scope' | 'end' | 'again'; access: Access };

function Body({ d }: { d: PersonPage }) {
  const t = useT('prm');
  const { set } = useParams();
  const { person: x } = d;
  const [open, setOpen] = useState<Open>();
  const close = () => setOpen(undefined);
  const roles = useRoles().data;
  const accounts = useWish<LinuxAccount[]>('prm.accounts.list', {}, { enabled: x.may });
  const groups = accounts.data?.find((a) => a.name === x.account)?.groups;
  const back = useAction<{ person: string; name: string }>('prm.person.back', {
    invalidate: reads, done: () => t('leave.backDone', { name: x.name }),
    ask: () => ({ title: t('leave.backAsk', { name: x.name }), body: t('leave.backBody'), verb: t('leave.back'), keep: t('leave.backKeep'), danger: false }),
  });
  const active = x.state === 'active';
  return (
    <div className="mx-auto max-w-3xl">
      <Section title={x.name} description={x.self ? t('person.self') : undefined} actions={<Button onClick={() => setOpen({ kind: 'why' })}>{t('why.open')}</Button>}>
        {!active && <div className="mb-3"><Notice tone="warning" title={t('person.suspended', { name: x.name })} action={x.may ? { label: t('leave.back'), run: () => back.run({ person: x.id, name: x.name }) } : undefined}>{t('person.suspendedBody')}</Notice></div>}
        <KeyValue items={[
          { label: t('people.state'), value: <StateMark p={x} /> },
          { label: t('person.login'), value: <Code>{x.login}</Code> },
          { label: t('person.strong'), value: <State tone={x.strong ? 'success' : 'warning'}>{t(x.strong ? 'person.strongYes' : 'person.strongNo')}</State> },
          { label: t('people.seen'), value: x.seenAt ? <Time at={x.seenAt} /> : t('people.never') },
          { label: t('person.sessions'), value: t('person.sessionCount', { count: d.sessions }) },
          ...(x.endsAt ? [{ label: t('people.ends'), value: <Time at={x.endsAt} as="dateTime" /> }] : []),
        ]} />
      </Section>
      <Section title={t('access.title')} description={t('access.about')} actions={x.may && active ? <Button icon={Plus} variant="primary" onClick={() => setOpen({ kind: 'give' })}>{t('give.open')}</Button> : undefined}>
        {!x.access.length ? <p className="text-soft">{t('access.none')}</p> : (
          <div className="grid gap-3">{x.access.map((a) => <AccessCard key={a.id} a={a} person={x} whole={!!roles?.find((r) => r.name === a.role)?.whole} onOpen={(kind) => setOpen({ kind, access: a })} />)}</div>
        )}
        {!x.may && !x.self && <p className="mt-2 text-soft">{t('access.above')}</p>}
      </Section>
      <Section title={t('account.title')} description={t('account.about')} actions={x.may ? <>{groups && <Button onClick={() => setOpen({ kind: 'groups' })}>{t('groups.open')}</Button>}<Button onClick={() => setOpen({ kind: 'link' })}>{t('account.link')}</Button></> : undefined}>
        <p className="mb-2">{x.account ? <Code>{x.account}</Code> : <span className="text-soft">{t('account.missing')}</span>}</p>
        <FullControl account={x.account} why={x.fullControl}>{t('account.fullBody')}</FullControl>
      </Section>
      <Section title={t('history.title')} description={t('history.about')}>
        {!d.history.length ? <p className="text-soft">{t('history.none')}</p> : (
          <List label={t('history.title')} items={d.history} itemKey={(a) => a.id} render={(a) => (
            <div className="flex flex-wrap items-center gap-2">
              <div className="min-w-0 flex-1 basis-56">
                <p className="[overflow-wrap:anywhere]">{accessLine(t, a)}</p>
                <p className="text-small text-soft">{t(`history.${a.endedWhy ?? 'removed'}`, { from: format.date(a.since), to: format.date(a.endedAt ?? a.since), by: a.endedBy ?? t('history.nova') })}</p>
              </div>
              {x.may && active && a.role && a.role !== 'Owner' && !a.raised && <Button small onClick={() => setOpen({ kind: 'again', access: a })} aria-label={t('history.restoreName', { what: accessLine(t, a) })}>{t('history.restore')}</Button>}
            </div>
          )} />
        )}
      </Section>
      {x.may && (
        <Section title={t('leave.title')} description={t('leave.about')}>
          <div className="flex flex-wrap gap-2">
            {active && <Button disabledReason={x.onlyOwner ? t('person.onlyOwner') : undefined} onClick={() => set({ leave: 'suspend' })}>{t('leave.suspend')}</Button>}
            <Button variant="danger" disabledReason={x.onlyOwner ? t('person.onlyOwner') : undefined} onClick={() => set({ leave: 'remove' })}>{t('leave.remove')}</Button>
          </div>
        </Section>
      )}
      {open?.kind === 'give' && <GiveDialog person={x} onClose={close} />}
      {open?.kind === 'change' && <GiveDialog person={x} from={open.access} replace onClose={close} />}
      {open?.kind === 'again' && <GiveDialog person={x} from={open.access} onClose={close} />}
      {open?.kind === 'scope' && <ScopeDialog person={x} access={open.access} onClose={close} />}
      {open?.kind === 'end' && <EndDialog person={x} access={open.access} needed={!!roles?.find((r) => r.name === open.access.role)?.needsEnd} onClose={close} />}
      {open?.kind === 'link' && <LinkAccount person={x} onClose={close} />}
      {open?.kind === 'groups' && groups && <GroupsDialog person={x} groups={groups} onClose={close} />}
      {open?.kind === 'why' && <WhyDialog person={x} onClose={close} />}
    </div>
  );
}

function AccessCard({ a, person, whole, onOpen }: { a: Access; person: Person; whole: boolean; onOpen: (kind: 'change' | 'scope' | 'end') => void }) {
  const t = useT('prm');
  const me = useMe();
  const end = useAction<{ person: string; name: string; access: string }>('prm.access.end', {
    invalidate: reads, done: () => t('access.ended', { what: accessName(t, a), name: person.name }),
    ask: () => ({ title: t('access.endAsk', { what: accessName(t, a), name: person.name }), body: t('access.endBody', { scope: scopeInside(a.scope) }), verb: t('access.end'), keep: t('access.endKeep') }),
  });
  const keep = useAction<{ person: string; name: string; access: string }>('prm.access.keep', { invalidate: reads, done: () => t('review.kept') });
  const last = a.role === 'Owner' && person.onlyOwner ? t('person.onlyOwner') : undefined;
  const items: MenuItem[] = [
    ...(a.role ? [{ label: t('give.changeRole'), disabledReason: last, run: () => onOpen('change') }] : []),
    ...(whole ? [] : [{ label: t('scope.open'), run: () => onOpen('scope') }]),
    { label: t('end.open'), disabledReason: last, run: () => onOpen('end') },
    'divider',
    { label: t('access.end'), danger: true, disabledReason: last, run: () => end.run({ person: person.id, name: person.name, access: a.id }) },
  ];
  // Nobody makes their own right longer; the way is a request, which somebody else answers.
  const longer = person.self && a.until && !a.raised && a.permission && !me.permissions.includes('people.manage');
  return (
    <Card title={a.role ?? t('access.single', { permission: a.permission ?? '' })} actions={person.may && !a.raised ? <Menu align="end" trigger={<Button small icon={ChevronDown} aria-label={t('access.actionsOf', { what: accessLine(t, a) })}>{t('access.actions')}</Button>} items={items} /> : undefined}>
      <p className="[overflow-wrap:anywhere]">{scopeLabel(a.scope)}</p>
      {a.except.length > 0 && <p className="text-small text-soft">{t('access.except', { list: format.list(a.except.map(scopeLabel)) })}</p>}
      <div className="flex flex-wrap gap-2">
        {a.until && <Badge tone={new Date(a.until).getTime() - Date.now() < 7 * 86_400_000 ? 'warning' : 'neutral'}>{t('access.until', { time: format.dateTime(a.until) })}</Badge>}
        {a.raised && <Badge tone="warning">{t('access.raised')}</Badge>}
        {a.empty && <Badge>{t('access.empty')}</Badge>}
      </div>
      <p className="text-small text-soft">{t('access.source', { by: a.by, date: format.date(a.since) })} {a.reason && t('access.reason', { reason: a.reason })}</p>
      {a.review && (
        <Notice tone="warning" title={t('review.title')} action={person.may ? { label: t('review.keep'), run: () => void keep.run({ person: person.id, name: person.name, access: a.id }) } : undefined}>{t(`review.${a.review}`, { name: person.name })}</Notice>
      )}
      {longer && <Button small className="self-start" onClick={() => askForAccess({ permission: a.permission!, object: a.scope.kind === 'everything' ? undefined : a.scope })}>{t('access.longer')}</Button>}
    </Card>
  );
}
