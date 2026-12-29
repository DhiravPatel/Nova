/** A small reader for the part of ICU MessageFormat that NOVA uses: {name}, {n, number}, plural, select and <tag>. */
export type Vars = Record<string, string | number | boolean | null | undefined>;
export type Node =
  | string
  | { kind: 'var'; name: string; number: boolean }
  | { kind: 'hash' }
  | { kind: 'choice'; name: string; plural: boolean; options: Record<string, Node[]> }
  | { kind: 'tag'; name: string; children: Node[] };

export function parse(text: string): Node[] {
  let i = 0;
  const fail = (what: string): never => {
    throw new Error(`Text "${text}": ${what} at ${i}`);
  };
  const space = () => {
    while (/\s/.test(text[i] ?? '')) i++;
  };
  const word = () => {
    const m = /^[\w=.-]+/.exec(text.slice(i));
    if (!m) return fail('name expected');
    i += m[0].length;
    return m[0];
  };
  const nodes = (inPlural: boolean, end: '' | '}' | '<'): Node[] => {
    const out: Node[] = [];
    let s = '';
    const flush = () => {
      if (s) out.push(s);
      s = '';
    };
    while (i < text.length) {
      const c = text[i]!;
      if (c === '}' && end === '}') break;
      if (c === '<' && end === '<' && text[i + 1] === '/') break;
      if (c === '#' && inPlural) {
        flush();
        out.push({ kind: 'hash' });
        i++;
      } else if (c === '{') {
        flush();
        i++;
        out.push(argument());
      } else if (c === '<' && /^<\w+>/.test(text.slice(i))) {
        flush();
        i++;
        const name = word();
        i++;
        const children = nodes(inPlural, '<');
        if (!text.startsWith(`</${name}>`, i)) fail(`</${name}> expected`);
        i += name.length + 3;
        out.push({ kind: 'tag', name, children });
      } else {
        s += c;
        i++;
      }
    }
    flush();
    return out;
  };
  const argument = (): Node => {
    space();
    const name = word();
    space();
    if (text[i] === '}') {
      i++;
      return { kind: 'var', name, number: false };
    }
    if (text[i++] !== ',') fail('comma expected');
    space();
    const kind = word();
    space();
    if (kind === 'number') {
      if (text[i++] !== '}') fail('} expected');
      return { kind: 'var', name, number: true };
    }
    if (kind !== 'plural' && kind !== 'select') fail(`unknown form ${kind}`);
    if (text[i++] !== ',') fail('comma expected');
    const options: Record<string, Node[]> = {};
    for (space(); text[i] !== '}'; space()) {
      const key = word();
      space();
      if (text[i++] !== '{') fail('{ expected');
      options[key] = nodes(kind === 'plural', '}');
      if (text[i++] !== '}') fail('} expected');
    }
    i++;
    if (!options['other']) fail('the form "other" is missing');
    return { kind: 'choice', name, plural: kind === 'plural', options };
  };
  return nodes(false, '');
}

/** Walks a message and hands over text and tags in order. */
export function render<T>(nodes: Node[], vars: Vars, locale: string, text: (s: string) => T, tag: (name: string, children: T[], index: number) => T, hash?: number): T[] {
  return nodes.flatMap((n, index): T[] => {
    if (typeof n === 'string') return [text(n)];
    switch (n.kind) {
      case 'hash':
        return [text((hash ?? 0).toLocaleString(locale))];
      case 'var': {
        const v = vars[n.name];
        return [text(typeof v === 'number' ? v.toLocaleString(locale) : v === undefined ? `{${n.name}}` : String(v ?? ''))];
      }
      case 'tag':
        return [tag(n.name, render(n.children, vars, locale, text, tag, hash), index)];
      case 'choice': {
        const v = vars[n.name];
        const num = Number(v);
        const o = n.options;
        const chosen = (n.plural ? (o[`=${num}`] ?? o[new Intl.PluralRules(locale).select(num)]) : o[String(v)]) ?? o['other']!;
        return render(chosen, vars, locale, text, tag, n.plural ? num : hash);
      }
    }
  });
}
