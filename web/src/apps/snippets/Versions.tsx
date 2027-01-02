import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Badge, Button, Dialog, DialogView, List, Time } from '@/ui';
import type { Body, Snippet } from './types.ts';

export function Versions({ snippet: s, onClose }: { snippet: Snippet; onClose: () => void }) {
  const t = useT('rbk');
  const list = useWish<(Body & { version: number; name: string; at: string; by: string })[]>('snippets.versions', { id: s.id });
  const back = useAction<{ id: string; version: number }, Snippet>('snippets.restore', { invalidate: ['snippets.list', 'snippets.versions', 'snippets.fill'], done: (_, i) => t('versions.done', { version: i.version }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('versions.of', { name: s.name })} description={s.released ? t('versions.released') : undefined}>
      <DialogView state={list}>
        {(l) => (
          <List label={t('versions.title')} items={l} itemKey={(v) => String(v.version)} render={(v) => (
            <span className="flex flex-wrap items-center gap-2">
              <span className="min-w-40 flex-1"><span className="block">{t('versions.one', { version: v.version, name: v.by })} · <Time at={v.at} /></span><code className="block text-small text-soft [overflow-wrap:anywhere]">{v.command}</code></span>
              {v.version === s.version ? <Badge tone="info">{t('versions.now')}</Badge> : <Button small busy={back.busy} aria-label={t('versions.backNamed', { version: v.version })} onClick={() => void back.run({ id: s.id, version: v.version })}>{t('versions.back')}</Button>}
            </span>
          )} />
        )}
      </DialogView>
    </Dialog>
  );
}
