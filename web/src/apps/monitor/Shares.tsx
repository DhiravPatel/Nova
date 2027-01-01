import { ExternalLink } from 'lucide-react';
import { useT } from '@/i18n';
import { canOpenObject, openObject } from '@/sdk';
import { Disclosure, IconButton, Meter } from '@/ui';
import { plainId, shareName, type Busy, type Share } from './types.ts';

/** Who has how much of something, the largest first, with the parts inside. */
export function Shares({ items, text, total, label }: { items: Share[]; text: (s: Share) => string; total?: number; label: string }) {
  const t = useT('mon');
  const all = total ?? items.reduce((n, s) => n + s.value, 0);
  if (!items.length) return <p className="text-soft">{t('share.nothing')}</p>;
  return (
    <ul aria-label={label} className="flex flex-col gap-3">
      {items.map((s) => {
        const name = shareName(t, s);
        const at = s.object && plainId(s.object);
        const parts = (s.parts ?? []).filter((p) => p.value > 0);
        const inside = s.kind === 'program' ? s.parts?.[0] : undefined;
        return (
          <li key={`${s.kind}/${s.id}`}>
            <div className="flex items-end gap-1">
              <div className="min-w-0 flex-1"><Meter label={inside ? t('share.in', { name, unit: shareName(t, inside) }) : name} value={s.value} max={all} text={text(s)} warnAt={2} dangerAt={2} /></div>
              {at?.id && canOpenObject(at) && at.kind !== 'server' && at.kind !== 'program' && <IconButton small icon={ExternalLink} label={t('share.open', { name })} onClick={() => openObject(at)} />}
            </div>
            {parts.length > 1 && (
              <Disclosure title={t('share.parts', { count: parts.length })}>
                <ul className="flex flex-col gap-1">
                  {parts.map((p) => <li key={`${p.kind}/${p.id}`} className="flex justify-between gap-4"><span className="min-w-0 [overflow-wrap:anywhere]">{shareName(t, p)}</span><span className="text-soft tabular-nums">{text(p)}</span></li>)}
                </ul>
              </Disclosure>
            )}
          </li>
        );
      })}
    </ul>
  );
}

/** Large work that NOVA itself does at the moment. */
export function Work({ work }: { work: Busy[] }) {
  const t = useT('mon');
  if (!work.length) return null;
  return <p>{t('work.now', { list: work.map((w) => w.title || t(`work.${w.kind}`)).join(', ') })}</p>;
}
