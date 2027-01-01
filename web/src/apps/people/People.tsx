import { UserPlus } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Badge, Button, Notice, Page, scopeLabel, SearchInput, Segmented, State, Table, Time, Toolbar, View, type Column } from '@/ui';
import { InviteDialog, LinkDialog } from './Invite.tsx';
import type { Invitation, Invitations, Invited, Person } from './types.ts';
import { accessLine, live, StateMark, useParams } from './work.tsx';

const has = (search: string, ...words: (string | undefined)[]) => words.join('\n').toLowerCase().includes(search.trim().toLowerCase());

const toReview = (x: Person) => x.access.some((a) => a.review);

export function PeoplePage() {
  const t = useT('prm');
  const { p, set } = useParams();
  const search = String(p.search ?? '');
  const people = useWish<Person[]>('prm.people.list', {}, { on: live });
  const invites = useWish<Invitations>('prm.invites.list', {}, { on: ['person.*'] });
  const invitations = p.view === 'invitations';
  const open = invites.data?.invitations.filter((i) => i.state === 'open').length ?? 0;
  const invite = () => set({ invite: true });
  const clear = () => set({ search: undefined }, { replace: true });
  const columns: Column<Person>[] = [
    { id: 'name', header: t('people.name'), value: (x) => x.name },
    { id: 'state', header: t('people.state'), value: (x) => x.state, width: 120, cell: (x) => <StateMark p={x} /> },
    { id: 'access', header: t('people.access'), value: (x) => x.access.map((a) => accessLine(t, a)).join('; '), cell: (x) => (x.access.length ? <span className="truncate">{x.access.map((a) => accessLine(t, a)).join('; ')}</span> : <span className="text-soft">{t('people.nothing')}</span>) },
    { id: 'ends', header: t('people.ends'), value: (x) => x.endsAt, width: 120, hideBelow: 700, cell: (x) => (x.endsAt ? <Time at={x.endsAt} /> : t('people.noEnd')) },
    { id: 'seen', header: t('people.seen'), value: (x) => x.seenAt, width: 130, hideBelow: 600, cell: (x) => (x.seenAt ? <Time at={x.seenAt} /> : t('people.never')) },
  ];
  return (
    <Page toolbar={
      <Toolbar label={t('tabs.people')}>
        <Segmented label={t('people.view')} value={invitations ? 'invitations' : 'people'} onChange={(v) => set({ view: v === 'people' ? undefined : v, search: undefined })} options={[{ value: 'people', label: t('people.people') }, { value: 'invitations', label: t('people.invitations', { count: open }) }]} />
        <SearchInput label={t('people.search')} value={search} onChange={(v) => set({ search: v || undefined }, { replace: true })} />
        <Toolbar.Space />
        <Button variant="primary" icon={UserPlus} onClick={invite}>{t('invite.open')}</Button>
      </Toolbar>
    }>
      {invitations
        ? <InvitationList state={invites} search={search} clear={clear} onInvite={invite} />
        : (
          <>
          {people.data?.some(toReview) && <div className="p-3 pb-0"><Notice tone="warning" title={t('review.list', { count: people.data.filter(toReview).length })}>{t('review.listBody', { names: format.list(people.data.filter(toReview).map((x) => x.name)) })}</Notice></div>}
          <View state={{ ...people, data: people.data?.filter((x) => (search ? has(search, x.name, x.login, x.account, ...x.roles) : true)) }}
            isEmpty={(l) => (search ? !l.length : l.every((x) => x.self))} search={{ text: search, clear }}
            empty={{ title: t('people.empty'), body: t('people.emptyBody'), action: { label: t('invite.open'), icon: UserPlus, run: invite } }}>
            {(rows) => (
              <Table label={t('tabs.people')} rows={rows} rowKey={(x) => x.id} columns={columns} summary={t('people.count', { count: rows.length })} onOpen={(x) => set({ person: x.id })}
                menu={([x]) => (x ? [{ label: t('people.show'), run: () => set({ person: x.id }) }, ...(x.may ? ['divider' as const, x.state === 'active' ? { label: t('leave.open'), danger: true, disabledReason: x.onlyOwner ? t('person.onlyOwner') : undefined, run: () => set({ person: x.id, leave: 'suspend' }) } : { label: t('leave.look'), run: () => set({ person: x.id }) }] : [])] : [])} />
            )}
          </View>
          </>
        )}
      {p.invite === true && <InviteDialog info={invites.data} onClose={() => set({ invite: undefined }, { replace: true })} />}
    </Page>
  );
}

