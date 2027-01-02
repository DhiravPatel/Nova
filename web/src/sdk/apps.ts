import type { LucideIcon } from 'lucide-react';
import { lazy as reactLazy, type ComponentType } from 'react';
import { me, type Me } from './me.ts';
import type { ObjectRef } from './streams.ts';
import type { Params } from './window.ts';

/** Something that the search offers and runs. */
export interface Command {
  id: string;
  /** Key in the "app" part of en.json, for example 'app.command.newFile'. */
  title: string;
  /** Key of a text with synonyms, separated by commas. */
  keywords?: string;
  icon?: LucideIcon;
  permission?: string | string[];
  /** Opens the application with these parameters … */
  params?: Params;
  /** … or does something itself. Dangerous actions only open their question. */
  run?(): unknown;
  /** Also offered in the menu of the dock. */
  dock?: boolean;
}

type Module = { default: ComponentType };
export interface LazyComponent {
  load(): Promise<Module>;
}
/** lazy(() => import('./App')). The shell loads it at the first opening and can try again after a failure. */
export const lazy = (load: () => Promise<Module>): LazyComponent => ({ load });
export { reactLazy };

/** One thing that an application does with files of the server, for "Send to" and for dropping (FIL-23). */
export interface FileUse {
  id: string;
  /** Key in the "app" part of en.json, said from the view of the files: "Insert the path". */
  label: string;
  permission?: string;
  /** Left out: any files. */
  fits?(files: { path: string; folder?: boolean }[]): boolean;
  /** The parameters with which the application opens. It asks its own questions. */
  open(files: { path: string; folder?: boolean }[]): Params;
  newWindow?: boolean;
}

export interface AppDef {
  /** Name of the folder in src/apps. Part of addresses, so it never changes. */
  id: string;
  /** Module code of the specification, for example 'FIL'. */
  module: string;
  /** Key in the "app" part of en.json, normally 'app.title'. */
  title: string;
  icon: LucideIcon;
  /** Without it (one of a list is enough) the application does not exist for the person. */
  permission?: string | string[];
  component: LazyComponent;
  commands?: Command[];
  /** Smallest useful size of the window. */
  minWidth?: number;
  minHeight?: number;
  /** First size. Later the last size is used. */
  width?: number;
  height?: number;
  /** full: works on a phone. reduced: works with less. none: the shell explains that a larger screen is needed. */
  phone: 'full' | 'reduced' | 'none';
  /** Several windows of it make sense, for example terminals. */
  many?: boolean;
  group: 'work' | 'run' | 'watch' | 'manage';
  /** Kinds of objects that this application shows, and how to open them from messages, jobs and search. */
  opens?: Record<string, (o: ObjectRef) => Params>;
  /** What it does with files that are sent to it. */
  accepts?: FileUse[];
}

/** Describes an application. The default export of src/apps/<id>/index.ts. */
export const defineApp = (a: AppDef): AppDef => a;

export interface OpenOptions {
  /** Another window even if one is open. */
  newWindow?: boolean;
}
/** The desktop puts itself here at the start. */
export interface Desktop {
  open(id: string, params?: Params, o?: OpenOptions): boolean;
  app(id: string): AppDef | undefined;
  apps(): AppDef[];
  pin(what: { app: string } | { object: ObjectRef }): void;
  /** The present combination of a command of the desktop, '' if it has none. */
  keys?(command: string): string;
  workspace?(project: { id: string; name: string; path?: string }): Promise<void>;
}
let desktop: Desktop = { open: () => false, app: () => undefined, apps: () => [], pin() {} };
export const setDesktop = (d: Desktop): void => {
  desktop = d;
};

/** Opens an application or brings its window to the front. False if it does not exist for this person. */
export const openApp = (id: string, params?: Params, o?: OpenOptions): boolean => desktop.open(id, params, o);
/** All applications this person may use. */
export const listApps = (): AppDef[] => desktop.apps();

function opener(o: ObjectRef) {
  for (const a of desktop.apps()) if (a.opens && Object.hasOwn(a.opens, o.kind)) return { app: a, params: a.opens[o.kind]! };
  return null;
}
export const canOpenObject = (o: ObjectRef | null | undefined): boolean => !!o?.kind && !!opener(o);
/** Opens a file, project, container … in the application that shows such objects. */
export function openObject(o: ObjectRef, opts?: OpenOptions): boolean {
  const x = opener(o);
  return !!x && desktop.open(x.app.id, x.params(o), opts);
}
/** Puts a project or folder into the dock. */
export const pinObject = (o: ObjectRef): void => desktop.pin({ object: o });

/** Opens the workspace of a project, or makes one from its standard workspace (DSK-05). */
export const openWorkspace = (project: { id: string; name: string; path?: string }): Promise<void> => desktop.workspace?.(project) ?? Promise.resolve();

/** The keys that run a command of the desktop now, for texts that name them. */
export const keysFor = (command: string): string => desktop.keys?.(command) ?? '';

export type { Me };
export const currentMe = (): Me | null => me.get();
