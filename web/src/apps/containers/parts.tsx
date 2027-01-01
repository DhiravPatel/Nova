import { useT } from '@/i18n';
import { format, useCan, useWindow } from '@/sdk';
import { Badge, Code, List, State, type MenuItem } from '@/ui';
import { CirclePause, FileText, Play, RotateCw, Settings2, Square, SquareArrowOutUpRight, SquareTerminal, Trash2 } from 'lucide-react';
import { useContainers } from './Act.tsx';
import type { Finding, Port, Row, State as S, Verb } from './types.ts';

const tones = { created: 'neutral', starting: 'busy', healthy: 'success', running: 'success', unhealthy: 'danger', paused: 'off', stopped: 'off', crashed: 'danger', looping: 'danger', removed: 'off' } as const;

/** The state in words, with the reason of the last end. */
export function StateOf({ state, reason, code, crashes }: { state: S; reason?: string; code?: number; crashes?: number }) {
  const t = useT('ctr');
  const why = state === 'looping' ? t('why.looping', { count: Math.max(3, crashes ?? 0) }) : reason ? t(`why.${reason as 'asked'}`, { code: code ?? 0 }) : '';
  const text = t(`state.${state}`) + (why && `, ${why}`);
  return <span title={text} className="min-w-0 max-w-full"><State tone={tones[state]}>{text}</State></span>;
}

export const running = (r: Row) => r.status === 'running' || r.status === 'restarting';
export const portText = (p: Port) => (p.port ? `${p.address && !['0.0.0.0', '::'].includes(p.address) ? `${p.address.includes(':') ? `[${p.address}]` : p.address}:` : ''}${p.port}` : '');
export const portsOf = (r: { ports: Port[] }) => [...new Set(r.ports.map(portText).filter(Boolean))].join(', ');

/** Everything that can be done with one container or a whole project. */
export function useMenu(open: (r: Row, tab?: string) => void, viewOnly: (engine: string) => boolean) {
  const t = useT('ctr');
  const { act, remove } = useContainers();
  const { setParams } = useWindow();
  const may = useCan('containers.lifecycle');
  const logs = useCan('containers.logs');
  const shell = useCan('containers.exec');
  const create = useCan('containers.create');
  const drop = useCan('containers.delete');
  /** Why a container cannot be changed here, whoever asks. */
  const locked = (rows: Row[]) => (rows.some((r) => viewOnly(r.engine)) ? t('no.view') : rows.some((r) => r.release) ? t('no.release') : rows.find((r) => r.tool) ? t('no.tool', { tool: rows.find((r) => r.tool)!.tool! }) : undefined);
  const removal = (rows: Row[]): MenuItem => ({ label: t('remove.do'), icon: Trash2, danger: true, run: () => remove(rows), disabledReason: !drop ? t('no.right') : locked(rows) });
  const item = (verb: Verb, icon: typeof Play, rows: Row[], project?: string): MenuItem => ({
    label: t(`verb.${verb}`), icon, run: () => act({ verb, rows, project }),
    disabledReason: !may ? t('no.right') : locked(rows),
  });
  const verbs = (rows: Row[], project?: string): MenuItem[] => {
    const on = rows.filter(running);
    const paused = rows.filter((r) => r.status === 'paused');
    const off = rows.filter((r) => !on.includes(r) && !paused.includes(r));
    return [
      ...(off.length ? [item('start', Play, off, project)] : []), ...(paused.length ? [item('unpause', Play, paused, project)] : []),
      ...(on.length ? [item('restart', RotateCw, on, project), item('stop', Square, on, project), item('pause', CirclePause, on, project)] : []),
    ];
  };
  return {
    verbs,
    removal,
    locked,
    /** What belongs to one container beside starting and stopping it. */
    more: (r: Row): MenuItem[] => ['divider', ...(r.kept ? [] : [{ label: t('change.menu'), icon: Settings2, run: () => setParams({ container: r.id, view: 'change' }), disabledReason: !create ? t('no.right') : locked([r]) }]), removal([r])],
    one: (r: Row): MenuItem[] => [
      { label: t('open'), icon: SquareArrowOutUpRight, run: () => open(r) }, { label: t('tab.logs'), icon: FileText, run: () => open(r, 'logs'), disabledReason: logs ? undefined : t('no.logs') },
      ...(r.status === 'running' ? [{ label: t('tab.shell'), icon: SquareTerminal, run: () => open(r, 'shell'), disabledReason: shell ? undefined : t('no.right') }] : []), 'divider', ...verbs([r]),
    ],
  };
}

/** What a container may do on this server, in plain words. */
export function Findings({ list }: { list: Finding[] }) {
  const t = useT('ctr');
  return (
    <List label={t('rights.list')} items={list} itemKey={(f) => `${f.rule} ${f.setting} ${f.value} ${f.detail}`} render={(f) => (
      <div className="flex flex-col gap-0.5">
        <div className="flex flex-wrap items-center gap-2"><span className="font-semibold">{t(`rule.${f.rule as 'privileged'}.title`)}</span><Badge tone={f.critical ? 'danger' : f.others === 'refused' ? 'warning' : 'neutral'}>{t(f.critical ? 'rights.full' : f.others === 'refused' ? 'rights.border' : 'rights.hint')}</Badge></div>
        <span>{t(`rule.${f.rule as 'privileged'}.risk`)}</span>
        <span className="text-small text-soft">{t(`rule.${f.rule as 'privileged'}.better`)}</span>
        <span className="text-small text-soft"><Code>{f.setting}{f.value && `: ${f.value}`}</Code></span>
      </div>
    )} />
  );
}

export const memory = (r: Row, used?: number) => (used === undefined ? '' : r.memoryLimit ? `${format.bytes(used, { binary: true })} / ${format.bytes(r.memoryLimit, { binary: true })}` : format.bytes(used, { binary: true }));
