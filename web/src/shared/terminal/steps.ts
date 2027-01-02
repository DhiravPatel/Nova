/**
 * What the shell tells about its commands (internal/worker/trm/marks). Without
 * these marks everything works as well, only without single commands.
 */
export const MARK = 7733;
export type Mark = { kind: 'prompt'; folder: string } | { kind: 'type' } | { kind: 'begin'; text: string } | { kind: 'end'; code: number };

/** Reads one mark. Without the word of this shell it is only output that looks like one. */
export function readMark(data: string, word: string | undefined): Mark | null {
  if (!word || !data.startsWith(`${word};`)) return null;
  const rest = data.slice(word.length + 1);
  const value = rest.slice(2);
  switch (rest[0]) {
    case 'P': return { kind: 'prompt', folder: value };
    case 'B': return { kind: 'type' };
    case 'C': return { kind: 'begin', text: value.slice(value.indexOf(';') + 1).replace(/^ /, '') };
    case 'D': return { kind: 'end', code: Number(value) || 0 };
    default: return null;
  }
}

/** A place in the output that moves with it; -1 once it is no longer kept. */
export interface Place { readonly line: number }
export interface Step {
  text: string;
  folder: string;
  /** Line of the prompt. */
  at: Place;
  /** First line of the output, and the line after it. */
  from: Place;
  to?: Place;
  code?: number;
}

/** The commands of one screen, oldest first. */
export class Steps {
  private list: Step[] = [];
  private folder = '';
  private prompt: Place | null = null;
  private readonly here: () => Place | undefined;
  constructor(here: () => Place | undefined) {
    this.here = here;
  }
  add(m: Mark): void {
    const open = this.list.at(-1);
    const at = this.here();
    if (m.kind === 'prompt') {
      this.folder = m.folder;
      this.prompt = at ?? null;
    } else if (m.kind === 'begin' && at) {
      this.list.push({ text: m.text, folder: this.folder, at: this.prompt ?? at, from: at });
      if (this.list.length > 5000) this.list.splice(0, 1000);
    } else if (m.kind === 'end' && open && !open.to) {
      open.to = at;
      open.code = m.code;
    }
  }
  clear(): void {
    this.list = [];
    this.prompt = null;
  }
  /** Commands whose prompt is still kept. */
  kept(): Step[] {
    return this.list.filter((s) => s.at.line >= 0);
  }
  /** The last command that has ended. */
  last(): Step | undefined {
    return this.list.findLast((s) => s.to && s.to.line >= 0);
  }
  /** The next command above or below a line. */
  beside(line: number, by: -1 | 1): Step | undefined {
    const l = this.kept();
    return by < 0 ? l.findLast((s) => s.at.line < line) : l.find((s) => s.at.line > line);
  }
  /** The folder in which the output of this line was written. */
  folderAt(line: number): string | undefined {
    return this.kept().findLast((s) => s.at.line <= line)?.folder ?? (this.folder || undefined);
  }
}
