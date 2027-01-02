import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Button, KeyValue, Notice, Page, Section, State, Time, View } from '@/ui';
import { LinkDialog, useLink } from './Link.tsx';
import type { Machine } from './types.ts';

/** What kind of machine this is, and where it stands (CLD-01). */
export function MachinePage() {
  const t = useT('cld');
  const { setParams } = useWindow();
  const wall = useCan('cloud.firewall');
  const settings = useCan('server.settings');
  const state = useWish<Machine>('cloud.get', {}, { keep: true, on: 'setting.changed' });
  const again = useAction<Record<string, never>, Machine>('cloud.again', { invalidate: 'cloud.get' });
  const some = (l?: string[] | null) => (l?.length ? l.join(', ') : t('machine.none'));
  return (
    <Page>
      <View state={state}>
        {(m) => {
          const s = m.self;
          const memory = m.memory ? format.bytes(m.memory, { binary: true }) : m.size ? `${m.size.memory} GiB` : '';
          const cores = m.cores || m.size?.cores || 0;
          const facts = [cores > 0 && t('machine.cores', { count: cores }), memory && t('machine.memory', { memory })].filter(Boolean).join(', ');
          return (
            <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
              <div className="flex flex-wrap items-start justify-between gap-4">
                <div className="min-w-0 flex-1 basis-64">
                  <h2 className="text-title">{m.provider ? t(m.place ? 'machine.at' : 'machine.by', { name: m.name, place: m.place }) : t('machine.unknown')}</h2>
                  {facts && <p className="text-read">{facts}{m.burst && `. ${t('machine.burst')}`}</p>}
                  {!m.provider && <p>{t('machine.unknownWhat')}</p>}
                </div>
                {m.provider && m.on && <Button busy={again.busy} onClick={() => again.run({})}>{t('machine.again')}</Button>}
              </div>
              {m.problem && <Notice tone="warning" title={m.problem.message}>{m.problem.next ?? t('machine.measured')}</Notice>}
              {m.provider && !m.on && <Notice tone="info" title={t('machine.off')} action={settings ? { label: t('machine.settings'), run: () => openApp('settings', { group: 'server.CLD' }) } : undefined}>{t('machine.offWhat')}</Notice>}
              {!!s?.secrets?.length && <Notice tone="danger" title={t('machine.secrets')}>{t('machine.secretsWhat', { kinds: s.secrets.map((k) => (t.has(`kind.${k}`) ? t(`kind.${k}`) : k)).join(', ') })}</Notice>}
              {s && (
                <Section title={t('machine.facts')} description={m.at && <>{t('machine.said')} <Time at={m.at} /></>}>
                  <KeyValue items={[
                    { label: t('machine.id'), value: s.id, copy: s.id },
                    { label: t('machine.kind'), value: s.kind || t('machine.notTold') },
                    { label: t('machine.region'), value: [s.region, s.zone].filter(Boolean).join(', ') || t('machine.notTold') },
                    { label: t('machine.public'), value: some(s.public) }, { label: t('machine.private'), value: some(s.private) },
                    { label: t('machine.startup'), value: s.startupKnown ? t(s.startup ? 'machine.startupYes' : 'machine.startupNo') : t('machine.notTold') },
                    { label: t('machine.role'), value: s.roleKnown ? s.role || t('machine.none') : t('machine.notTold') },
                  ]} />
                </Section>
              )}
              {m.provider && <Section title={t('machine.unseen')}><p>{t(m.linked ? 'machine.unseenLinked' : 'machine.unseenWhat')}</p></Section>}
              {wall && m.provider && <Access canLink={m.canLink} />}
              <div className="flex flex-wrap gap-2">
                {wall && <Button onClick={() => setParams({ tab: 'firewall' })}>{t('machine.toWall')}</Button>}
                <Button onClick={() => setParams({ tab: 'rescue' })}>{t('machine.toRescue')}</Button>
              </div>
            </div>
          );
        }}
      </View>
    </Page>
  );
}

/** The access to the provider: what NOVA may do there, and how to end it. */
function Access({ canLink }: { canLink: boolean }) {
  const t = useT('cld');
  const may = useCan('cloud.link');
  const { data } = useLink();
  const [open, setOpen] = useState(false);
  const off = useAction('cloud.link.remove', { invalidate: ['cloud.*'], done: () => t('link.removed'), ask: () => ({ title: t('link.removeAsk'), body: t('link.removeBody'), verb: t('link.remove'), keep: t('link.keep') }) });
  const l = data?.link;
  return (
    <Section title={t('link.title')} description={t('link.what')} actions={may && data && canLink && <><Button onClick={() => setOpen(true)}>{t(l ? 'link.renew' : 'link.add')}</Button>{l && <Button busy={off.busy} onClick={() => off.run({})}>{t('link.remove')}</Button>}</>}>
      {data && (l
        ? <p><State tone="success">{t('link.on', { name: l.name })}</State> <span className="text-small text-soft">{t('link.by', { name: l.by })} <Time at={l.at} /></span></p>
        : <p>{t(canLink ? 'link.off' : 'link.cannot')}</p>)}
      {open && data && <LinkDialog data={data} onClose={() => setOpen(false)} />}
    </Section>
  );
}
