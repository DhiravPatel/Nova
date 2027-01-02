import type { Edit, Engine, Mark, Spot } from './engine.ts';

/** Monaco and CodeMirror need a real browser. For tests a text field for each part does the same work. */
export const fake: { engine: Engine | null; marks: Map<string, Mark[]>; spot: Spot | null; went: number[] } = { engine: null, marks: new Map(), spot: null, went: [] };
export const isTouch = (): boolean => false;
export const LONG = 2 << 20;
export function loadEngine(): Promise<Engine> {
  const docs = new Map<string, { text: string; readOnly: boolean }>();
  const parts = new Map<number, { el: HTMLTextAreaElement; key: string | null }>();
  let at = 0;
  Object.assign(fake, { marks: new Map(), spot: null, went: [] });
  const draw = () => parts.forEach((p) => { const d = p.key ? docs.get(p.key) : undefined; p.el.value = d?.text ?? ''; p.el.readOnly = d?.readOnly ?? true; });
  const part = (n: number) => {
    const old = parts.get(n);
    if (old) return old;
    const el = document.createElement('textarea');
    el.setAttribute('aria-label', `Text ${n + 1}`);
    const p = { el, key: null as string | null };
    parts.set(n, p);
    el.addEventListener('focus', () => { if (at !== n) { at = n; e.onPane(n); } });
    el.addEventListener('input', () => { if (!p.key) return; docs.get(p.key)!.text = el.value; draw(); e.onEdits(p.key, null); e.onChange(p.key); });
    return p;
  };
  const change = (k: string, text: string) => { docs.get(k)!.text = text; draw(); e.onEdits(k, null); e.onChange(k); };
  const e: Engine = {
    sides: true, helper: null, onChange() {}, onCursor() {}, onPane() {}, onScroll() {}, onWanted() {}, onEdits() {},
    mount(el, n = 0) { el.append(part(n).el); }, unmount(n) { parts.get(n)?.el.remove(); parts.delete(n); if (at === n) at = 0; }, use(n) { at = n; },
    create(k, text, _, o) { docs.set(k, { text, readOnly: o.readOnly }); draw(); }, has: (k) => docs.has(k), show(k, n = 0) { part(n).key = k; draw(); }, text: (k) => docs.get(k)?.text ?? '', replace: change,
    edit(k, edits: Edit[]) {
      const offset = (l: string[], line: number, col: number) => l.slice(0, line).reduce((s, x) => s + x.length + 1, 0) + col;
      let text = docs.get(k)!.text;
      const lines = text.split('\n');
      for (const x of [...edits].sort((a, b) => b.line - a.line || b.col - a.col)) text = text.slice(0, offset(lines, x.line, x.col)) + x.text + text.slice(offset(lines, x.endLine, x.endCol));
      change(k, text);
    },
    setReadOnly(k, on) { docs.get(k)!.readOnly = on; draw(); }, setLanguage() {}, setIndent() {}, drop(k) { docs.delete(k); parts.forEach((p) => { if (p.key === k) p.key = null; }); draw(); }, goTo: (line) => void fake.went.push(line), selection: () => '', spot: () => fake.spot, top: () => 1, scrollTo() {}, insert() {}, run() {},
    focus: () => parts.get(at)?.el.focus(), look() {}, recolour() {}, marks: (k, l) => void fake.marks.set(k, l),
    compare(el, o) { el.textContent = o.mine; return { mine: () => o.mine, dispose() { el.textContent = ''; } }; }, dispose() {},
  };
  fake.engine = e;
  return Promise.resolve(e);
}
