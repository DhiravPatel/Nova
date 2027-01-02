import { defineMock, fault } from '@/mock';
import type { Door, DoorIn, LinkIn, Linked, Machine, Outer, Past, Plan, Rescue } from './types.ts';

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();

/** An invented machine at Hetzner. Its token is anything with 64 letters. */
export default defineMock(({ handle, emit }) => {
  const machine: Machine = {
    provider: 'hetzner', name: 'Hetzner Cloud', asked: true, on: true, at: ago(900), place: 'Falkenstein', cores: 2, memory: 4 * 1024 ** 3, burst: false, linked: false, canLink: true,
    self: { provider: 'hetzner', id: '4711', kind: '', region: 'eu-central', zone: 'fsn1-dc14', public: ['203.0.113.5', '2001:db8::5'], private: [], groups: [], disks: 0, role: '', roleKnown: false, older: 'unknown', startup: true, startupKnown: true, secrets: ['password'] },
  };
  handle('cloud.get', () => structuredClone(machine));
  handle('cloud.again', () => { machine.at = ago(0); return structuredClone(machine); });

  const linked: Linked = { link: null, provider: 'hetzner', name: 'Hetzner Cloud', region: 'eu-central', server: '4711', rights: '', lines: [], wide: true };
  handle('cloud.link.get', () => structuredClone(linked));
  handle('cloud.link.set', (x: LinkIn, call) => {
    call.fresh();
    if (!/^\w{64}$/.test(x.token ?? '')) throw fault('INVALID', 'This is not a token of the provider.', { data: { field: 'token' } });
    linked.link = { provider: 'hetzner', name: 'Hetzner Cloud', region: '', server: '4711', at: ago(0), by: 'Robin' };
    machine.linked = true;
    return linked.link;
  });
  handle('cloud.link.remove', (_, call) => { call.fresh(); linked.link = null; machine.linked = false; return {}; });

  const door = (port: number, program: string, cls: string, outer: Door['outer'], inner: Door['inner'], x: Partial<Door> = {}): Door => ({ proto: 'tcp', port, program, kind: { id: program, class: cls }, listens: true, outer, inner, from: [], wide: false, ...x });
  const doors: Door[] = [
    door(22, 'sshd', 'remote', 'everyone', 'everyone', { wide: true }), door(80, 'caddy', 'web', 'everyone', 'everyone'), door(443, 'caddy', 'web', 'nobody', 'everyone', { clash: 'inner' }),
    door(8080, 'node', 'web', 'everyone', 'nobody', { clash: 'outer' }),
  ];
  let machines = 3;
  const past: Past[] = [];
  const shared = () => (machines ? [{ code: 'CLD-03-E1', message: `This group of rules is also used by ${machines} other machines.`, next: 'An own group is suggested.', status: 409, data: { group: '11', name: 'web', machines } }] : []);
  handle('cloud.firewall.get', (): Outer => structuredClone({
    linked: !!linked.link, provider: 'hetzner', name: 'Hetzner Cloud', past, shared: linked.link ? shared() : [], mine: '203.0.113.9',
    ...(linked.link ? { at: ago(0), wall: { groups: [{ id: '11', name: 'web', machines, rules: [] }], open: false, layers: [], unseen: [] } } : {}),
    doors: linked.link ? doors : doors.map((d) => ({ ...d, outer: 'unknown' as const, clash: undefined, wide: false })),
  }));
  const say = (d: Door | undefined, port: number, proto: string) => (!d || d.outer === 'nobody' ? [] : [`${port}/${proto} from ${d.outer === 'everyone' ? '0.0.0.0/0, ::/0' : d.from.join(', ')}`]);
  const plan = (x: DoorIn): Plan => {
    const d = doors.find((y) => y.port === x.port && y.proto === x.proto);
    const from = [...x.from, ...(x.except ? ['203.0.113.9/32'] : [])];
    const lost = x.port === 22 && x.who !== 'everyone' && !from.some((f) => f.startsWith('203.0.113.9')) ? ['203.0.113.9'] : [];
    return { group: '11', name: 'web', shared: shared()[0], before: say(d, x.port, x.proto), after: x.who === 'nobody' ? [] : [`${x.port}/${x.proto} from ${x.who === 'everyone' ? '0.0.0.0/0, ::/0' : from.join(', ')}`], lost, wider: [], waits: [22, 443].includes(x.port) && !!d && d.outer !== 'nobody' };
  };
  handle('cloud.firewall.plan', plan);
  let undo = () => {};
  handle('cloud.firewall.set', (x: DoorIn, call) => {
    call.confirm('Critical', `${x.port}/${x.proto}`);
    call.fresh();
    const p = plan(x);
    if (p.shared && !x.shared) throw fault('CLD-03-E1', p.shared.message, { data: p.shared.data });
    if (p.lost.length) throw fault('CLD-LOCKED-OUT', 'You would shut yourself out with this change.', { next: 'Add your own address as an exception.' });
    let d = doors.find((y) => y.port === x.port && y.proto === x.proto);
    if (!d) doors.push(d = door(x.port, '', 'other', 'nobody', 'nobody', { listens: false, proto: x.proto as 'tcp' }));
    const old = { ...d }, mine = d;
    undo = () => void Object.assign(mine, { clash: undefined }, old);
    Object.assign(d, { outer: x.who, from: x.from, wide: x.who === 'everyone' && x.port === 22, clash: d.listens && x.who === 'nobody' && d.inner === 'everyone' ? 'inner' : d.listens && x.who !== 'nobody' && d.inner === 'nobody' ? 'outer' : undefined });
    const c: Past = { id: `c${past.length + 1}`, at: ago(0), name: 'Robin', reason: x.reason ?? '', group: 'web', door: `${x.port}/${x.proto}`, before: p.before, after: p.after, state: p.waits ? 'waiting' : 'done', ...(p.waits ? { until: ago(-180) } : {}) };
    past.unshift(c);
    emit('cloud.firewall-changed', { kind: 'cloud-firewall', id: '11', name: 'web' });
    return c;
  });
  handle('cloud.firewall.confirm', ({ id }) => { past.find((x) => x.id === id)!.state = 'done'; return {}; });
  handle('cloud.firewall.take-back', ({ id }) => { undo(); past.find((x) => x.id === id)!.state = 'returned'; return {}; });
  handle('cloud.firewall.back', ({ id, door: name }, call) => { call.confirm('Critical', name); call.fresh(); undo(); past.find((x) => x.id === id)!.state = 'returned'; return {}; });
  handle('cloud.firewall.own', ({ name }, call) => { call.confirm('Critical', name); call.fresh(); machines = 0; return {}; });

  let tried: Rescue['tried'];
  handle('cloud.rescue.get', ({ way }): Rescue => ({
    provider: way === 'other' ? '' : 'hetzner', name: way === 'other' ? '' : 'Hetzner Cloud', server: 'demo', id: '4711', region: 'eu-central', place: 'Falkenstein', public: ['203.0.113.5'], accounts: [], due: !tried, tried,
    ways: way === 'other' ? [{ id: 'other-console', network: false, needs: [{ id: 'password', met: 'no' }], ready: 'no' }, { id: 'other-disk', network: false, needs: [], ready: 'yes' }]
      : [{ id: 'hetzner-console', network: false, needs: [{ id: 'password', met: 'no' }], ready: 'no' }, { id: 'hetzner-rescue', network: false, needs: [], ready: 'yes' }],
    problem: { code: 'CLD-10-E1', message: 'The console would ask for a password, but no account has one.', next: 'A separate emergency account is suggested.', status: 200 },
  }));
  handle('cloud.rescue.tried', ({ worked }) => { tried = { at: ago(0), name: 'Robin', worked }; return {}; });
});
