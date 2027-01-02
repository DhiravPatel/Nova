import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { openApp, openObject, useAction, useWindow, useWish } from '@/sdk';
import { Badge, Button, CodeBlock, Disclosure, List, Notice, Page, SearchInput, Section, Segmented, State, Time, Toolbar, View } from '@/ui';
import { word } from './shared.tsx';
import type { Accounts as A, LinuxAccount, Rule } from './types.ts';

const list = 'security.accounts.list';
const shows = ['people', 'services', 'all'];
const plain = /^[a-z_][a-z0-9_-]{0,31}$/;

/** Who exists on this server, and who can become root (SEC-12). */
export function Accounts() {
  const t = useT('sec');
  const { params, setParams } = useWindow();
  const find = typeof params.account === 'string' ? params.account : '';
  const show = shows.find((s) => s === params.show) ?? (find ? 'all' : 'people');
  const state = useWish<A>(list, { show }, { on: 'account.changed', keep: true });
  return (
    <Page toolbar={<Toolbar label={t('visit.filter')}><Segmented label={t('acct.show')} value={show} onChange={(v) => setParams({ show: v })} options={shows.map((v) => ({ value: v, label: t(`acct.shows.${v}`) }))} /></Toolbar>}>
      <View state={state}>
        {(a) => {
          const l = a.accounts.filter((x) => !find || x.name.includes(find) || x.full.toLowerCase().includes(find.toLowerCase()));
          const broken = a.rules.filter((r) => r.missing);
          return (
            <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
              <p className="text-read">{t('acct.what')}</p>
              {a.problem && (
                <Notice tone="warning" title={a.problem.message}>
                  <ul>{broken.map((r) => <li key={r.kind + r.name}>{t('acct.missing', { name: r.name, files: r.files.join(', ') || t('acct.noFile') })}</li>)}</ul>
                  <p>{t('acct.missingNext')}</p>
                </Notice>
              )}
              <Section title={t('acct.list', { count: l.length })}>
                {(a.accounts.length > 10 || find) && <div className="mb-2"><SearchInput label={t('acct.search')} value={find} onChange={(v) => setParams({ account: v || undefined }, { replace: true })} /></div>}
                {l.length === 0 ? <p className="text-soft">{find ? t('acct.nothing', { text: find }) : t('acct.none')}</p> : <List label={t('acct.name')} items={l} itemKey={(x) => x.name} render={(x) => <Line a={x} />} />}
              </Section>
              <Section title={t('acct.rules')} description={t('acct.rulesWhat')}>
                {a.rulesProblem ? <Notice tone="warning" title={t('acct.rulesUnread')}>{a.rulesProblem}</Notice>
                  : a.rules.length === 0 ? <p className="text-soft">{t('acct.rulesNone')}</p>
                    : <List label={t('acct.rules')} items={a.rules.map((r, n) => ({ r, n }))} itemKey={(x) => `${x.n}`} render={(x) => <RuleLine r={x.r} />} />}
                {a.files.length > 0 && <p className="text-small text-soft [overflow-wrap:anywhere]">{t('acct.files', { list: a.files.join(', ') })}</p>}
              </Section>
              {a.changes.length > 0 && <Section title={t('acct.changes')}><List label={t('acct.changes')} items={a.changes} itemKey={(c) => c.id} render={(c) => <Change c={c} />} /></Section>}
              {a.since && <p className="text-small text-soft">{t('acct.since')} <Time at={a.since} as="date" />. {t('acct.sinceWhat')}</p>}
            </div>
          );
        }}
      </View>
    </Page>
  );
}

/** group:docker, owns:/etc and so on, in words. */
function way(t: T, s: string): string {
  const [kind, rest] = s.split(/:(.*)/s);
  return t.has(`acct.way.${kind}`) ? t(`acct.way.${kind}`, { name: rest ?? '' }) : s;
}

