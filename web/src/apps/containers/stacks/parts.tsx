import { useT } from '@/i18n';
import { useWindow } from '@/sdk';
import { Badge, Button, Code, List, Notice, State } from '@/ui';
import { compare, near } from './compare.ts';
import type { File, Part, PartDone, StackPlan } from './types.ts';

const tones = { keep: 'neutral', start: 'info', create: 'info', settings: 'warning', image: 'warning', again: 'warning', remove: 'danger', orphan: 'neutral' } as const;
const states = { healthy: 'success', running: 'success', finished: 'off', removed: 'off', waiting: 'off', kept: 'warning', failed: 'danger', unhealthy: 'danger' } as const;

/** The state of a part after work, as a word with its symbol. */
export function PartState({ state }: { state: string }) {
  const t = useT('ctr');
  return <State tone={states[state as 'healthy'] ?? 'neutral'}>{t.has(`stacks.partState.${state}`) ? t(`stacks.partState.${state as 'healthy'}`) : state}</State>;
}

/** What will happen with each part, before anything does. */
export function PlanView({ plan }: { plan: StackPlan }) {
  const t = useT('ctr');
  const still = plan.parts.every((p) => p.action === 'keep' || p.action === 'orphan') && !plan.networks.length && !plan.volumes.length;
  return (
    <div className="flex flex-col gap-3">
      {still && <p className="text-soft">{t('stacks.same')}</p>}
      <List label={t('stacks.plan')} items={plan.parts} itemKey={(p) => `${p.service} ${p.container?.id ?? ''}`} render={(p) => <PlanRow part={p} />} />
      {plan.networks.length > 0 && <p>{t('stacks.newNetworks', { names: plan.networks.join(', '), count: plan.networks.length })}</p>}
      {plan.volumes.length > 0 && <p>{t('stacks.newVolumes', { names: plan.volumes.join(', '), count: plan.volumes.length })}</p>}
    </div>
  );
}

function PlanRow({ part: p }: { part: Part }) {
  const t = useT('ctr');
  return (
    <div className="flex flex-col gap-0.5">
      <div className="flex flex-wrap items-center gap-2"><span className="font-semibold [overflow-wrap:anywhere]">{p.service}</span><Badge tone={tones[p.action]}>{t(`stacks.action.${p.action}`)}</Badge>{p.byHand && <Badge tone="warning">{t('stacks.byHand')}</Badge>}</div>
      {p.image && <span className="text-small text-soft"><Code>{p.image}</Code>{p.fetch && ` ${t('stacks.fetch')}`}</span>}
      {p.changed.length > 0 && <span className="text-small">{t('stacks.changed', { names: p.changed.join(', ') })}</span>}
      {p.foreign && p.action !== 'keep' && <span className="text-small text-soft">{t('stacks.foreign')}</span>}
      {p.build && <span className="text-small text-danger">{t('stacks.noBuild')}</span>}
      {!!p.keeps?.length && <span className="text-small text-soft">{t('stacks.keeps', { names: p.keeps.join(', ') })}</span>}
    </div>
  );
}

/** What became of each part, with the way to its log. */
export function DoneView({ parts }: { parts: PartDone[] }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  return (
    <List label={t('stacks.result')} items={parts} itemKey={(p) => p.service} render={(p) => (
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="font-semibold [overflow-wrap:anywhere]">{p.service}</span><PartState state={p.state} />
        {p.detail && <span className="basis-full text-small text-soft [overflow-wrap:anywhere]">{p.detail}</span>}
        {p.container && ['failed', 'unhealthy'].includes(p.state) && <Button small aria-label={t('stacks.logOf', { name: p.service })} onClick={() => setParams({ container: p.container!.id, tab: 'logs', from: 'start' })}>{t('stacks.log')}</Button>}
      </div>
    )} />
  );
}

/** The difference between the files of two versions. The sign tells it, not only the colour. */
export function FilesDiff({ before, after }: { before: File[]; after: File[] }) {
  const t = useT('ctr');
  const names = [...new Set([...before, ...after].map((f) => f.name))];
  const text = (l: File[], n: string) => l.find((f) => f.name === n)?.text ?? '';
  const changed = names.filter((n) => text(before, n) !== text(after, n));
  if (!changed.length) return <Notice>{t('stacks.noDiff')}</Notice>;
  return (
    <div className="flex flex-col gap-3">
      {changed.map((n) => (
        <figure key={n} className="min-w-0">
          <figcaption className="mb-1 text-small text-soft">{n}</figcaption>
          <div role="region" tabIndex={0} aria-label={t('stacks.diffOf', { name: n })} className="max-h-96 overflow-auto rounded-md border border-line bg-sunken py-1 font-mono text-small">
            <div className="w-max min-w-full">
              {near(compare(text(before, n), text(after, n))).map((l, i) => (l === null ? <div key={i} aria-hidden className="px-3 text-soft">…</div> : (
                <div key={i} className={`px-3 whitespace-pre ${l.kind === 'gone' ? 'bg-danger/10' : l.kind === 'new' ? 'bg-success/10' : ''}`}>
                  <span aria-hidden className="mr-2 select-none">{l.kind === 'gone' ? '−' : l.kind === 'new' ? '+' : ' '}</span>{l.kind !== 'same' && <span className="sr-only">{t(`stacks.line.${l.kind}`)} </span>}{l.text || ' '}
                </div>
              )))}
            </div>
          </div>
        </figure>
      ))}
    </div>
  );
}
