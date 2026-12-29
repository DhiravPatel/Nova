import { useState } from 'react';
import { useT } from '@/i18n';
import { can, notifyFault, useWindow, useWish, wish } from '@/sdk';
import { Button, List, Notice, Section, Segmented, Time, View } from '@/ui';
import { ChangeDialog, useSet } from './Row.tsx';
import type { Change, History, Setting } from './types.ts';
import { say, who } from './words.ts';

/** Every change with the person, the time and a way back. */
export function PastPage({ settings, only }: { settings: Setting[]; only?: string }) {
  const t = useT('settings');
  const { params, setParams } = useWindow();
  const server = can('server.settings');
  const scope = server && params.scope !== 'own' ? 'server' : 'own';
  const input = { scope, ...(only ? { key: only } : {}) };
  const id = JSON.stringify(input);
  const first = useWish<History>('settings.history', input, { on: 'setting.changed' });
  const [more, setMore] = useState<{ id: string; pages: History[] }>({ id, pages: [] });
  const [busy, setBusy] = useState(false);
  const pages = more.id === id ? more.pages : [];
  const last = pages.at(-1) ?? first.data;
  const seen = new Set<number>();
  const list = [first.data, ...pages].flatMap((p) => p?.changes ?? []).filter((c) => !seen.has(c.id) && seen.add(c.id));
  const older = async () => {
    setBusy(true);
    try {
      const p = await wish<History>('settings.history', { ...input, before: last?.next }, { reading: true });
      setMore((m) => ({ id, pages: [...(m.id === id ? m.pages : []), p] }));
    } catch (e) {
      notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  const name = settings.find((s) => s.key === only)?.name ?? only;
  return (
    <Section title={t('groups.history')} actions={server && <Segmented label={t('past.scope')} value={scope} onChange={(v) => setParams({ scope: v, key: undefined })} options={[{ value: 'server', label: t('past.server') }, { value: 'own', label: t('past.own') }]} />}>
      {only && <div className="mb-3"><Notice action={{ label: t('past.all'), run: () => setParams({ key: undefined }) }}>{t('past.only', { name })}</Notice></div>}
      <View state={{ ...first, data: first.data && list }} isEmpty={(l) => !l.length} empty={{ title: t('past.empty'), body: t('past.emptyBody') }}>
        {(l) => <List label={t('groups.history')} items={l} itemKey={(c) => String(c.id)} render={(c) => <Entry c={c} s={settings.find((s) => s.key === c.key)} />} />}
      </View>
      {last?.next ? <div className="mt-3"><Button busy={busy} onClick={() => void older()}>{t('past.older')}</Button></div> : null}
    </Section>
  );
}

function Entry({ c, s }: { c: Change; s?: Setting }) {
  const t = useT('settings');
  const d = s ?? { key: c.key, kind: 'text' as const, unit: undefined };
  const text = (v: Change['old']) => (v === undefined ? (s ? say(t, s, s.default) : t('past.start')) : say(t, d, v));
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div className="min-w-0 flex-1 basis-60">
        <p className="[overflow-wrap:anywhere]">{t('past.line', { name: s?.name ?? c.name, old: text(c.old), new: text(c.new) })}</p>
        <p className="text-small text-soft">{c.by ? who(t, c.byName) : t('byNovaName')} · <Time at={c.at} /></p>
        {c.reason && <p className="text-small text-soft [overflow-wrap:anywhere]">{t('past.reason', { reason: c.reason })}</p>}
      </div>
      {s ? s.mayChange && (c.old ?? s.default) !== s.value && <Back c={c} s={s} label={t('past.put', { value: text(c.old) })} /> : <span className="text-small text-soft">{t('past.gone')}</span>}
    </div>
  );
}

function Back({ c, s, label }: { c: Change; s: Setting; label: string }) {
  const set = useSet(s);
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button small busy={set.busy} onClick={() => (s.light ? void set.run({ key: s.key, value: c.old ?? null }) : setOpen(true))}>{label}</Button>
      {open && <ChangeDialog s={s} first={c.old ?? s.default} onClose={() => setOpen(false)} />}
    </>
  );
}
