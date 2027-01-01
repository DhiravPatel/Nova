import { markdownLanguage } from '@codemirror/lang-markdown';
import { createElement, Fragment, type ReactNode } from 'react';

// Text documents become a page without a single line of HTML being inserted:
// the tree of the parser is turned into elements, and only the names below
// exist (EDT-14). What a document contains besides that is left out.

type Tree = ReturnType<typeof markdownLanguage.parser.parse>;
type Node = Tree['topNode'];
export interface Ways {
  /** Where a picture comes from, or null while it is not allowed. */
  picture: (src: string) => string | null;
  link: (to: string) => void;
  /** Words for a picture that is not loaded. */
  blocked: (src: string) => string;
}

const tags = new Set('a abbr b blockquote br caption center cite code dd del details div dl dt em figcaption figure h1 h2 h3 h4 h5 h6 hr i img ins kbd li mark ol p picture pre q s samp small span strong sub summary sup table tbody td tfoot th thead tr u ul var'.split(' '));
const sides = new Set(['left', 'right', 'center']);
const marks = new Set(['HeaderMark', 'QuoteMark', 'ListMark', 'EmphasisMark', 'StrikethroughMark', 'CodeMark', 'LinkMark', 'SubscriptMark', 'SuperscriptMark', 'TaskMarker', 'LinkTitle', 'LinkLabel', 'Comment', 'CommentBlock', 'ProcessingInstruction', 'ProcessingInstructionBlock', 'LinkReference', 'TableDelimiter']);
const wraps: Record<string, string> = { Emphasis: 'em', StrongEmphasis: 'strong', Strikethrough: 'del', Subscript: 'sub', Superscript: 'sup', Blockquote: 'blockquote', BulletList: 'ul' };

/** Only what leads to another page or file. Everything else, such as javascript:, leads nowhere. */
export const safeLink = (to: string): string | null => {
  const plain = [...to].filter((c) => c > ' ').join('');
  return /^(https?:|mailto:)/i.test(plain) || !/^[^/?#]*:/.test(plain) ? plain : null;
};
const entity = (s: string) => new DOMParser().parseFromString(s, 'text/html').documentElement.textContent;
/** The name of a heading in the address of the page, as the usual hosting services make it. */
export const slug = (s: string): string => s.trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s/g, '-');

function page(w: Ways) {
  let n = 0;
  const key = () => n++;
  const image = (src: string, alt: string, more: object = {}) => {
    const url = w.picture(src);
    return url ? createElement('img', { key: key(), src: url, alt, ...more }) : createElement('span', { key: key(), className: 'away' }, alt || w.blocked(src));
  };
  const link = (to: string, kids: ReactNode, title?: string) => {
    const safe = safeLink(to);
    return safe === null ? createElement('span', { key: key() }, kids) : createElement('a', { key: key(), href: safe, title, onClick: (e: Event) => { e.preventDefault(); w.link(safe); } }, kids);
  };
  /** Elements that were written as HTML. The document is parsed where nothing is run or loaded. */
  const html = (el: globalThis.Node): ReactNode => {
    if (el.nodeType === 3) return el.textContent;
    if (el.nodeType !== 1) return null;
    const x = el as Element;
    const name = x.localName;
    if (['script', 'style', 'template', 'iframe', 'object', 'embed', 'svg', 'math', 'noscript', 'title', 'textarea', 'select'].includes(name)) return null;
    const kids = [...x.childNodes].map(html);
    if (!tags.has(name)) return createElement(Fragment, { key: key() }, ...kids);
    if (name === 'img') return image(x.getAttribute('src') ?? '', x.getAttribute('alt') ?? '', Object.fromEntries(['width', 'height'].flatMap((a) => (/^\d{1,4}%?$/.test(x.getAttribute(a) ?? '') ? [[a, x.getAttribute(a)]] : []))));
    if (name === 'a' && x.hasAttribute('href')) return link(x.getAttribute('href')!, kids, x.getAttribute('title') ?? undefined);
    const side = x.getAttribute('align') ?? '';
    return createElement(name, { key: key(), ...(sides.has(side) ? { style: { textAlign: side } } : {}), ...(name === 'details' && x.hasAttribute('open') ? { open: true } : {}), ...(x.id ? { id: x.id } : {}) }, ...(name === 'br' || name === 'hr' ? [] : kids));
  };
  const parsed = (s: string) => createElement(Fragment, { key: key() }, ...[...new DOMParser().parseFromString(s, 'text/html').body.childNodes].map(html));
  return { key, image, link, parsed };
}

