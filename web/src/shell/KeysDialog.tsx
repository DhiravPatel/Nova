import { useEffect, useState } from 'react';
import { setLook, useLook, type Look } from '@/sdk/look.ts';
import { notify } from '@/sdk/notices.ts';
import { useStore } from '@/sdk/store.ts';
import { shortcuts } from '@/sdk/window.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Button, Dialog, Empty, Keys, LinkButton, Notice, SearchInput, Select } from '@/ui';
import { desk, frontOf } from './desk.ts';
import { commands, equal, fixed, groupOf, ids, keysFrom, keysOf, problemOf, startKeys, type CommandId } from './keymap.ts';
import { keysOpen, recording } from './panels.ts';
import { useShell } from './texts.ts';

/** Every shortcut that works now, and the place where the person changes them (DSK-14). */
export function KeysDialog() {
  const c = useCore();
  const open = useStore(keysOpen);
  return <Dialog open={open} onClose={() => keysOpen.set(false)} title={c('keys.title')}>{open && <Body />}</Dialog>;
}

const shown: Partial<Record<CommandId, string>> = { search: 'openSearch', keys: 'this' };
interface Line { group: string; label: string; keys: string; also?: string; id?: CommandId }

function Body() {
  const c = useCore();
  const t = useShell();
  const l = useLook();
  const front = useStore(desk, (d) => frontOf(d)?.id);
  const mine = useStore(shortcuts);
  const [text, setText] = useState('');
  const [edit, setEdit] = useState<CommandId | null>(null);
  const name = (id: CommandId) => (['spaces', 'spaceNext', 'spacePrevious', 'quick', 'copyLink', 'help'].includes(id) ? t(`keys.${id}`) : c(`keys.${shown[id] ?? id}`));
  const solid = (group: string, label: string, keys: string, also?: string): Line => ({ group, label, keys, also });
  const rows = [
    ...mine.filter((s) => s.window === front).map((s) => solid('window', s.label, s.keys)),
    ...ids.map((id): Line => ({ group: groupOf(id), label: name(id), keys: keysOf(id, l), id })),
    solid('everywhere', c('keys.dialog'), 'Escape'), solid('everywhere', c('keys.confirm'), 'mod+Enter'), solid('everywhere', c('keys.undo'), 'mod+z'), solid('everywhere', t('keys.lock'), fixed.lock),
    solid('windows', c('keys.out'), fixed.out, fixed.outToo), solid('spaces', t('keys.spaceNumber'), 'alt+1'),
    solid('lists', c('keys.listOpen'), 'Enter'), solid('lists', c('keys.listMenu'), 'alt+Enter'), solid('lists', c('keys.listSelect'), 'Space'), solid('lists', c('keys.listAll'), 'mod+a'),
  ].filter((r) => r.label.toLowerCase().includes(text.trim().toLowerCase()));
  if (edit) return <Record id={edit} name={name} onClose={() => setEdit(null)} />;
  const changed = Object.keys(l.keys).length > 0 || l.preset !== 'nova';
  const resetAll = () => {
    const before = { preset: l.preset, keys: l.keys };
    setLook({ preset: 'nova', keys: {} });
    notify({ text: t('keys.resetDone'), undo: () => setLook(before) });
  };
  return (
    <>
      <div className="mb-3"><SearchInput label={c('keys.search')} value={text} onChange={setText} delayMs={0} autoFocus /></div>
      {!text && (
        <div className="mb-4 flex flex-wrap items-center gap-x-3 gap-y-1">
          <span>{t('keys.preset')}</span>
          <Select small label={t('keys.preset')} value={l.preset} onChange={(preset: Look['preset']) => setLook({ preset })} options={(['nova', 'editor', 'minimal'] as const).map((v) => ({ value: v, label: t(`keys.presets.${v}`) }))} />
          {changed && <LinkButton onClick={resetAll}>{t('keys.resetAll')}</LinkButton>}
          <p className="w-full text-small text-soft">{t('keys.presetHint')}</p>
        </div>
      )}
      {!rows.length && <Empty title={c('keys.none')} action={{ label: c('view.clear'), run: () => setText('') }} />}
      {['window', 'everywhere', 'windows', 'spaces', 'lists'].map((g) => {
        const some = rows.filter((r) => r.group === g);
        return some.length > 0 && (
          <section key={g} className="mb-4"><h3 className="mb-1 text-small font-semibold text-soft">{g === 'spaces' ? t('keys.spacesGroup') : c(`keys.${g}`)}</h3>
            <ul>{some.map((r) => (
              <li key={r.label + r.keys} className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line py-1.5">
                <span className="min-w-32 flex-1">{r.label}</span>
                <span className="flex items-center gap-1.5">{r.keys ? <Keys keys={r.keys} /> : <span className="text-soft">{t('keys.off')}</span>}{r.also && <><span className="text-small text-soft">{t('keys.outToo')}</span><Keys keys={r.also} /></>}</span>
                {r.id && <span className={cx('flex items-center gap-1', 'max-sm:w-full')}>
                  <Button small variant="quiet" aria-label={t('keys.changeFor', { name: r.label })} onClick={() => setEdit(r.id!)}>{t('keys.change')}</Button>
                  {r.id in l.keys && <Button small variant="quiet" aria-label={t('keys.resetFor', { name: r.label })} onClick={() => putBack(r.id!, l)}>{t('keys.reset')}</Button>}
                </span>}
              </li>
            ))}</ul>
          </section>
        );
      })}
    </>
  );
}

