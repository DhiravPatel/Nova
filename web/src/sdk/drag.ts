import { useRef, useState, type DragEvent } from 'react';
import { tr } from '@/i18n';
import { can } from './me.ts';
import { listApps, openApp, type AppDef, type FileUse } from './apps.ts';
import { notify } from './notices.ts';

/*
 * Files of the server between applications (FIL-23). Only the places travel,
 * never the contents: whoever receives them reads them later, with the rights
 * of the person. "Send to" is the same for keyboards and phones.
 *
 *   An application that can use files says so in its definition:
 *     accepts: [{ id: 'import', label: 'app.accepts.import', fits: (f) => f.length === 1, open: ([f]) => ({ file: f!.path }) }]
 *   A part of a window that takes a drop itself:
 *     const drop = useFileDrop({ label: (f) => t('drop.copy'), fits, onFiles });
 *     <div {...drop.props}>{drop.over && <p role="status">{drop.over}</p>}</div>
 *   A list that gives files away:
 *     onDrag={(e, rows) => startFileDrag(e, rows.map((r) => ({ path: r.path, folder: r.isFolder })))}
 */

export interface FileRef {
  /** As the server wrote it. Show it with care: names can hold anything. */
  path: string;
  folder?: boolean;
}

/** A list of paths as JSON. */
export const filesType = 'application/x-nova-files';
const foldersType = 'application/x-nova-folders';

// While something hovers, browsers tell only the types and not the data. In
// the same page NOVA knows it anyway.
let flying: FileRef[] | null = null;

export function startFileDrag(e: DragEvent, files: FileRef[], effect: DataTransfer['effectAllowed'] = 'copyMove'): void {
  e.dataTransfer.setData(filesType, JSON.stringify(files.map((f) => f.path)));
  e.dataTransfer.setData(foldersType, JSON.stringify(files.filter((f) => f.folder).map((f) => f.path)));
  e.dataTransfer.effectAllowed = effect;
  flying = files;
  addEventListener('dragend', () => { flying = null; }, { once: true, capture: true });
}

const list = (text: string): string[] => {
  try {
    const l: unknown = JSON.parse(text);
    return Array.isArray(l) ? l.filter((p): p is string => typeof p === 'string' && p.startsWith('/')) : [];
  } catch {
    return [];
  }
};

/** The files of a drop, or null if it is something else. */
export function droppedFiles(d: DataTransfer): FileRef[] | null {
  const paths = list(d.getData(filesType));
  if (!paths.length) return null;
  const folders = new Set(list(d.getData(foldersType)));
  return paths.map((path) => ({ path, folder: folders.has(path) }));
}

export const holdsFiles = (d: DataTransfer): boolean => d.types.includes(filesType);

export interface Receiver { app: AppDef; use: FileUse }
/** What the applications of this person can do with these files. */
export const receivers = (files: FileRef[], except?: string): Receiver[] =>
  files.length === 0 ? [] : listApps().flatMap((app) => (app.id === except ? [] : app.accepts ?? []).filter((use) => (!use.permission || can(use.permission)) && (use.fits?.(files) ?? true)).map((use) => ({ app, use })));

export const sendFiles = (r: Receiver, files: FileRef[]): boolean => openApp(r.app.id, r.use.open(files), { newWindow: r.use.newWindow });

/** FIL-23-E1 with the applications that can. */
export function cannotUse(files: FileRef[], here?: string): void {
  const other = receivers(files, here)[0];
  notify({
    tone: 'warning', key: 'drop', text: tr('core', 'drop.unfit'),
    action: other && { label: tr('core', 'drop.instead', { name: tr(other.app.id, other.app.title) }), run: () => void sendFiles(other, files) },
  });
}

export interface FileDrop {
  /** What letting go would do, in a few words. Null while the files are not known, which is when they come from another browser window. */
  label: (files: FileRef[] | null) => string;
  fits?: (files: FileRef[]) => boolean;
  onFiles: (files: FileRef[], e: DragEvent) => void;
  enabled?: boolean;
  /** Identity of this application, so that it is not offered as another one. */
  app?: string;
}

/** Takes files of the server. Files from the computer of the person are left alone. */
export function useFileDrop(o: FileDrop) {
  const [over, setOver] = useState<string | null>(null);
  const latest = useRef(o);
  latest.current = o;
  const [props] = useState(() => ({
    onDragOver(e: DragEvent) {
      const now = latest.current;
      if (now.enabled === false || !holdsFiles(e.dataTransfer)) return;
      e.preventDefault();
      e.stopPropagation();
      const good = !flying || (now.fits?.(flying) ?? true);
      e.dataTransfer.dropEffect = 'copy';
      setOver(good ? now.label(flying) : tr('core', 'drop.unfit'));
    },
    onDragLeave(e: DragEvent) {
      if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(null);
    },
    onDrop(e: DragEvent) {
      const now = latest.current;
      setOver(null);
      const files = now.enabled === false ? null : droppedFiles(e.dataTransfer);
      if (!files) return;
      e.preventDefault();
      e.stopPropagation();
      if (now.fits?.(files) ?? true) now.onFiles(files, e);
      else cannotUse(files, now.app);
    },
  }));
  return { over, props };
}

/**
 * A path as one word for a shell. Nothing in it can become a command: signs
 * that would act on the terminal, and bytes without a meaning, are written as
 * numbers.
 */
export function shellQuote(path: string): string {
  if (/^[A-Za-z0-9_@%+=:,./-]+$/.test(path)) return path;
  if (!/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/.test(path)) return `'${path.replaceAll("'", "'\\''")}'`;
  const bytes = new TextEncoder();
  let out = '';
  for (let i = 0; i < path.length; i++) {
    const c = path[i]!;
    if (c === '\0') { // a byte that is no text: U+0000 and two digits
      out += `\\x${path.slice(i + 1, i + 3)}`;
      i += 2;
    } else if (c === "'" || c === '\\') out += `\\${c}`;
    else if (/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/.test(c)) out += [...bytes.encode(c)].map((b) => `\\x${b.toString(16).padStart(2, '0')}`).join('');
    else out += c;
  }
  return `$'${out}'`;
}
