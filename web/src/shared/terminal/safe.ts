/** Rules for what the output of a program may do (TRM-R5). */

/** Only addresses that a browser may open by themselves. */
export function safeUrl(raw: string): string | null {
  if (raw.length > 4096 || /[\u0000-\u0020\u007f-\u009f\u200b-\u200f\u202a-\u202e\u2060-\u206f]/.test(raw)) return null;
  try {
    const u = new URL(raw);
    return (u.protocol === 'https:' || u.protocol === 'http:') && !u.username && !u.password ? u.href : null;
  } catch {
    return null;
  }
}

/** Answers that the screen gives by itself to questions of a program. During a repetition nobody waits for them. */
export const isReply = (d: string): boolean => /^\x1b(?:\[(?:[IO]|[?>=]?[\d;]*c|\??[\d;]+R|\??\d+n|\??[\d;]+\$y|[\d;]+t)|P[^\x1b]*\x1b\\|\][^\x07\x1b]*(?:\x07|\x1b\\))$/.test(d);

/** The text of OSC 52, or null if it only asks for the clipboard or cannot be read. */
export function clipboardText(data: string): string | null {
  const i = data.indexOf(';');
  const b64 = data.slice(i + 1);
  if (i < 0 || b64 === '?' || b64.length > 1_400_000) return null;
  try {
    return new TextDecoder('utf-8', { fatal: true }).decode(Uint8Array.from(atob(b64), (c) => c.charCodeAt(0)));
  } catch {
    return null;
  }
}

/** The key as it arrives with Control held down, for the row of keys on a phone. */
export function withControl(k: string): string {
  const c = k.toUpperCase().charCodeAt(0);
  if (k === ' ' || k === '2') return '\0';
  if (k === '?') return '\x7f';
  return k.length === 1 && c >= 64 && c < 96 ? String.fromCharCode(c & 31) : k;
}

export interface Place {
  path: string;
  line: number;
  col?: number;
  from: number;
  to: number;
}
/** Places such as src/app.ts:12:5, File "x.py", line 3 or app.ts(12,5) in one line of output. */
export function places(line: string): Place[] {
  const out: Place[] = [];
  const add = (m: RegExpMatchArray, path: string, l: string, c?: string) => {
    const from = m.index! + m[0].indexOf(path);
    if (!out.some((p) => from < p.to && m.index! + m[0].length > p.from)) out.push({ path, line: Number(l), col: c ? Number(c) : undefined, from, to: m.index! + m[0].length });
  };
  for (const m of line.matchAll(/File "([^"\n]+)", line (\d+)/g)) add(m, m[1]!, m[2]!);
  for (const m of line.matchAll(/((?:\.{0,2}\/|~\/)?[\w@.+-]+(?:\/[\w@.+-]+)*\.\w{1,10})\((\d+),(\d+)\)/g)) add(m, m[1]!, m[2]!, m[3]);
  for (const m of line.matchAll(/(?<![\w:/])((?:\.{0,2}\/|~\/)?[\w@.+-]+(?:\/[\w@.+-]+)*):(\d+)(?::(\d+))?(?![\w.])/g)) {
    // 12:30 is a time and localhost:80 an address.
    if (/[/.]/.test(m[1]!) && !/^[\d.]+$/.test(m[1]!)) add(m, m[1]!, m[2]!, m[3]);
  }
  return out;
}

/** The absolute path of a place in the output of a shell. */
export function absolute(path: string, folder: string, home: string): string {
  const p = path.startsWith('~/') ? `${home}/${path.slice(2)}` : path.startsWith('/') ? path : `${folder}/${path}`;
  const out: string[] = [];
  for (const s of p.split('/')) s === '..' ? out.pop() : s && s !== '.' && out.push(s);
  return `/${out.join('/')}`;
}
