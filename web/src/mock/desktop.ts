import permissions from './permissions.json';
import type { Notification } from '@/shell/feeds.ts';
import type { MockServer } from './server.ts';

export interface DesktopApi {
  notify(n: Partial<Notification> & { id: string }): void;
  /** Another device of the same person takes the desktop. */
  elsewhere(device: string): void;
}

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();

/** The server side of the desktop, as described in docs/web-server-shapes.md. */
export function desktopMock(s: MockServer, keep?: Storage): DesktopApi {
  s.me.permissions = permissions;
  let layout: unknown = JSON.parse(keep?.getItem('nova.mock.layout') ?? 'null');
  s.handle('desktop.layout.get', () => ({ layout, server: 'mock-server' }));
  s.handle('desktop.layout.set', (i: { layout: unknown }) => {
    layout = i.layout;
    keep?.setItem('nova.mock.layout', JSON.stringify(layout));
  });
  // One person, one page: nobody else holds the desktop. A test takes it away with `elsewhere`.
  const pages = new Set<(o: { mine: boolean; device?: string; since?: string }) => void>();
  s.stream('desktop.continue', (_, c) => {
    const say = (o: object) => c.send(o);
    pages.add(say);
    say(away ? { mine: false, ...away } : { mine: true });
    return () => void pages.delete(say);
  });
  let away: { device: string; since: string } | null = null;
  s.handle('desktop.take', () => { away = null; return { mine: true }; });
  const earlier = [{ id: 2, at: ago(95), windows: 3, spaces: 1 }, { id: 1, at: ago(1500), windows: 5, spaces: 2 }];
  s.handle('desktop.layouts', () => ({ layouts: earlier }));
  s.handle('desktop.layouts.get', ({ id }: { id: number }) => ({ layout: { v: 1, desk: { windows: [{ id: `e${id}`, app: 'demo', params: {}, title: '', rect: { x: 40, y: 40, w: 700, h: 460, aw: 1280, ah: 700 }, mode: 'free', min: false }], stack: [`e${id}`], pins: null }, look: {} } }));
  s.handle('desktop.link.look', ({ id }: { id: string }) => (id === 'deleted' ? { deleted: true, at: ago(3 * 1440), by: 'Sam', name: 'nginx', history: true } : { deleted: false, history: true }));
  s.handle('desktop.link.send', ({ link, title }: { link: string; title: string }) => void api.notify({ id: `link-${link}`, title: `A link from your other device: ${title}`, object: { kind: 'link', id: link, name: title } }));
  const templates = new Map<string, unknown>();
  s.handle('desktop.workspace.get', ({ project }: { project: string }) => ({ workspace: templates.get(project) }));
  s.handle('desktop.workspace.set', ({ project, workspace }: { project: string; workspace: unknown }) => void templates.set(project, workspace));
  s.handle('desktop.picture.remove', () => undefined);
  s.handle('iam.active', () => ({ idle: 43_200, limit: 2_592_000, lock: s.me.session.lock ?? 0 }));
  const full = (n: Partial<Notification> & { id: string }): Notification => ({ at: ago(0), severity: 'info', kind: 'news', module: 'DSK', title: 'Message', count: 1, read: false, ...n });
  let notes = [
    full({ id: 'n1', at: ago(2), severity: 'error', kind: 'alert', module: 'DEM', title: 'The service nginx stopped three times', body: 'It was started again each time. The last start was two minutes ago.', object: { kind: 'service', id: 'svc-3', name: 'nginx-3' } }),
    full({ id: 'n2', at: ago(38), severity: 'success', kind: 'job', module: 'BKP', title: 'The backup of shop is finished', body: '2.4 GB in 6 minutes.', project: { id: 'shop', name: 'shop' } }),
    full({ id: 'n3', at: ago(180), severity: 'warning', module: 'STO', title: 'The disk /var is 84 percent full', count: 12, read: true }),
    full({ id: 'n4', at: ago(1500), severity: 'error', kind: 'alert', module: 'DOM', title: 'The certificate of shop.example could not be renewed', read: true, settledAt: ago(1400), settledBy: 'Sam', project: { id: 'shop', name: 'shop' } }),
  ];
  // Nobody else is here until a part of the mock says so.
  s.stream('presence.watch', (_, c) => c.send({ off: false, mine: 'present', people: [] }));
  s.handle('presence.open', () => undefined);
  s.handle('presence.set', () => undefined);
  s.handle('share.list', () => []);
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
  const api: DesktopApi = {
    elsewhere(device) {
      away = { device, since: ago(3) };
      pages.forEach((say) => say({ mine: false, ...away! }));
    },
    notify(n) {
      const x = full({ ...notes.find((y) => y.id === n.id), ...n });
      notes = [x, ...notes.filter((y) => y.id !== n.id)];
      s.tell('notifications', x);
    },
  };
  return api;
}
