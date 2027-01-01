import { useEffect, useRef } from 'react';
import { useT } from '@/i18n';
import { Button, Notice, Time } from '@/ui';
import type { Doc } from './docs.ts';
import type { Compare, Engine } from './engine.ts';
import { baseName } from './types.ts';

/** Both versions side by side. The own one can be changed, so taking over single places is merging. */
export function CompareView({ engine, doc, canWrite, onDecide, onSaveAs }: { engine: Engine; doc: Doc; canWrite: boolean; onDecide: (how: 'mine' | 'theirs' | 'later', text: string) => void; onSaveAs?: (text: string) => void }) {
  const t = useT('edt');
  const c = doc.conflict!;
  const box = useRef<HTMLDivElement>(null);
  const cmp = useRef<Compare | null>(null);
  useEffect(() => {
    const x = engine.compare(box.current!, { theirs: c.theirs, mine: c.mine, lang: doc.lang, label: { theirs: t('conflict.theirs'), mine: t('conflict.mine'), keep: t('conflict.keep'), take: t('conflict.take') } });
    cmp.current = x;
    return () => {
      cmp.current = null;
      x.dispose();
    };
  }, [engine]); // eslint-disable-line react-hooks/exhaustive-deps -- a new comparison gets a new key
  const mine = () => cmp.current?.mine() ?? c.mine;
  return (
    <section aria-label={t('conflict.label', { name: baseName(doc.path) })} className="@container absolute inset-0 flex flex-col bg-panel">
      <div className="p-2">
        <Notice tone="warning" title={c.kind === 'draft' ? t('conflict.draft') : c.kind === 'exists' ? t('conflict.exists') : <>{t('conflict.changed')} <Time at={c.file.modifiedAt} /></>}>{t('conflict.body')}</Notice>
      </div>
      {engine.sides && <div aria-hidden className="hidden border-y border-line bg-sunken text-small font-semibold @min-[641px]:flex"><span className="flex-1 px-3 py-1">{t('conflict.theirs')}</span><span className="flex-1 px-3 py-1">{t('conflict.mine')}</span></div>}
      <p className={`border-y border-line bg-sunken px-3 py-1 text-small ${engine.sides ? '@min-[641px]:hidden' : ''}`}>{t('conflict.legend')}</p>
      <div ref={box} className="relative min-h-0 flex-1 overflow-hidden [&>.cm-editor]:h-full" />
      <div className="flex flex-wrap justify-end gap-2 border-t border-line p-2">
        <Button variant="quiet" onClick={() => onDecide('later', mine())}>{t('conflict.later')}</Button>
        <Button onClick={() => onDecide('theirs', mine())}>{t('conflict.takeTheirs')}</Button>
        {canWrite && onSaveAs && <Button onClick={() => onSaveAs(mine())}>{t('conflict.saveAs')}</Button>}
        {canWrite && c.file.writable && <Button variant="primary" busy={doc.saving} onClick={() => onDecide('mine', mine())}>{t('conflict.saveMine')}</Button>}
      </div>
    </section>
  );
}
