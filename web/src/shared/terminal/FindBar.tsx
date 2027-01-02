import { ArrowDown, ArrowUp, ChevronsDown, ChevronsUp, Regex, X } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format } from '@/sdk';
import { IconButton, SearchInput } from '@/ui';
import type { Found } from './find.ts';

/** Search in the saved output. It begins at the bottom, because what one looks for has usually just passed by. */
export function FindBar({ found: f, first, steps, lines, onSeek, onStep, onClose }: {
  found: Found & { at: number; full: boolean; cut: boolean }; first: { text: string; pattern: boolean }; steps: boolean; lines?: number;
  onSeek: (o: { text?: string; pattern?: boolean; by?: 1 | -1 }) => void; onStep: (by: -1 | 1) => boolean; onClose: () => void;
}) {
  const t = useT('trm');
  const [text, setText] = useState(first.text);
  const [pattern, setPattern] = useState(first.pattern);
  const count = f.wrong ? t('find.wrong') : !text ? '' : !f.hits.length ? t('find.none') : f.more ? t('find.more', { at: f.at + 1, count: format.number(f.hits.length) }) : t('find.at', { at: f.at + 1, count: format.number(f.hits.length) });
  // Only where it matters: at the oldest place, or if nothing was found.
  const note = f.full ? t('find.full') : f.cut && text && f.at >= f.hits.length - 1 ? t('find.cut', { lines: format.number(lines ?? 10_000) }) : '';
  return (
    <div role="search" aria-label={t('find.label')} className="flex shrink-0 flex-wrap items-center gap-1 border-b border-line bg-sunken px-2 py-1" onKeyDown={(e) => {
      if (e.key === 'Escape') onClose();
      else if (e.key === 'Enter' && (e.target as HTMLElement).tagName === 'INPUT') onSeek({ by: e.shiftKey ? -1 : 1 });
      else return;
      e.preventDefault();
      e.stopPropagation();
    }}>
      <div className="min-w-40 flex-1"><SearchInput label={t('find.text')} value={text} autoFocus landmark={false} delayMs={80} onChange={(v) => { setText(v); onSeek({ text: v }); }} /></div>
      <IconButton small icon={Regex} label={t('find.pattern')} pressed={pattern} onClick={() => { setPattern(!pattern); onSeek({ pattern: !pattern }); }} />
      <span role="status" className="px-1 text-small text-soft tabular-nums">{count}</span>
      <IconButton small icon={ArrowUp} label={t('find.older')} disabledReason={f.hits.length ? undefined : t('find.none')} onClick={() => onSeek({ by: 1 })} />
      <IconButton small icon={ArrowDown} label={t('find.newer')} disabledReason={f.hits.length ? undefined : t('find.none')} onClick={() => onSeek({ by: -1 })} />
      {steps && <><IconButton small icon={ChevronsUp} label={t('menu.stepUp')} onClick={() => onStep(-1)} /><IconButton small icon={ChevronsDown} label={t('menu.stepDown')} onClick={() => onStep(1)} /></>}
      <IconButton small icon={X} label={t('find.close')} onClick={onClose} />
      {note && <p className="basis-full text-small text-soft">{note}</p>}
    </div>
  );
}
