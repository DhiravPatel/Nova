import { defineMock, fault } from '@/mock';
import type { Pattern } from './types.ts';

export default defineMock(({ handle, stream }) => {
  let patterns: Pattern[] = [{ id: 'p1', name: 'Customer number', expr: 'KD-[0-9]+-X', at: '2026-05-01T10:00:00Z', by: 'Robin Example' }];
  handle('logs.sources', () => ({ sources: [{ kind: 'kernel' }, ...['cron', 'docker', 'nginx', 'postgresql@17-main', 'ssh', 'systemd-logind'].map((n) => ({ kind: 'service', name: `${n}.service` })), { kind: 'file', name: 'nginx/access.log', service: 'nginx.service', path: '/var/log/nginx/access.log', size: 48_200_000 }, { kind: 'file', name: 'nginx/error.log', service: 'nginx.service', path: '/var/log/nginx/error.log', size: 91_000 }] }));
  stream('logs.follow', (i: { kind: string; name?: string; text?: string; levels?: string[] }, s) => {
    const at = (sec: number) => new Date(Date.now() - sec * 1000).toISOString();
    const lines = [
      { id: 'a', at: at(900), text: 'Started nginx.service - A high performance web server and a reverse proxy server.', from: 'systemd[1]' }, { id: 'b', at: at(600), text: 'worker process 811 started', from: 'nginx[810]' }, { id: 'c', at: at(500), text: 'worker process 811 started', from: 'nginx[810]' },
      { id: 'd', at: at(300), text: 'warning: 1024 worker_connections are not enough', level: 'warning', from: 'nginx[811]' }, { id: 'e', at: at(20), text: 'connect() failed (111: Connection refused) while connecting to upstream, token=[hidden: GitHub token]', level: 'error', from: 'nginx[811]' },
    ].filter((l) => (!i.levels || i.levels.includes(l.level ?? 'none')) && (!i.text || l.text.toLowerCase().includes(i.text.toLowerCase())));
    s.send({ seq: 1, entries: i.name === 'cron.service' ? [] : lines, sources: [i.name ?? ''], live: true });
    let n = 0;
    const t = setInterval(() => !i.levels && !i.text && s.send({ seq: 2 + n, entries: [{ id: `n${n++}`, at: at(0), text: `10.0.0.${n % 250} GET /products/${n} 200`, from: 'nginx[811]' }] }), 2000);
    return () => clearInterval(t);
  });
  handle('logs.hiding', () => ({ patterns, finds: [{ source: 'nginx.service', kind: 'GitHub token', firstAt: '2026-05-01T10:00:00Z', lastAt: new Date().toISOString() }] }));
  handle('logs.hiding.test', ({ expr }) => ({ lines: 1000, hidden: expr.includes('KD') ? 3 : 400, share: expr.includes('KD') ? 0.003 : 0.4, own: true, examples: ['paid by [hidden: own]'], allowed: expr.includes('KD') }));
  handle('logs.hiding.add', ({ name, expr }) => {
    if (!expr.includes('KD')) throw fault('LOG-10-E1', 'This pattern would hide 40 percent of all lines.', { next: 'It was not added. Describe the secret more exactly.' });
    const p = { id: `p${patterns.length + 2}`, name, expr, at: new Date().toISOString(), by: 'Robin Example' };
    patterns = [...patterns, p];
    return p;
  });
  handle('logs.hiding.remove', ({ id }) => {
    const p = patterns.find((x) => x.id === id)!;
    patterns = patterns.filter((x) => x !== p);
    return p;
  });
});
