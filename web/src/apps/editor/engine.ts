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
export interface Engine {
  /** Whether a comparison stands side by side when there is room (more than 640 px). */
  sides: boolean;
  /** Puts the editor into this element. It can be moved at any time without losing anything. */
  mount(el: HTMLElement): void;
  create(key: string, text: string, lang: string, o: { readOnly: boolean; indent?: Indent }): void;
  has(key: string): boolean;
  show(key: string | null): void;
  /** With \n as line end. */
  text(key: string): string;
  /** Replaces the text as one step that can be undone. */
  replace(key: string, text: string): void;
  setReadOnly(key: string, on: boolean): void;
  setLanguage(key: string, lang: string): void;
  drop(key: string): void;
  goTo(line: number, col?: number): void;
  selection(): string;
  insert(text: string): void;
  run(what: 'find' | 'line' | 'undo' | 'redo'): void;
  focus(): void;
  look(l: Look): void;
  /** Colours follow the look of the desktop. */
  recolour(): void;
  onChange: (key: string) => void;
  onCursor: (c: Cursor) => void;
  compare(el: HTMLElement, o: { theirs: string; mine: string; lang: string; label: { theirs: string; mine: string; keep: string; take: string } }): Compare;
  dispose(): void;
}
/** Monaco for computers, CodeMirror for touch, because Monaco does not support mobile browsers. */
export const loadEngine = async (touch: boolean): Promise<Engine> => (touch ? (await import('./codemirror.ts')).create() : (await import('./monaco.ts')).create());
export const isTouch = (): boolean => !!globalThis.matchMedia?.('(pointer: coarse)').matches;
