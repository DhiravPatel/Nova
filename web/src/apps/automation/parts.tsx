import { useT } from '@/i18n';
import { format } from '@/sdk';
import { Badge, State, Tooltip } from '@/ui';
import type { Brief, Run, RunState, Schedule, What } from './types.ts';

const tones = { planned: 'busy', running: 'busy', retrying: 'busy', succeeded: 'success', failed: 'danger', stopped: 'off', interrupted: 'warning', skipped: 'off', missed: 'warning' } as const;

export function StateOf({ run }: { run: Pick<Brief, 'state' | 'waits' | 'until' | 'slow'> }) {
  const t = useT('aut');
  return (
    <span className="inline-flex min-w-0 items-center gap-2">
      <State tone={tones[run.state]}>{run.waits ? t(`waits.${run.waits}`, { time: run.until ? format.ago(run.until) : '' }) : t(`state.${run.state}`)}</State>
      {run.slow && <Tooltip text={t('slowHint')}><span><Badge tone="warning">{t('slow')}</Badge></span></Tooltip>}
    </span>
  );
}

/** Running now, resting, or how the last run ended. */
export function StandOf({ of: s }: { of: Schedule }) {
  const t = useT('aut');
  if (s.running) return <StateOf run={s.running} />;
  if (s.held) return <State tone="danger">{t('state.held')}</State>;
  if (s.paused) return <State tone="off">{t('state.paused')}</State>;
  return s.last ? <StateOf run={s.last} /> : <State tone="off">{t('state.ready')}</State>;
}

export const over = (s: RunState) => !['planned', 'running', 'retrying'].includes(s);
export const workOf = (w: What) => (w.kind === 'request' ? `${w.request?.method ?? ''} ${w.request?.url ?? ''}` : (w.command ?? ''));
export const span = (seconds: number) => format.duration(seconds * 1000);
export const began = (r: Pick<Run, 'began' | 'planned'>) => r.began ?? r.planned;

/** A moment in the zone of a schedule, because an error of a day or a zone is only visible there. */
export function inZone(at: string, zone: string): string {
  try {
    return new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone: zone, timeZoneName: 'short' }).format(new Date(at));
  } catch {
    return format.dateTime(at);
  }
}