const tones = { open: 'info', expired: 'warning', withdrawn: 'off', declined: 'off', accepted: 'success' } as const satisfies Record<Invitation['state'], string>;

function InvitationList({ state, search, clear, onInvite }: { state: ReturnType<typeof useWish<Invitations>>; search: string; clear: () => void; onInvite: () => void }) {
  const t = useT('prm');
  const { go } = useParams();
  const [link, setLink] = useState<Invited>();
  const again = useAction<{ id: string; name: string }, Invited>('prm.invite.again', {
    invalidate: 'prm.invites.list', onDone: setLink,
    ask: (i) => ({ title: t('invite.againAsk', { name: i.name }), body: t('invite.againBody'), verb: t('invite.again'), keep: t('invite.againKeep') }),
  });
  const withdraw = useAction<{ id: string; name: string }>('prm.invite.withdraw', { invalidate: 'prm.invites.list', done: (_, i) => t('invite.withdrawn', { name: i.name }) });
  const columns: Column<Invitation>[] = [
    { id: 'name', header: t('people.name'), value: (i) => i.name },
    { id: 'state', header: t('people.state'), value: (i) => i.state, width: 150, cell: (i) => <State tone={tones[i.state]}>{t(i.state === 'open' && i.openedAt ? 'invite.state.opened' : `invite.state.${i.state}`)}</State> },
    { id: 'access', header: t('people.access'), value: (i) => accessLine(t, i) },
    { id: 'until', header: t('invite.until'), value: (i) => i.until, width: 130, hideBelow: 600, cell: (i) => (i.state === 'open' ? <Time at={i.until} /> : '–') },
    { id: 'by', header: t('invite.by'), value: (i) => i.by, width: 130, hideBelow: 760 },
  ];
  return (
    <>
      <View state={{ ...state, data: state.data && { ...state.data, invitations: state.data.invitations.filter((i) => !search || has(search, i.name, i.email, i.role)) } }}
        isEmpty={(d) => !d.invitations.length} search={{ text: search, clear }} empty={{ title: t('invite.none'), body: t('invite.noneBody'), action: { label: t('invite.open'), icon: UserPlus, run: onInvite } }}>
        {(d) => (
          <Table label={t('invite.list')} rows={d.invitations} rowKey={(i) => i.id} columns={columns} summary={t('invite.count', { count: d.invitations.length })}
            menu={([i]) => (!i ? [] : [
              ...(i.state === 'open' || i.state === 'expired' ? [{ label: t('invite.again'), run: () => again.run({ id: i.id, name: i.name }) }] : []),
              ...(i.state === 'open' ? [{ label: t('invite.withdraw'), danger: true, run: () => withdraw.run({ id: i.id, name: i.name }) }] : []),
              ...(i.person ? [{ label: t('people.show'), run: () => go({ person: i.person }) }] : []),
            ])} />
        )}
      </View>
      {link && <LinkDialog made={link} onClose={() => setLink(undefined)} />}
    </>
  );
}

/** What is given, in the words of the invitation. */
export function InvitationFacts({ i }: { i: Invitation }) {
  const t = useT('prm');
  return (
    <Notice tone="neutral" title={accessLine(t, i)}>
      {i.except.length > 0 && <>{t('access.except', { list: format.list(i.except.map(scopeLabel)) })} </>}
      {i.accessUntil && <Badge>{t('access.until', { time: format.dateTime(i.accessUntil) })}</Badge>}
    </Notice>
  );
}
