import { ArrowRight, RefreshCw } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { can, invalidate, useAction, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Card, Dialog, Empty, FaultNotice, Form, JobProgress, KeyValue, Notice, Page, Section, State, Toolbar, View } from '@/ui';
import { Holders, useRole } from './Entrance.tsx';
import type { Address, Adopted, Found, FoundSite, Overview, Server } from './types.ts';
import { waysWords } from './Ways.tsx';
import { BrokenNotice, FilePlace, inContainer, OpenFolders, reads, serverName } from './work.tsx';

/** What other web servers on this server answer (DOM-10). Reading changes nothing. */
export function FoundPage({ o }: { o: Overview }) {
  const t = useT('dom');
  const find = useAction<Record<string, never>, Found>('domains.find', { invalidate: 'domains.overview', done: (r) => t('found.done', { count: r.servers.reduce((n, s) => n + s.sites.length, 0) }) });
  return (
    <Page padded toolbar={<Toolbar label={t('found.title')}><p className="min-w-0 flex-1 text-soft">{t('found.body')}</p><Button icon={RefreshCw} busy={find.busy} onClick={() => find.run({})}>{t('found.again')}</Button></Toolbar>}>
      {!o.servers.length ? <Empty title={t('found.none')} body={t('found.noneBody')} /> : o.servers.map((s) => <OneServer key={`${s.kind} ${s.config}`} s={s} adopted={o.adopted?.filter((x) => x.kind === s.kind) ?? []} />)}
      {o.holders.length > 0 && <Section title={t('holder.title')}><Holders list={o.holders} /></Section>}
    </Page>
  );
}

/** Somebody put it into the list of adopted things. That only marks it. */
function AdoptedMark({ a }: { a?: Adopted }) {
  const t = useT('dom');
  return a ? <Badge>{a.projectName ? t('found.adoptedWith', { project: display(a.projectName) }) : t('found.adopted')}</Badge> : null;
}

function OneServer({ s, adopted }: { s: Server; adopted: Adopted[] }) {
  const t = useT('dom');
  const role = useRole(s);
  const name = serverName(t, s.kind);
  const may = can('domains.adopt');
  const where = inContainer(s);
  const [take, setTake] = useState<FoundSite>();
  // Reading needs no yes; taking over needs a web server that already takes files of NOVA.
  const why = s.kind === 'traefik' ? t('found.onlyLook') : s.broken ? t('role.repair') : s.role === 'watch' ? t('found.roleFirst') : undefined;
  return (
    <Section title={s.version ? t('role.present', { server: name, version: s.version }) : name}
      description={<span className="flex flex-wrap items-center gap-x-3"><State tone={s.running ? 'success' : 'off'}>{t(s.running ? 'server.runs' : 'server.stands')}</State><span>{t(s.installed ? 'role.isOwn' : `role.is.${s.role}`)}</span></span>}
      actions={may && !s.installed && s.kind !== 'traefik' && !where && s.role !== 'replace' ? <Button busy={role.busy} disabledReason={s.role === 'watch' && s.broken ? t('role.repair') : undefined} onClick={() => role.run({ kind: s.kind, role: s.role === 'watch' ? 'add' : 'watch' })}>{t(s.role === 'watch' ? 'role.add' : 'role.watch')}</Button> : undefined}>
      <div className="flex flex-col gap-3">
        {s.broken && <BrokenNotice server={s} broken={s.broken} />}
        <OpenFolders s={s} />
        {role.fault && <FaultNotice fault={role.fault} />}
        {s.kind === 'traefik' && <Notice>{t('found.traefik')}</Notice>}
        {where && <p>{t('entrance.inContainer', { where: display(where) })}</p>}
        {!s.sites.length && !where && <p className="text-soft">{t('found.noSites')}</p>}
        <ul aria-label={t('found.sites', { server: name })} className="grid gap-3 @3xl:grid-cols-2">
          {s.sites.map((x) => (
            <li key={`${x.file} ${x.line}`} className="min-w-0"><Card title={x.names.map(display).join(', ') || t('found.noName')} actions={<AdoptedMark a={adopted.find((a) => a.file === x.file && a.line === x.line)} />}>
              <KeyValue items={[
                { label: t('col.target'), value: x.targets.map(display).join(', ') || '–' },
                { label: t('found.ports'), value: x.ports.join(', ') || '–' },
                ...(x.certificate ? [{ label: t('col.certificate'), value: <span className="font-mono">{display(x.certificate)}</span> }] : []),
                { label: t('found.file'), value: <FilePlace file={x.file} line={x.line} /> },
              ]} />
              {x.special && !x.special.file.startsWith('/') && <Notice title={t('found.onlyShown')}><p className="my-1 font-mono text-small [overflow-wrap:anywhere]">{display(x.special.text)}</p></Notice>}
              {x.special?.file.startsWith('/') && (
                <Notice tone="warning" title={t('found.special')}>
                  <p className="my-1 font-mono text-small [overflow-wrap:anywhere]">{display(x.special.text)}</p>
                  <FilePlace file={x.special.file} line={x.special.line} /><p className="mt-1">{t('found.untouched')}</p>
                </Notice>
              )}
              {may && !x.special && x.names.length > 0 && <div><Button small icon={ArrowRight} disabledReason={why} aria-label={t('adopt.name', { name: x.names[0]! })} onClick={() => setTake(x)}>{t('adopt.verb')}</Button></div>}
            </Card></li>
          ))}
        </ul>
      </div>
      {take && <Adopt s={s} site={take} onClose={() => setTake(undefined)} />}
    </Section>
  );
}