export function markdown(text: string, w: Ways): ReactNode {
  const tree = markdownLanguage.parser.parse(text);
  const { key, image, link, parsed } = page(w);
  const lines = [0];
  for (let i = text.indexOf('\n'); i >= 0; i = text.indexOf('\n', i + 1)) lines.push(i + 1);
  const lineOf = (pos: number) => { let [a, b] = [0, lines.length]; while (b - a > 1) { const m = (a + b) >> 1; if (lines[m]! <= pos) a = m; else b = m; } return a + 1; };
  const cut = (x: { from: number; to: number }) => text.slice(x.from, x.to);
  const refs = new Map<string, string>();
  const label = (s: string) => s.replace(/^\[|\]$/g, '').trim().toLowerCase().replace(/\s+/g, ' ');
  tree.iterate({ enter: (r) => {
    if (r.name !== 'LinkReference') return;
    const [l, u] = [r.node.getChild('LinkLabel'), r.node.getChild('URL')];
    if (l && u && !refs.has(label(cut(l)))) refs.set(label(cut(l)), cut(u));
  } });
  const all = (x: Node) => { const l: Node[] = []; for (let c = x.firstChild; c; c = c.nextSibling) l.push(c); return l; };
  const plain = (x: Node): string => { let [out, at] = ['', x.from]; for (const c of all(x)) { out += text.slice(at, c.from) + (marks.has(c.name) || c.name === 'URL' ? '' : plain(c)); at = c.to; } return out + text.slice(at, x.to); };
  /** Text with everything in it, between two places. */
  const inside = (x: Node, from = x.from, to = x.to): ReactNode[] => {
    const out: ReactNode[] = [];
    let at = from;
    const words = (to_: number) => { if (to_ > at) out.push(text.slice(at, to_)); };
    for (const c of all(x)) {
      if (c.from < from || c.to > to) continue;
      words(c.from);
      at = c.to;
      if (!marks.has(c.name)) out.push(one(c));
      // The blank behind a mark belongs to the mark.
      else if (['HeaderMark', 'QuoteMark', 'ListMark'].includes(c.name)) while (text[at] === ' ') at++;
    }
    words(to);
    return out;
  };
  const target = (x: Node): [string, Node | null, Node | null] => {
    const brackets = x.getChildren('LinkMark');
    const url = x.getChild('URL');
    const named = x.getChild('LinkLabel');
    const words = brackets[0] && brackets[1] ? text.slice(brackets[0].to, brackets[1].from) : '';
    return [url ? cut(url).replace(/^<|>$/g, '') : (refs.get(label(named && cut(named) !== '[]' ? cut(named) : words)) ?? ''), brackets[0] ?? null, brackets[1] ?? null];
  };
  const block = (x: Node, name: string, kids: ReactNode, more: object = {}) => createElement(name, { key: key(), 'data-line': lineOf(x.from), ...more }, kids);
  const one = (x: Node): ReactNode => {
    const head = /^(?:ATX|Setext)Heading(\d)$/.exec(x.name);
    if (head) return block(x, `h${head[1]}`, inside(x), { id: slug(plain(x)) });
    if (wraps[x.name]) return ['Blockquote', 'BulletList'].includes(x.name) ? block(x, wraps[x.name]!, all(x).filter((c) => !marks.has(c.name)).map(one)) : createElement(wraps[x.name]!, { key: key() }, ...inside(x));
    switch (x.name) {
      case 'Document': return all(x).filter((c) => !marks.has(c.name)).map(one);
      case 'Paragraph': return x.parent?.name === 'ListItem' && x.parent.getChildren('Paragraph').length === 1 ? createElement(Fragment, { key: key() }, ...inside(x)) : block(x, 'p', inside(x));
      case 'OrderedList': return block(x, 'ol', all(x).map(one), { start: Number.parseInt(text.slice(x.from, x.from + 9)) || 1 });
      case 'ListItem': return block(x, 'li', all(x).filter((c) => !marks.has(c.name)).map(one));
      case 'Task': {
        const m = x.getChild('TaskMarker');
        return createElement(Fragment, { key: key() }, createElement('input', { type: 'checkbox', disabled: true, checked: !!m && /x/i.test(cut(m)), readOnly: true }), ...inside(x));
      }
      case 'FencedCode': case 'CodeBlock': return block(x, 'pre', createElement('code', null, x.name === 'CodeBlock' ? cut(x).replace(/^( {4}|\t)/gm, '') : x.getChildren('CodeText').map(cut).join('')));
      case 'InlineCode': { const m = x.getChildren('CodeMark'); return createElement('code', { key: key() }, text.slice(m[0]?.to ?? x.from, m.at(-1)?.from ?? x.to)); }
      case 'HorizontalRule': return block(x, 'hr', undefined);
      case 'HardBreak': return createElement('br', { key: key() });
      case 'Escape': return text.slice(x.from + 1, x.to);
      case 'Entity': return entity(cut(x));
      case 'HTMLBlock': return block(x, 'div', parsed(cut(x)));
      // An opened element and its end are two places here. Only what stands alone is shown.
      case 'HTMLTag': return /^<(img|br)\b/i.test(cut(x)) ? parsed(cut(x)) : null;
      case 'Autolink': case 'URL': { const u = cut(x).replace(/^<|>$/g, ''); return link(/^[\w.+-]+@/.test(u) ? `mailto:${u}` : /^www\./i.test(u) ? `https://${u}` : u, u); }
      case 'Link': { const [to, a, b] = target(x); return to ? link(to, inside(x, a!.to, b!.from)) : cut(x); }
      case 'Image': { const [to, a, b] = target(x); return to ? image(to, text.slice(a!.to, b!.from)) : cut(x); }
      case 'Table': {
        const rule = cut(x).split('\n')[1]?.replace(/^\s*\|?|\|?\s*$/g, '').split('|').map((s) => (/^\s*:-+:\s*$/.test(s) ? 'center' : /-:\s*$/.test(s) ? 'right' : undefined)) ?? [];
        const row = (r: Node, cell: string) => block(r, 'tr', r.getChildren('TableCell').map((c, i) => createElement(cell, { key: i, style: { textAlign: rule[i] } }, ...inside(c))));
        return block(x, 'table', [createElement('thead', { key: 'h' }, x.getChildren('TableHeader').map((r) => row(r, 'th'))), createElement('tbody', { key: 'b' }, x.getChildren('TableRow').map((r) => row(r, 'td')))]);
      }
      default: return createElement(Fragment, { key: key() }, ...inside(x));
    }
  };
  return one(tree.topNode);
}

/** The cells of a table in a text file. The sign between them is guessed from the first line. */
export function cells(text: string, most = 1000): { rows: string[][]; more: boolean } {
  const first = text.slice(0, text.indexOf('\n') < 0 ? undefined : text.indexOf('\n'));
  const sign = ['\t', ';', ','].reduce((a, b) => (first.split(b).length > first.split(a).length ? b : a), ',');
  const rows: string[][] = [];
  let row: string[] = [];
  let cell = '';
  let quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i]!;
    if (quoted) {
      if (c !== '"') cell += c;
      else if (text[i + 1] === '"') { cell += c; i++; } else quoted = false;
    } else if (c === '"' && !cell) quoted = true;
    else if (c === sign) { row.push(cell); cell = ''; } else if (c === '\n') {
      rows.push([...row, cell.replace(/\r$/, '')]);
      row = [];
      cell = '';
      if (rows.length >= most) return { rows, more: i < text.length - 1 };
    } else cell += c;
  }
  if (cell || row.length) rows.push([...row, cell]);
  return { rows, more: false };
}
