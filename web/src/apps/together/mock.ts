import { defineMock, fault } from '@/mock';
import type { Comment, Entry, Helper, Named, Share } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const website = { kind: 'project', id: 'website1', name: 'website', project: 'website1' };

/** Kim and Lee work on the website as well. */
export default defineMock(({ handle, stream, emit }) => {
  const people: Named[] = [{ person: 'kim', name: 'Kim Example' }, { person: 'lee', name: 'Lee Example' }];
  stream('presence.watch', (_, s) => s.send({ off: false, mine: 'present', people: [{ person: 'kim', name: 'Kim Example', state: 'present', open: [website], changing: [] }] }));

  let n = 3;
  let weekly = false;
  let comments: Comment[] = [
    { id: 'c1', object: website, body: 'The start page loads slowly since yesterday.\nDoes somebody know why?', by: 'Kim Example', mine: false, at: ago(200), mentions: [{ person: 'robin', name: 'Robin Example' }] },
    { id: 'c2', object: website, body: 'The logo is replaced.', by: 'Robin Example', mine: true, at: ago(3000), doneBy: 'Kim Example', doneAt: ago(2000), mentions: [] },
  ];
  const open = (l: Comment[]) => ({ comments: l, open: l.filter((c) => !c.doneAt).length });
  const told = (c: Comment) => emit('comment.added', c.object);
  handle('comments.list', (i) => { const x = i as { kind: string; id: string }; return open(comments.filter((c) => c.object.kind === x.kind && c.object.id === x.id)); });
  handle('comments.project', (i) => { const x = i as { project: string; all?: boolean }; return open(comments.filter((c) => c.object.project === x.project && (x.all || !c.doneAt))); });
  handle('comments.people', () => [...people.map((p) => ({ ...p, sees: p.person !== 'lee' }))]);
  const check = (i: { text: string; mentions?: string[]; anyway?: boolean }) => {
    const hidden = i.text.replace(/(password=)\S+/, '$1•••');
    if (hidden !== i.text && !i.anyway) throw fault('COL-SECRET', 'This comment seems to contain a secret.', { next: 'Hide it. Everybody who sees this thing could read it.', status: 409, data: { hidden } });
    if (i.mentions?.includes('lee')) throw fault('COL-04-E1', 'Lee Example cannot see this project.', { status: 409, data: { person: 'lee', name: 'Lee Example', project: 'website1', manage: true } });
  };
  handle('comments.add', (i) => {
    const x = i as { kind: string; id: string; text: string; mentions?: string[]; anyway?: boolean; line?: number };
    check(x);
    const c: Comment = { id: `c${++n}`, object: x.id === website.id ? website : { kind: x.kind, id: x.id, name: x.id }, body: x.text, by: 'Robin Example', mine: true, at: ago(0), mentions: people.filter((p) => x.mentions?.includes(p.person)), ...(x.line && { line: x.line }) };
    comments = [...comments, c];
    told(c);
    return c;
  });
  const change = (id: string, more: Partial<Comment>) => { const c = { ...comments.find((y) => y.id === id)!, ...more }; comments = comments.map((y) => (y.id === id ? c : y)); told(c); return c; };
  handle('comments.edit', (i) => { const x = i as { id: string; text: string }; check(x); return change(x.id, { body: x.text, editedAt: ago(0) }); });
  handle('comments.done', (i) => { const x = i as { id: string; done: boolean }; return change(x.id, x.done ? { doneBy: 'Robin Example', doneAt: ago(0) } : { doneBy: undefined, doneAt: undefined }); });
  handle('comments.remove', (i) => { const x = i as { id: string }; comments = comments.filter((c) => c.id !== x.id); emit('comment.added', website); return {}; });

  const entries: Entry[] = [
    { at: ago(12), name: 'deployment.finished', says: 'Kim Example released website to production', by: 'Kim Example', object: website, count: 3, times: [ago(12), ago(40), ago(80)] },
    { at: ago(1700), name: 'project.created', says: 'Robin Example created website', by: 'Robin Example', object: website, count: 1, times: [ago(1700)] },
  ];
  handle('activity.list', (i) => {
    const x = i as { project?: string; person?: string; days?: number };
    const l = entries.filter((e) => (!x.project || e.object.project === x.project) && (!x.person || e.by === x.person));
    return { entries: l, people: ['Kim Example', 'Robin Example'], more: false, weekly, ...(!l.length && { empty: { code: 'COL-06-E1', message: 'Nothing happened in this period.', next: 'Look at a longer one.' }, longer: 30 }) };
  });
  handle('activity.weekly', (i) => { weekly = (i as { on: boolean }).on; return { on: weekly }; });

  let shares: Share[] = [{ id: 'share1', title: 'Logs of the shop', mine: false, may: 'watch', raised: false, until: ago(-50), owner: 'Kim Example', held: false, people: [{ person: 'kim', name: 'Kim Example', may: 'own', here: true, colour: 0, typing: true }, { person: 'robin', name: 'Robin Example', may: 'watch', here: true, colour: 1, typing: false }] }];
  handle('share.people', () => people);
  handle('share.list', () => shares);
  handle('share.start', (i, c) => {
    const x = i as { shell: string; title: string; minutes: number; people: { person: string; may: 'type' | 'watch' }[] };
    c.confirm('Critical', 'share');
    const s: Share = { id: `share${++n}`, title: x.title, shell: x.shell, mine: true, may: 'own', raised: false, until: ago(-x.minutes), owner: 'Robin Example', held: false, people: [{ person: 'robin', name: 'Robin Example', may: 'own', here: true, colour: 0, typing: false }, ...x.people.map((p, k) => ({ ...p, name: people.find((y) => y.person === p.person)!.name, here: false, colour: k + 1, typing: false }))] };
    shares = [s, ...shares];
    emit('share.started', { kind: 'share', id: s.id, name: s.title });
    return s;
  });
  stream('share.watch', (i, s) => { const x = shares.find((y) => y.id === (i as { id: string }).id); if (x) s.send(x); });
  handle('share.end', (i) => { shares = shares.filter((s) => s.id !== (i as { id: string }).id); emit('share.ended', { kind: 'share', id: '', name: '' }); return {}; });

  let helpers: Helper[] = [
    { id: 'h1', name: 'Sam Support', person: 'sam', project: website, may: 'together', host: 'Robin Example', state: 'over', createdAt: ago(600), until: ago(400), joinedAt: ago(590), endedAt: ago(400), report: { did: [{ action: 'projects.restart', object: 'website', count: 2, at: ago(450) }], more: false, secrets: [{ id: 's3', name: 'MAIL_TOKEN', env: 'development', seen: true }] } },
  ];
  handle('helper.list', () => helpers);
  handle('helper.invite', (i, c) => {
    const x = i as { name: string; may: Helper['may']; minutes: number };
    c.confirm('Critical', x.name);
    const h: Helper = { id: `h${++n}`, name: x.name, project: website, may: x.may, host: 'Robin Example', state: 'invited', createdAt: ago(0), until: ago(-x.minutes) };
    helpers = [h, ...helpers];
    return { helper: h, token: 'token-example', tunnel: false };
  });
  handle('helper.end', (i) => { helpers = helpers.map((h) => (h.id === (i as { id: string }).id ? { ...h, state: 'over', endedAt: ago(0), endedBy: 'Robin Example' } : h)); return helpers[0]; });
});
