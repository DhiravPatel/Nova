import { tr } from '@/i18n';
import { invalidate, notify, notifyFault, useAction, useWish, wish, type WishState } from '@/sdk';
import { baseOf, display, parentOf } from './names.ts';
import type { Favourite, Label, Marks } from './types.ts';

const t = (k: string, v?: Record<string, string | number>) => tr('fil', k, v);
const again = () => invalidate(['files.marks', 'files.labelled', 'files.label.items']);
const act = (fn: () => Promise<unknown>) => void fn().then(again, notifyFault);

/** Favourites, recent items and labels of this person (FIL-16). */
export const useMarks = (): WishState<Marks> => useWish<Marks>('files.marks', {}, { keep: true, on: ['file.renamed', 'file.moved', 'file.trashed', 'file.deleted', 'project.*'] });
export const useLabelled = (folder: string, enabled: boolean) => useWish<Record<string, string[]>>('files.labelled', { path: folder }, { keep: true, enabled, on: ['file.renamed', 'file.moved'] });

export const favour = (paths: string[], position?: number) => act(async () => {
  for (const path of paths) await wish('files.favourite.add', { path, ...(position === undefined ? {} : { position }) });
  notify({ tone: 'success', text: t('side.added', { name: display(baseOf(paths[0]!)), count: paths.length }), key: 'favourite' });
});
export const change = (id: string, patch: { name?: string; path?: string; position?: number }) => act(() => wish('files.favourite.update', { id, ...patch }));
export const forget = (f: Favourite) => act(async () => {
  await wish('files.favourite.remove', { id: f.id });
  notify({ text: t('side.removed', { name: f.name }), key: 'favourite', undo: f.gone ? undefined : () => wish('files.favourite.add', { path: f.path, name: f.name, position: f.position }).then(again, notifyFault) });
});

/** Only for the person: nobody else can read what was opened. */
export const opened = (path: string) => void wish('files.recent.add', { path }).then(() => invalidate('files.marks'), () => undefined);
export const clearRecent = () => act(() => wish('files.recent.clear', {}));
export const pauseRecent = (paused: boolean) => act(() => wish('files.recent.pause', { paused }));

export const setLabel = (label: Label, paths: string[], on: boolean) => act(() => wish('files.label.set', { label: label.id, paths, on }));
export const dropLabel = (label: Label) => act(async () => {
  await wish('files.label.remove', { id: label.id });
  notify({ text: t('label.removed', { name: label.name }), key: 'label' });
});
export const saveLabel = { use: (onDone: (l: Label) => void) => useAction<{ id?: string; name: string; colour: string; project?: string }, Label>('files.label.save', { faults: 'inline', onDone: (l) => { again(); onDone(l); } }) };

export const colours = ['graphite', 'blue', 'teal', 'green', 'amber', 'orange', 'red', 'magenta'] as const;
export const nearest = (path: string) => display(parentOf(path));