function putBack(id: CommandId, l: Look) {
  const { [id]: _, ...keys } = l.keys;
  // Another action may have taken the standard combination meanwhile; it gives it back.
  const start = startKeys(id, l.preset);
  for (const other of ids) if (other !== id && start && keys[other] && equal(keys[other], start)) delete keys[other];
  setLook({ keys });
}

function Record({ id, name, onClose }: { id: CommandId; name: (id: CommandId) => string; onClose: () => void }) {
  const c = useCore();
  const t = useShell();
  const l = useLook();
  const [keys, setKeys] = useState<string | null>(null);
  useEffect(() => {
    if (keys !== null) return;
    recording.set(true);
    const down = (e: KeyboardEvent) => {
      if (e.key === 'Tab' && !e.ctrlKey && !e.altKey && !e.metaKey) return; // the way to the buttons stays open
      e.preventDefault();
      e.stopPropagation();
      if (e.key === 'Escape' && !e.ctrlKey && !e.altKey && !e.metaKey) return onClose();
      if (e.key === 'Backspace' && !e.ctrlKey && !e.altKey && !e.metaKey) {
        setLook({ keys: { ...l.keys, [id]: '' } });
        return onClose();
      }
      const k = keysFrom(e);
      if (k) setKeys(k);
    };
    addEventListener('keydown', down, true);
    return () => {
      recording.set(false);
      removeEventListener('keydown', down, true);
    };
  }, [keys, id, l.keys, onClose]);
  const p = keys === null ? null : problemOf(keys, id, l);
  const use = (k: string, from?: CommandId) => {
    const next = { ...l.keys, [id]: k, ...(from && { [from]: '' }) };
    if (equal(k, commands[id]) && l.preset === 'nova') delete (next as Record<string, string>)[id];
    setLook({ keys: next });
    onClose();
  };
  return (
    <div>
      <p className="font-semibold">{t('keys.press', { name: name(id) })}</p>
      <p className="mb-4 text-soft">{t('keys.pressHint')}</p>
      <div role="status" className="flex min-h-14 items-center justify-center rounded-md border border-dashed border-edge p-3">
        {keys !== null && <span className="flex items-center gap-2"><span className="text-soft">{t('keys.pressed')}</span><Keys keys={keys} /></span>}
      </div>
      {p && (
        <div className="mt-3">
          <Notice tone="warning">
            {p.kind === 'taken' ? <><p>{t('keys.taken', { name: name(p.by) })}</p><p>{t('keys.takenNext')}</p></>
              : p.kind === 'reserved' ? <><p>{t('keys.reserved')}</p><p className="flex items-center gap-2">{t('keys.reservedNext')} <Keys keys={p.free} /></p></>
                : t(`keys.${p.kind}`)}
          </Notice>
        </div>
      )}
      <div className="mt-4 flex flex-wrap justify-end gap-2">
        <Button onClick={onClose}>{c('cancel')}</Button>
        {keys !== null && <Button onClick={() => setKeys(null)}>{t('keys.again')}</Button>}
        {keys !== null && !p && <Button variant="primary" autoFocus onClick={() => use(keys)}>{t('keys.use')}</Button>}
        {keys !== null && p?.kind === 'taken' && <Button variant="primary" onClick={() => use(keys, p.by)}>{t('keys.take', { name: name(p.by) })}</Button>}
        {p?.kind === 'reserved' && <Button variant="primary" onClick={() => use(p.free)}><span className="flex items-center gap-2">{t('keys.use')} <Keys keys={p.free} /></span></Button>}
      </div>
    </div>
  );
}
