import { useT } from '@/i18n';
import { ask, drafts, isCancelled, notifyFault, notify, toFault, useWish } from '@/sdk';
import { CodeBlock, Notice, State } from '@/ui';
import { NoAnswer, openPreview, type OpenInput } from './border.ts';
import type { Open, Port, Reach } from './types.ts';

const tones = { inside: 'success', private: 'info', public: 'warning' } as const;

export function ReachOf({ reach }: { reach: Reach }) {
  const t = useT('prv');
  return <State tone={tones[reach]}>{t(`reach.${reach}`)}</State>;
}

/** What a program is for people. */
export function useWords() {
  const t = useT('prv');
  return (p: Port) => (p.hidden ? t('hidden') : p.kind.id === 'program' ? p.unit.kind === 'service' ? p.unit.name.replace(/\.service$/, '') : p.program || t('kind.program') : t(`kind.${p.kind.id as 'node'}`));
}

export const usualPlace = (): 'window' | 'tab' => (drafts.get<string>('prv-where')?.value === 'tab' ? 'tab' : 'window');
export const keepPlace = (w: 'window' | 'tab') => drafts.set('prv-where', w);

/** The gate did not answer: with a tunnel, its port is usually missing there. */
export function TunnelHint({ gate, retry }: { gate: number; retry: () => void }) {
  const t = useT('prv');
  // The browser's end of the tunnel can have another number than NOVA has on the server.
  const { data: c } = useWish<{ port: number; sshPort: number; account: string; address: string }>('ins.connection.get', {});
  const here = Number(location.port) || 8443;
  const to = c?.account && c.address ? `${c.sshPort === 22 ? '' : `-p ${c.sshPort} `}${c.account}@${c.address}` : t('tunnel.server');
  return (
    <Notice tone="warning" title={t('tunnel.title')} action={{ label: t('again'), run: retry }}>
      <p>{t('tunnel.body', { port: String(gate) })}</p>
      <div className="mt-2 text-ink"><CodeBlock label={t('tunnel.command')} wrap text={`ssh -L ${here}:127.0.0.1:${c?.port ?? here} -L ${gate}:127.0.0.1:${gate} ${to}`} /></div>
    </Notice>
  );
}

/** Asks before another preview is closed, because both would share cookies and storage. */
export function useOpen() {
  const t = useT('prv');
  const open = async (input: OpenInput): Promise<Open | undefined> => {
    try {
      return await openPreview(input);
    } catch (e) {
      const f = toFault(e);
      if (f.code !== 'PRV-ONE-AT-A-TIME') throw e;
      const yes = await ask({
        title: t('replace.title', { port: String(f.data?.['port'] ?? '') }), body: t('replace.body', { port: String(input.port) }), verb: t('replace.verb', { port: String(input.port) }), keep: t('replace.keep'),
      });
      return yes === 'yes' ? openPreview({ ...input, replace: true }) : undefined;
    }
  };
  /** Call it directly from a click, or the browser refuses the new tab. */
  const inTab = async (input: OpenInput) => {
    const tab = window.open('about:blank', '_blank');
    if (!tab) return notify({ tone: 'warning', text: t('tab.refused') });
    tab.opener = null; // the page must not reach NOVA through it
    try {
      const o = await open({ ...input, where: 'tab' });
      if (o) tab.location.replace(o.address);
      else tab.close();
    } catch (e) {
      tab.close();
      if (e instanceof NoAnswer) notify({ tone: 'warning', text: t('tunnel.title') });
      else if (!isCancelled(e)) notifyFault(e);
    }
  };
  return { open, inTab };
}
