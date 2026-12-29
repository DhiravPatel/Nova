import permissions from './permissions.json';
import type { Notification } from '@/shell/feeds.ts';
import type { MockServer } from './server.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();

/** The server side of the desktop, as described in docs/web-server-shapes.md. */
export function desktopMock(s: MockServer, keep?: Storage): { notify(n: Partial<Notification> & { id: string }): void } {
  s.me.permissions = permissions;
  let layout: unknown = JSON.parse(keep?.getItem('nova.mock.layout') ?? 'null');
  s.handle('desktop.layout.get', () => ({ layout }));
  s.handle('desktop.layout.set', (i: { layout: unknown }) => {
    layout = i.layout;
    keep?.setItem('nova.mock.layout', JSON.stringify(layout));
  });
  const full = (n: Partial<Notification> & { id: string }): Notification => ({ at: ago(0), severity: 'info', kind: 'news', module: 'DSK', title: 'Message', count: 1, read: false, ...n });
  let notes = [
    full({ id: 'n1', at: ago(2), severity: 'error', kind: 'alert', module: 'DEM', title: 'The service nginx stopped three times', body: 'It was started again each time. The last start was two minutes ago.', object: { kind: 'service', id: 'svc-3', name: 'nginx-3' } }),
    full({ id: 'n2', at: ago(38), severity: 'success', kind: 'job', module: 'BKP', title: 'The backup of shop is finished', body: '2.4 GB in 6 minutes.', project: { id: 'shop', name: 'shop' } }),
    full({ id: 'n3', at: ago(180), severity: 'warning', module: 'STO', title: 'The disk /var is 84 percent full', count: 12, read: true }),
    full({ id: 'n4', at: ago(1500), severity: 'error', kind: 'alert', module: 'DOM', title: 'The certificate of shop.example could not be renewed', read: true, settledAt: ago(1400), settledBy: 'Sam', project: { id: 'shop', name: 'shop' } }),
  ];
  s.handle('notifications.list', () => ({ items: notes, unread: notes.filter((n) => !n.read).length, more: false }));
  s.handle('notifications.read', (i: { ids?: string[]; all?: boolean }) => {
    notes = notes.map((n) => {
      if (n.read || !(i.all || i.ids?.includes(n.id))) return n;
      const r = { ...n, read: true };
      s.tell('notifications', r);
      return r;
    });
  });
  s.handle('server.label.set', (i: { name: string; label: string; colour: string }) => {
    const { name, label, colour } = s.me.server;
    s.me.server = { ...s.me.server, ...i, production: i.label === 'production' };
    s.emit('server.labelled', { kind: 'server', id: 'server', name: i.name }, i);
    return { before: { name, label, colour } };
  });
  const names = ['nginx', 'shop', 'compose.yaml', 'nginx.conf', 'postgres', 'uploads', 'index.html', 'backup-weekly'];
  const kinds = ['service', 'project', 'file', 'file', 'container', 'folder', 'file', 'service'];
  s.handle('search.query', ({ text }: { text: string }) => {
    const results = names.flatMap((name, i) => (name.includes(text.toLowerCase()) ? [{ kind: kinds[i]!, id: `x${i}`, name, place: kinds[i] === 'file' ? '/srv/shop' : 'web-1', state: kinds[i] === 'service' ? 'running' : undefined }] : []));
    return { results, suggestion: !results.length && text === 'ngnix' ? 'nginx' : undefined };
  });
  return {
    notify(n) {
      const x = full({ ...notes.find((y) => y.id === n.id), ...n });
      notes = [x, ...notes.filter((y) => y.id !== n.id)];
      s.tell('notifications', x);
    },
  };
}
