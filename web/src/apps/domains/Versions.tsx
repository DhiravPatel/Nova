import { Undo2 } from 'lucide-react';
import { useT } from '@/i18n';
import { can, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, List, Section, Time, View } from '@/ui';
import type { Address, Version } from './types.ts';
import { back, live, reads } from './work.tsx';

/** Every earlier state of an address, with the way back. */
export function VersionsPage({ a }: { a: Address }) {
  const t = useT('dom');
  const state = useWish<{ versions: Version[] }>('domains.versions', { id: a.id }, { on: live, keep: true });
  const newest = state.data?.versions.reduce((n, v) => Math.max(n, v.version), 0) ?? 0;
  const restore = useAction<{ id: string; name: string; version: number }>('domains.versions.back', {
    invalidate: reads, done: (_, i) => t('versions.done', { version: i.version }), undo: () => back('domains.versions.back', { id: a.id, name: a.name, version: newest }, a.name),
    ask: () => ({ title: t('versions.ask', { name: a.shown }), body: t('versions.askBody'), verb: t('versions.back'), keep: t('versions.keep') }),
  });
  return (
    <Section title={t('part.versions')} description={t('versions.body')}>
      <View state={state} isEmpty={(d) => !d.versions.length} empty={{ title: t('versions.none') }}>
        {(d) => (
          <List label={t('part.versions')} items={d.versions.toSorted((x, y) => y.version - x.version)} itemKey={(v) => String(v.version)} render={(v) => (
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="min-w-0"><p className="[overflow-wrap:anywhere]">{display(v.what)}</p><p className="text-small text-soft"><Time at={v.at} /> · {display(v.by)}</p></div>
              {v.version === newest ? <Badge tone="success">{t('versions.present')}</Badge> : can('domains.manage') && <Button small icon={Undo2} busy={restore.busy} aria-label={t('versions.backTo', { what: display(v.what) })} onClick={() => restore.run({ id: a.id, name: a.name, version: v.version })}>{t('versions.back')}</Button>}
            </div>
          )} />
        )}
      </View>
    </Section>
  );
}
