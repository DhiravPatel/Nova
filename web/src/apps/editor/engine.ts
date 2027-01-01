/** What the two editing engines have in common. Documents, drafts and rules are the same for both. */
export interface Cursor {
  line: number;
  col: number;
  selected: number;
}
export interface Look {
  fontSize: number;
  /** Mode for screen readers. */
  reader: boolean;
  wrap: boolean;
  /** EDT-15; whatever is missing keeps the starting value. */
  font?: string;
  lineHeight?: number;
  letterSpacing?: number;
  colours?: 'desktop' | 'light' | 'dark' | 'contrast';
  lineNumbers?: 'on' | 'off' | 'relative';
  minimap?: boolean;
  whitespace?: 'none' | 'boundary' | 'all';
  cursor?: 'line' | 'block' | 'underline';
  cursorBlink?: boolean;
  rulers?: number[];
  brackets?: boolean;
  autoClose?: boolean;
  sticky?: boolean;
  folding?: boolean;
  suggest?: boolean;
  scrollPast?: boolean;
  keys?: 'nova' | 'vscode' | 'jetbrains' | 'modal';
}
export interface Indent {
  tabs: boolean;
  size: number;
}
export interface Compare {
  /** The text of the person, with everything that was taken over from the other side. */
  mine(): string;
  dispose(): void;
}

/** Lines and columns from 0, columns in units of UTF-16, as on the wire. */
export interface Edit { line: number; col: number; endLine: number; endCol: number; text: string }
export interface Pos { line: number; character: number }
export interface Range { start: Pos; end: Pos }

/** A mark in the text (EDT-07). Lines and columns from 1. */
export interface Mark {
  line: number;
  col: number;
  endLine: number;
  endCol: number;
  severity: 'error' | 'warning' | 'info';
  message: string;
  source: string;
  unused?: boolean;
}

/** One proposal of a helper (EDT-06). */
export interface Item {
  label: string;
  kind?: number;
  detail?: string;
  insert?: string;
  snippet?: boolean;
  sort?: string;
  filter?: string;
  edit?: Edit;
  more?: Edit[];
  old?: boolean;
  n: number;
  docs?: string;
}
export interface Signatures {
  signatures: { label: string; docs?: string; params: { from: number; to: number; docs?: string }[] }[];
  active: number;
  param: number;
}
/** Who answers the questions of the engine about a text. */
export interface Helper {
  fits(key: string): boolean;
  /** Characters after which proposals or the signature are asked for. */
  triggers(): { items: string[]; signature: string[] };
  complete(key: string, at: Pos, typed: string, key_: string): Promise<{ items: Item[]; incomplete: boolean }>;
  details(key: string, n: number): Promise<Item | null>;
  hover(key: string, at: Pos): Promise<{ text: string; range?: Range } | null>;
  signature(key: string, at: Pos): Promise<Signatures | null>;
}
/** What the person asked for in the text; the application answers it. Modal editing also saves and closes from there. */
export type Wanted = 'define' | 'uses' | 'rename' | 'actions' | 'outline' | 'save' | 'close';
/** Where the cursor is, for such a question. */
export interface Spot {
  key: string;
  at: Pos;
  end: Pos;
  word: string;
}

export interface Engine {
  /** Whether a comparison stands side by side when there is room (more than 640 px). */
  sides: boolean;
  /** Puts a part of the editor into this element. It can be moved at any time without losing anything. */
  mount(el: HTMLElement, pane?: number): void;
  /** The part is gone; its texts stay. */
  unmount(pane: number): void;
  create(key: string, text: string, lang: string, o: { readOnly: boolean; indent?: Indent }): void;
  has(key: string): boolean;
  /** The same text can be shown in several parts; it is one text. */
  show(key: string | null, pane?: number): void;
  /** The part for which everything below is meant: the one that had the keyboard last. */
  use(pane: number): void;
  onPane: (pane: number) => void;
  /** With \n as line end. */
  text(key: string): string;
  /** Replaces the text as one step that can be undone. */
  replace(key: string, text: string): void;
  /** Changes some places as one step that can be undone. */
  edit(key: string, edits: Edit[]): void;
  setReadOnly(key: string, on: boolean): void;
  setLanguage(key: string, lang: string): void;
  setIndent(key: string, indent: Indent): void;
  drop(key: string): void;
  goTo(line: number, col?: number): void;
  selection(): string;
  /** The place of the cursor in the active part. */
  spot(): Spot | null;
  /** The first line that is visible in the active part, from 1. */
  top(): number;
  scrollTo(line: number): void;
  onScroll: (line: number) => void;
  insert(text: string): void;
  run(what: 'find' | 'line' | 'undo' | 'redo' | 'suggest' | 'hover' | 'nextProblem'): void;
  focus(): void;
  look(l: Look): void;
  /** Colours follow the look of the desktop. */
  recolour(): void;
  marks(key: string, list: Mark[]): void;
  helper: Helper | null;
  onWanted: (what: Wanted) => void;
  /** Only the places that changed, or null if the whole text is new. */
  onEdits: (key: string, edits: Edit[] | null) => void;
  onChange: (key: string) => void;
  onCursor: (c: Cursor) => void;
  compare(el: HTMLElement, o: { theirs: string; mine: string; lang: string; label: { theirs: string; mine: string; keep: string; take: string } }): Compare;
  dispose(): void;
}
/**
 * Monaco for computers; CodeMirror for touch, because Monaco does not support
 * mobile browsers, and for modal editing, which it does better.
 */
export const loadEngine = async (light: boolean, modal = false): Promise<Engine> => {
  if (!light && !modal) return (await import('./monaco.ts')).create();
  const [e, v] = await Promise.all([import('./codemirror.ts'), modal ? import('./modal.ts') : null]);
  return e.create(v?.modal);
};
export const isTouch = (): boolean => !!globalThis.matchMedia?.('(pointer: coarse)').matches;
/** Above this size the overview beside the text and proposals while typing cost more than they help. */
export const LONG = 2 << 20;
