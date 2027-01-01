import { useT } from '@/i18n';
import { can, openApp, useWish } from '@/sdk';
import { Button, CodeBlock, KeyValue, Page, Section, State, Time, View } from '@/ui';
import { has, real, Trouble, useShop } from './shop.tsx';
import type { Auto, Overview } from './types.ts';

/** PKG-05: the mechanism of the system, shown and watched. */
export function Automatic() {
  const state = useWish<Overview>('packages.overview', {}, { on: ['update.*', 'package.*', 'job.*'] });
  return <Page padded><View state={state} skeleton="text">{(o) => <About o={o} a={o.auto} />}</View></Page>;
}

function About({ o, a }: { o: Overview; a: Auto }) {
  const t = useT('packages');
  const { stop, plan } = useShop();
  const may = can('packages.auto');
  const last = real(a.lastAt), next = real(a.nextAt);
  const packages = [{ name: a.package }];
  const cause = a.failed === 'disk' && has('disks') ? { label: t('plan.clean'), run: () => openApp('disks', { tab: 'rescue' }) } : undefined;
  return (
    <>
      {o.autoProblem && <div className="mb-6"><Trouble tone="danger" fault={o.autoProblem} action={cause}>{a.failed === 'sources' && <p>{t('auto.sources')}</p>}</Trouble></div>}
      <Section title={t('auto.title')} description={t('auto.body')} actions={may && o.family === 'apt' && (
        a.installed ? <Button disabledReason={stop} onClick={() => plan({ do: 'remove', packages }, true)}>{t('auto.off')}</Button>
          : <Button variant="primary" disabledReason={stop} onClick={() => plan({ do: 'install', packages }, true)}>{t('auto.on')}</Button>
      )}>
        <div className="flex flex-col gap-4">
          <State tone={a.on ? 'success' : 'off'}>{t(a.on ? 'auto.isOn' : a.installed ? 'auto.isPaused' : 'auto.isOff')}</State>
          {a.installed && <KeyValue items={[
            { label: t('auto.mechanism'), value: a.mechanism }, { label: t('auto.which'), value: t(`auto.what.${a.which || 'custom'}`) },
            { label: t('auto.next'), value: next ? <Time at={next} as="dateTime" /> : t('auto.noNext') }, { label: t('auto.last'), value: last ? <Time at={last} as="dateTime" /> : t('auto.noLast') },
            { label: t('auto.changed'), value: a.last.length ? a.last.join(', ') : t('auto.nothing') },
            { label: t('auto.restart'), value: a.restart ? t('auto.restarts', { known: String(!!a.restartAt), at: a.restartAt ?? '' }) : t('auto.neverRestarts') },
            { label: t('auto.skips'), value: a.skips.length ? a.skips.join(', ') : t('auto.nothing') },
          ]} />}
          {a.installed && !a.skips.length && a.on && <p className="max-w-prose">{t('auto.advice')}</p>}
        </div>
      </Section>
      <Section title={t('auto.terminal')} description={t(`auto.terminalBody.${o.family}`)}>
        <CodeBlock label={t('auto.command')} text={o.family === 'apt' ? 'sudo dpkg-reconfigure unattended-upgrades\nsudoedit /etc/apt/apt.conf.d/50unattended-upgrades' : 'sudo dnf install dnf-automatic\nsudoedit /etc/dnf/automatic.conf\nsudo systemctl enable --now dnf-automatic.timer'} />
      </Section>
    </>
  );
}
