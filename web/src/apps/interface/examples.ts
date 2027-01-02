import { shellQuote } from '@/sdk';
import type { Func } from './types.ts';

/** The languages of the examples, in the order of the list. */
export const languages = ['curl', 'nova', 'javascript', 'python', 'go', 'php'] as const;
export type Language = (typeof languages)[number];
export const names: Record<Language, string> = { curl: 'curl', nova: 'nova (command line)', javascript: 'JavaScript', python: 'Python', go: 'Go', php: 'PHP' };

/** Every example reads the token from here. It never holds a real one. */
export const place = 'NOVA_TOKEN';

const php = (s: string) => `'${s.replace(/[\\']/g, '\\$&')}'`;
/** A text in quotes for JavaScript, Python and Go: the rules of JSON fit all three. */
const text = (s: string) => JSON.stringify(s).replace(/[\u2028\u2029\u007f]/g, (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, '0')}`);

/** One request in a language. Everything that a person typed is put into quotes by the rules of that language. */
export function example(l: Language, f: Pick<Func, 'name' | 'words' | 'kind' | 'confirm'>, input: unknown, origin: string, object: string): string {
  const json = JSON.stringify(input ?? {});
  if (l === 'nova') return `nova ${f.words} --input ${shellQuote(json)}${f.confirm ? ` --confirm ${shellQuote(object)}` : ''}${f.kind === 'down' ? ' --to FILE' : f.kind === 'up' ? ' --from FILE' : ''}`;
  const file = f.kind !== 'wish';
  const url = `${origin}/api/v1/${f.kind}/${f.name}${file ? `?input=${encodeURIComponent(json)}` : ''}`;
  const body = JSON.stringify({ input: input ?? {}, ...(f.confirm && { confirm: { object } }) });
  const post = f.kind !== 'down';
  switch (l) {
    case 'curl':
      return [`curl ${post ? '--request POST ' : ''}${shellQuote(url)}`, `  --header "Authorization: Bearer $${place}"`,
        ...(f.kind === 'wish' ? [`  --header 'Content-Type: application/json'`, `  --data ${shellQuote(body)}`] : f.kind === 'up' ? ['  --data-binary @FILE'] : ['  --output FILE'])].join(' \\\n');
    case 'javascript':
      return [...(f.kind === 'up' ? [`import { readFile } from 'node:fs/promises';`, ''] : []),
        `const answer = await fetch(${text(url)}, {`, ...(post ? [`  method: 'POST',`] : []),
        `  headers: { Authorization: \`Bearer \${process.env.${place}}\`${f.kind === 'wish' ? `, 'Content-Type': 'application/json'` : ''} },`,
        ...(f.kind === 'wish' ? [`  body: ${text(body)},`] : f.kind === 'up' ? [`  body: await readFile('FILE'),`] : []), '});',
        ...(f.kind === 'down' ? [`if (!answer.ok) throw new Error((await answer.json()).error.message);`, `const bytes = await answer.arrayBuffer();`]
          : [`const { data, error } = await answer.json();`, `if (error) throw new Error(\`\${error.code}: \${error.message}\`);`, `console.log(data);`])].join('\n');
    case 'python':
      return ['import json, os, urllib.error, urllib.request', '', `request = urllib.request.Request(${text(url)},`,
        ...(f.kind === 'wish' ? [`    data=${text(body)}.encode(),`] : f.kind === 'up' ? [`    data=open("FILE", "rb").read(),`] : []),
        `    headers={"Authorization": "Bearer " + os.environ["${place}"]${f.kind === 'wish' ? ', "Content-Type": "application/json"' : ''}})`,
        'try:', '    with urllib.request.urlopen(request) as answer:', f.kind === 'down' ? '        open("FILE", "wb").write(answer.read())' : '        print(json.load(answer)["data"])',
        'except urllib.error.HTTPError as e:', '    raise SystemExit(json.load(e)["error"]["message"])'].join('\n');
    case 'go':
      return ['package main', '', 'import (', ...(f.kind === 'down' ? [] : ['\t"fmt"']), '\t"io"', '\t"net/http"', '\t"os"', ...(f.kind === 'wish' ? ['\t"strings"'] : []), ')', '', 'func main() {',
        ...(f.kind === 'up' ? ['\tbody, err := os.Open("FILE")', '\tif err != nil {', '\t\tpanic(err)', '\t}'] : []),
        `\treq, err := http.NewRequest("${post ? 'POST' : 'GET'}", ${text(url)}, ${f.kind === 'wish' ? `strings.NewReader(${text(body)})` : f.kind === 'up' ? 'body' : 'nil'})`, '\tif err != nil {', '\t\tpanic(err)', '\t}',
        `\treq.Header.Set("Authorization", "Bearer "+os.Getenv("${place}"))`, ...(f.kind === 'wish' ? ['\treq.Header.Set("Content-Type", "application/json")'] : []),
        '\tres, err := http.DefaultClient.Do(req)', '\tif err != nil {', '\t\tpanic(err)', '\t}', '\tdefer res.Body.Close()',
        ...(f.kind === 'down' ? ['\t_, err = io.Copy(os.Stdout, res.Body)', '\tif err != nil {', '\t\tpanic(err)', '\t}'] : ['\tanswer, err := io.ReadAll(res.Body)', '\tif err != nil {', '\t\tpanic(err)', '\t}', '\tfmt.Println(res.Status, string(answer))']), '}'].join('\n');
    case 'php':
      return ['<?php', `$answer = file_get_contents(${php(url)}, false, stream_context_create(['http' => [`, `    'method' => '${post ? 'POST' : 'GET'}',`,
        `    'header' => ['Authorization: Bearer ' . getenv('${place}')${f.kind === 'wish' ? `, 'Content-Type: application/json'` : ''}],`,
        ...(f.kind === 'wish' ? [`    'content' => ${php(body)},`] : f.kind === 'up' ? [`    'content' => file_get_contents('FILE'),`] : []), `    'ignore_errors' => true,`, ']]));',
        ...(f.kind === 'down' ? [`file_put_contents('FILE', $answer);`] : ['$answer = json_decode($answer, true);', `if (isset($answer['error'])) exit($answer['error']['message']);`, `print_r($answer['data']);`])].join('\n');
  }
}
