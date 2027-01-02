import { defineMock, fault } from '@/mock';
import type { Article, ErrorOut, News, Report, SearchOut, Short } from './types.ts';

const text = (t: string) => [{ kind: 'text' as const, text: t }];
const articles: Article[] = [
  { id: 'files', title: 'Files', app: 'files', module: 'FIL', view: 'normal', blocks: [
    { kind: 'text', parts: [{ kind: 'link', text: 'Files', to: 'app:files' }, ...text(' shows what your Linux account may see on this server.')] },
    { kind: 'question', parts: text('How do I get back a deleted file?') },
    { kind: 'text', parts: [...text('Open '), { kind: 'link', text: 'the trash', to: 'do:files/trash' }, ...text(', choose the file and then '), { kind: 'label', text: 'Restore' }, ...text('. Deleted files wait there for '), { kind: 'value', text: '30 days', to: 'fil.trash-keeping-time' }, ...text('.')] },
  ] },
  { id: 'roles', title: 'Roles and refused actions', blocks: [
    { kind: 'text', parts: text('A role is a set of rights with a name.') },
    { kind: 'points', items: [text('Owners may do everything.'), text('Viewers only look.')] },
  ] },
  { id: 'keyboard', title: 'Working with the keyboard', blocks: [
    { kind: 'steps', items: [[{ kind: 'keys', text: 'help' }, ...text(' explains the open window.')]] },
  ] },
];
const command = (action: string, input: Record<string, unknown> = {}) => {
  const s = String(input.service ?? input.id ?? input.unit ?? 'SERVICE');
  return action === 'services.restart' ? {
    action, title: 'Restart a service', blanks: s === 'SERVICE', differs: ['NOVA tests the settings of known services first.'],
    lines: [{ root: true, text: `sudo systemctl restart ${s}`, words: [{ text: 'sudo', why: 'with the rights of root' }, { text: 'systemctl' }, { text: 'restart', why: 'stops it and starts it again' }, { text: s, why: 'the service' }] }],
  } : { action, title: action, lines: [], differs: [] };
};

export default defineMock(({ handle, server }) => {
  const state = { view: 'normal', windows: {} as Record<string, string>, learning: false, commands: ['services.restart'] };
  handle('hlp.state', () => structuredClone(state));
  handle('hlp.view.set', ({ window, view }: { window?: string; view: string }) => {
    const before = window ? (state.windows[window] ?? '') : state.view;
    if (!window) state.view = view;
    else if (view) state.windows[window] = view;
    else delete state.windows[window];
    return { before, state: structuredClone(state) };
  });
  handle('hlp.command', ({ action, input }) => command(action, input));
  handle('hlp.contents', (): Short[] => articles.map(({ id, title, app, module }) => ({ id, title, app, module })));
  handle('hlp.article', ({ id }) => server.need(articles.find((a) => a.id === id)));
  handle('hlp.search', ({ text: q }: { text: string }): SearchOut => {
    if (/trash|deleted/i.test(q)) {
      return {
        answer: { question: 'How do I get back a deleted file?', parts: articles[0]!.blocks[2]!.parts!, article: 'files', title: 'Files' }, close: [],
        results: [{ kind: 'article', id: 'files', title: 'Files', text: 'Deleted files wait there.', app: 'files', at: 2 }, { kind: 'setting', id: 'fil.trash-keeping-time', title: 'How long the trash keeps files' }, { kind: 'command', id: 'rm', title: 'rm', text: 'deletes files for good', example: 'rm notes.txt' }],
      };
    }
    return { results: [], close: /wild/i.test(q) ? ['wildcard'] : [], says: `Nothing found for "${q}".`, next: 'Close words are suggested, and the gap can be reported.' };
  });
  handle('hlp.error', ({ text: q }: { text: string }): ErrorOut => {
    if (/FIL-08-E1|disk/i.test(q)) {
      return {
        text: q, parts: [],
        found: [
          { code: 'FIL-08-E1', message: 'The disk is full.', causes: ['Logs have grown.', 'The trash is full.'], effect: 'Nothing was lost. The upload waits.', next: 'Make room on the disk.', app: 'disks', module: 'STO' },
          { message: 'No space left on device', program: 'Linux', more: 'https://man7.org/linux/man-pages/man3/errno.3.html', causes: ['The disk is full.'], effect: 'The program could not write.', next: 'Make room on the disk.' },
        ],
        before: [{ at: '2026-01-02T10:00:00Z', title: 'Upload a file', object: { kind: 'file', id: '/srv/a', name: 'a' }, worked: '2026-01-02T11:00:00Z', helped: ['Clean up the disk'] }],
      };
    }
    return { text: q, found: [], before: [], says: 'This message is not known yet.', next: 'Parts of it are explained, and it can be reported.', parts: [{ text: 'EPERM', why: 'the system did not allow it' }] };
  });
  const news: News = {
    version: '0.1.0', points: [], all: [
      { version: '0.1.0', kind: 'changed', module: 'FIL', text: 'Deleted files stay in the trash for 30 days.', open: 'files?tab=trash' },
      { version: '0.0.9', kind: 'new', text: 'Help explains every window.' },
    ],
  };
  handle('hlp.news', () => structuredClone(news));
  handle('hlp.news.seen', () => ({}));
  handle('hlp.report.prepare', (i): Report => {
    if (!`${i.did}${i.expected}${i.happened}`.trim()) throw fault('INVALID', 'Answer at least one of the questions.', { status: 422, data: { field: 'did' } });
    const word = /security hole|without (?:a )?password/i.exec(`${i.did} ${i.happened}`)?.[0];
    const all = [['What did you do?', i.did], ['What did you expect?', i.expected], ['What happened?', i.happened]].filter(([, t]) => t).map(([q, t]) => `### ${q}\n\n${String(t).replace(/Robin/g, '[person 1]')}\n`).join('\n');
    return { title: `${i.code ? `${i.code}: ` : ''}${i.happened || i.did}`, text: `${all}\n### Facts\n\n- NOVA: 0.1.0\n`, hole: i.kind === 'hole' || !!word, because: i.kind === 'hole' ? undefined : word, place: { issues: '', mail: '', key: '' }, hidden: /Robin/.test(all + i.did) ? 1 : 0 };
  });
  handle('hlp.report.attach', ({ name }) => ({ name, text: '## NOVA\n\nAll parts answer.', hidden: 0 }));
});
