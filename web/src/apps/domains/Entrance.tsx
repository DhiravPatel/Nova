import { DoorOpen } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, invalidate, openApp, useAction, useRun } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Choice, Form, JobProgress, Notice, Section, State } from '@/ui';
import type { Entrance, Holder, Overview, Server } from './types.ts';
import { BrokenNotice, has, inContainer, OpenFolders, reads, serverName } from './work.tsx';

/** True if NOVA can lead visitors: some web server takes its addresses. */
export const ready = (e: Entrance) => !!e.kind && e.role !== 'watch';

/** What receives visitors on this server, and how NOVA may take part. Shown until that is decided. */
export function EntranceSetup({ o }: { o: Overview }) {
  const t = useT('dom');
  const may = can('domains.adopt');
  const present = o.servers.filter((s) => s.kind !== 'traefik' && !s.installed && !inContainer(s));
  const server = present.find((s) => s.running) ?? present[0];
  const elsewhere = o.entrance.elsewhere;
  return (
    <Section title={t('entrance.title')} description={t('entrance.body')}>
      <div className="flex max-w-3xl flex-col gap-4">
        {elsewhere ? <Elsewhere what={elsewhere.what} where={elsewhere.where} holders={o.holders} />
          : server ? <Beside server={server} may={may} />
            : o.offers.length ? <Install offers={o.offers} may={may} />
              : <Notice tone="warning" title={t('entrance.nothing')}>{t('entrance.nothingBody')}</Notice>}
        {!elsewhere && !server && o.holders.length > 0 && <Holders list={o.holders} />}
      </div>
    </Section>
  );
}

function Elsewhere({ what, where, holders }: { what: string; where: string; holders: Holder[] }) {
  const t = useT('dom');
  const container = holders.some((h) => h.container);
  return (
    <>
      <Notice tone="warning" title={t('entrance.elsewhere', { what: serverName(t, what) })}>
        <p>{t(container ? 'entrance.inContainer' : 'entrance.outside', { where: display(where) })}</p>
        <p>{t('entrance.free')}</p>
        {container && has('containers') && <div className="mt-2"><Button small onClick={() => openApp('containers', { container: holders.find((h) => h.container)!.container })}>{t('entrance.showContainer')}</Button></div>}
      </Notice>
      <Holders list={holders} />
    </>
  );
}

/** Who holds the two doors for web pages. */
export function Holders({ list }: { list: Holder[] }) {
  const t = useT('dom');
  if (!list.length) return null;
  return (
    <ul aria-label={t('holder.title')} className="flex flex-col gap-1">
      {list.map((h) => <li key={`${h.address} ${h.port}`}>{t(h.container ? 'holder.container' : 'holder.program', { port: String(h.port), program: display(h.program) })} <span className="text-soft">{t(h.port === 443 ? 'holder.encrypted' : 'holder.plain')}</span></li>)}
    </ul>
  );
}

function Install({ offers, may }: { offers: string[]; may: boolean }) {
  const t = useT('dom');
  const [kind, setKind] = useState(offers[0]!);
  const run = useRun<{ kind: string }>('domains.entrance.install', () => invalidate(reads), () => ({ title: t('entrance.askInstall', { server: serverName(t, kind) }), body: t('entrance.askInstallBody'), verb: t('entrance.install', { server: serverName(t, kind) }), keep: t('entrance.keep'), danger: false }));
  if (run.job) return <><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></>;
  if (!may) return <Notice title={t('entrance.ask')}>{t('entrance.askBody')}</Notice>;
  return (
    <div className="rounded-md border border-line bg-raised p-4">
      <h3 className="mb-2 flex items-center gap-2 font-semibold"><DoorOpen size={18} aria-hidden className="text-soft" />{t('entrance.none')}</h3>
      <Form submit={t('entrance.install', { server: serverName(t, kind) })} busy={run.busy} fault={run.fault} onSubmit={() => run.go({ kind })}>
        <p>{t('entrance.what')}</p>
        {offers.length > 1
          ? <Choice label={t('entrance.kind')} value={kind} onChange={setKind} options={offers.map((value) => ({ value, label: serverName(t, value), hint: t(t.has(`entrance.hint.${value}`) ? `entrance.hint.${value}` : 'entrance.hint.other') }))} />
          : <p className="text-soft">{t(t.has(`entrance.hint.${kind}`) ? `entrance.hint.${kind}` : 'entrance.hint.other')}</p>}
        <ul className="list-disc pl-5 text-soft"><li>{t('entrance.does1')}</li><li>{t('entrance.does2')}</li><li>{t('entrance.does3')}</li></ul>
      </Form>
    </div>
  );
}

/** Beside a web server that somebody else has set up: look only, or add own files (DOM-10). */
function Beside({ server: s, may }: { server: Server; may: boolean }) {
  const t = useT('dom');
  const [role, setRole] = useState<'watch' | 'add'>('watch');
  const name = serverName(t, s.kind);
  const set = useRole(s);
  return (
    <div className="flex flex-col gap-4 rounded-md border border-line bg-raised p-4">
      <h3 className="flex flex-wrap items-center gap-2 font-semibold"><DoorOpen size={18} aria-hidden className="text-soft" />{t('role.present', { server: name, version: s.version })} <State tone={s.running ? 'success' : 'warning'}>{t(s.running ? 'server.runs' : 'server.stands')}</State></h3>
      {s.broken && <BrokenNotice server={s} broken={s.broken} />}
      <OpenFolders s={s} />
      {may ? (
        <Form submit={t(role === 'add' ? 'role.add' : 'role.watch')} busy={set.busy} fault={set.fault} disabledReason={role === 'watch' ? t('role.already') : s.broken ? t('role.repair') : undefined} onSubmit={() => set.run({ kind: s.kind, role })}>
          <Choice<'watch' | 'add'> label={t('role.label')} value={role} onChange={setRole} options={(['watch', 'add'] as const).map((value) => ({ value, label: t(`role.${value}Name`), hint: t(`role.${value}Hint`, { server: name }) }))} />
          {role === 'add' && <Changes server={s} />}
        </Form>
      ) : <Notice title={t('entrance.ask')}>{t('entrance.askBody')}</Notice>}
    </div>
  );
}

export function Changes({ server: s }: { server: Server }) {
  const t = useT('dom');
  return (
    <div><h4 className="font-semibold">{t('role.changes')}</h4>
      <ul className="list-disc pl-5"><li>{t(s.kind === 'caddy' ? 'role.changesLine' : 'role.changesFile', { file: display(s.config) })}</li><li>{t('role.changesTest')}</li><li>{t('role.changesStay')}</li>{s.kind === 'apache' && <li>{t('role.changesApache')}</li>}</ul>
    </div>
  );
}

export function useRole(s: Pick<Server, 'kind'>) {
  const t = useT('dom');
  const words = { server: serverName(t, s.kind) };
  return useAction<{ kind: string; role: 'watch' | 'add' }>('domains.entrance.role', {
    faults: 'inline', invalidate: reads, done: (_, i) => t(`role.${i.role}Done`, words),
    ask: (i) => ({ title: t(`role.${i.role}Ask`, words), body: t(`role.${i.role}AskBody`, words), verb: t(`role.${i.role}`), keep: t('role.keep'), danger: false }),
  });
}