function Line({ a }: { a: LinuxAccount }) {
  const t = useT('sec');
  const [more, setMore] = useState(false);
  const invalidate = [list, 'security.score.get'];
  const ask = (title: string, verb: string) => ({ title, body: t('acct.askBody'), verb, keep: t('acct.keep') });
  const lock = useAction<{ account: string }, { id: string; running: number }>('security.accounts.lock', {
    invalidate, ask: () => ask(t('acct.lockAsk', { name: a.name }), t('acct.lockGo')), done: (x) => `${t('acct.locked', { name: a.name })}${x.running ? ` ${t('acct.running', { count: x.running })}` : ''}`,
  });
  const leave = useAction<{ account: string; group: string }, { running: number }>('security.accounts.group-remove', { invalidate, ask: (x) => ask(t('acct.leaveAsk', { name: a.name, group: x.group }), t('acct.leaveGo')), done: (_, x) => t('acct.left', { name: a.name, group: x.group }) });
  const groups = a.strong.filter((s) => s.startsWith('group:')).map((s) => s.slice(6));
  const closed = a.ended || (!a.login && a.kind === 'service');
  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-semibold [overflow-wrap:anywhere]">{a.name}</h3>
        {a.full && a.full !== a.name && <span className="text-soft [overflow-wrap:anywhere]">{a.full}</span>}
        <Badge>{t(`acct.kind.${a.kind}`)}</Badge>
        {a.strong.length > 0 && <Badge tone="warning">{t('acct.full')}</Badge>}
        {a.ended && <State tone="blocked">{t(a.locked ? 'acct.isLocked' : 'acct.isEnded')}</State>}
      </div>
      {a.people.length > 0 && <p>{t('acct.person')} {a.people.map((p, i) => <span key={p.id}>{i > 0 && ', '}{p.name}</span>)}</p>}
      <p className="text-small text-soft">
        {t(`acct.password.${a.password}`)}{a.changed && a.password === 'set' && <> {t('acct.changed')} <Time at={a.changed} as="date" /></>}
        {' · '}{a.login ? t('acct.shell', { shell: a.shell }) : t('acct.noShell')}
        {a.kind === 'person' && <>{' · '}{a.seen ? <>{t('acct.seen')} <Time at={a.seen} /></> : t('acct.unseen')}</>}
      </p>
      {a.strong.length > 0 && a.kind !== 'root' && <p className="text-small">{t('acct.because', { list: a.strong.map((s) => way(t, s)).join(', ') })}</p>}
      {a.marks.map((m) => <State key={m} tone={m === 'account-empty-password' || m === 'second-root' ? 'danger' : 'warning'}>{word(t, 'acct.mark', m)}</State>)}
      {a.standard && <p className="text-small text-soft">{t('acct.standard', { provider: a.standard })}</p>}
      <div className="flex flex-wrap gap-2 pt-1">
        {!a.fixed && !closed && <Button small variant="danger" busy={lock.busy} aria-label={t('acct.lockOf', { name: a.name })} onClick={() => lock.run({ account: a.name })}>{t('acct.lock')}</Button>}
        {!a.fixed && groups.map((g) => <Button key={g} small busy={leave.busy} aria-label={t('acct.leaveOf', { name: a.name, group: g })} onClick={() => leave.run({ account: a.name, group: g })}>{t('acct.leave', { group: g })}</Button>)}
        {a.people[0] && <Button small variant="quiet" aria-label={t('acct.toPersonOf', { name: a.people[0].name })} onClick={() => openObject({ kind: 'person', id: a.people[0]!.id, name: a.people[0]!.name })}>{t('acct.toPerson')}</Button>}
        {a.fixed && a.kind === 'service' && a.login && plain.test(a.name) && <Button small aria-expanded={more} aria-label={t('acct.selfOf', { name: a.name })} onClick={() => setMore(!more)}>{t('acct.self')}</Button>}
      </div>
      {a.fixed && a.fixed !== 'root' && (a.kind === 'person' || a.marks.length > 0) && <p className="text-small text-soft">{t(`acct.fixed.${a.fixed}`)}</p>}
      {more && <><p className="text-small">{t('acct.selfWhat')}</p><CodeBlock label={t('acct.self')} text={`sudo usermod --shell /usr/sbin/nologin ${a.name}\nsudo passwd --lock ${a.name}`} /></>}
    </div>
  );
}

/** One rule for raising rights, in a sentence. */
function RuleLine({ r }: { r: Rule }) {
  const t = useT('sec');
  const who = t(`acct.rule.${r.kind}`, { name: r.name });
  const as = r.as.length ? r.as.join(', ') : 'root';
  const some = r.commands.filter((c) => !c.except), not = r.commands.filter((c) => c.except), risky = some.filter((c) => c.root);
  return (
    <div>
      <p className="[overflow-wrap:anywhere]">
        {r.not ? t('acct.ruleNot', { who }) : r.all ? t(r.free ? 'acct.ruleAllFree' : 'acct.ruleAll', { who, as }) : t(r.free ? 'acct.ruleSomeFree' : 'acct.ruleSome', { who, as, count: some.length })}
      </p>
      {r.missing && <State tone="warning">{t('acct.ruleMissing')}</State>}
      {r.root && !r.all && <State tone="warning">{t('acct.ruleRoot')}</State>}
      {!r.all && some.length > 0 && (
        <Disclosure title={t('acct.commands', { count: some.length })} open={risky.length > 0 && some.length < 6}>
          <ul>{some.slice(0, 50).map((c) => <li key={c.text} className="[overflow-wrap:anywhere]"><span className="font-mono text-small">{c.text}</span>{c.root && <span className="text-small text-warning"> – {word(t, 'acct.danger', c.root)}</span>}</li>)}</ul>
          {not.length > 0 && <p className="text-small text-soft [overflow-wrap:anywhere]">{t('acct.except', { list: not.map((c) => c.text).join(', ') })}</p>}
        </Disclosure>
      )}
      <p className="text-small text-soft [overflow-wrap:anywhere]">{r.accounts.length > 0 && r.kind !== 'user' && `${t('acct.reaches', { list: r.accounts.slice(0, 20).join(', ') })} `}{r.hosts.length > 0 && `${t('acct.hosts', { list: r.hosts.join(', ') })} `}{r.files.join(', ')}</p>
      {r.files[0] && (r.missing || (r.root && !r.all)) && <Button small aria-label={t('acct.openFileOf', { file: r.files[0] })} onClick={() => openApp('editor', { path: r.files[0], raised: true })}>{t('acct.openFile')}</Button>}
    </div>
  );
}

function Change({ c }: { c: A['changes'][number] }) {
  const t = useT('sec');
  const back = useAction<{ id: string; account: string }>('security.accounts.back', {
    invalidate: [list, 'security.score.get'], done: () => t('acct.backDone'), ask: () => ({ title: t(`acct.backAsk.${c.what}`, { name: c.account, group: c.group ?? '' }), body: t('acct.backBody'), verb: t('acct.back'), keep: t('acct.keep') }),
  });
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <p className="min-w-0 flex-1 basis-56">{t(`acct.change.${c.what}`, { name: c.account, group: c.group ?? '', by: c.by })} <Time at={c.at} /></p>
      <Button small busy={back.busy} aria-label={t('acct.backOf', { name: c.account })} onClick={() => back.run({ id: c.id, account: c.account })}>{t('acct.back')}</Button>
    </div>
  );
}