const routeWords = (t: T, a: Address) => a.routes.map((r) => t('adopt.route', { path: display(r.path), target: waysWords(t, r) }));

/** Before and after, side by side. All addresses of a file move together. */
function Adopt({ s, site, onClose }: { s: Server; site: FoundSite; onClose: () => void }) {
  const t = useT('dom');
  const together = s.sites.filter((x) => x.file === site.file);
  const names = [...new Set(together.flatMap((x) => x.names))];
  const main = names[0]!;
  const input = { kind: s.kind, file: site.file, names };
  const look = useWish<{ before: FoundSite[]; after: Address[] }>('domains.entrance.compare', { kind: s.kind, file: site.file });
  const run = useRun<typeof input>('domains.entrance.adopt', () => { invalidate(reads); onClose(); }, () => ({ title: t('adopt.ask', { name: main }), body: t('adopt.askBody', { file: display(site.file) }), verb: t('adopt.verb'), keep: t('adopt.keep') }));
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('adopt.title', { name: display(main) })} description={t('adopt.body', { file: display(site.file) })}>
      {run.job ? <div className="flex flex-col gap-3"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : (
        <View state={look} skeleton="text">
          {(d) => (
            <Form submit={t('adopt.verb')} busy={run.busy} fault={run.fault} onCancel={onClose} cancel={t('adopt.keep')} onSubmit={() => run.go(input)}>
              {names.length > 1 && <Notice title={t('adopt.together', { count: names.length })}>{names.map(display).join(', ')}</Notice>}
              <div className="@container"><div className="grid gap-4 @lg:grid-cols-2">
                <section aria-label={t('adopt.before')}><h3 className="mb-2 font-semibold">{t('adopt.before')}</h3>
                  <ul className="flex flex-col gap-3">{d.before.map((x) => <li key={`${x.file} ${x.line}`} className="rounded-md bg-sunken p-3 [overflow-wrap:anywhere]"><p className="font-semibold">{x.names.map(display).join(', ')}</p>{x.targets.map((y) => <p key={y}>{display(y)}</p>)}<p className="text-small text-soft">{t('adopt.ports', { ports: x.ports.join(', ') })}</p>{x.certificate && <p className="text-small text-soft">{t('adopt.certificate', { file: display(x.certificate) })}</p>}</li>)}</ul></section>
                <section aria-label={t('adopt.after')}><h3 className="mb-2 font-semibold">{t('adopt.after')}</h3>
                  <ul className="flex flex-col gap-3">{d.after.map((a) => <li key={a.name} className="rounded-md bg-sunken p-3 [overflow-wrap:anywhere]"><p className="font-semibold">{a.names.map(display).join(', ')}</p>{routeWords(t, a).map((y) => <p key={y}>{y}</p>)}{a.redirects > 0 && <p>{t('redirect.count', { count: a.redirects })}</p>}<p className="text-small text-soft">{t('adopt.renews')}</p></li>)}</ul></section>
              </div></div>
              <p className="text-soft">{t('adopt.wayBack')}</p>
            </Form>
          )}
        </View>
      )}
    </Dialog>
  );
}
