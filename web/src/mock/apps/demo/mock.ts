import { defineMock, fault } from '@/mock';

export default defineMock(({ handle, stream, emit, job }) => {
  const words = ['nginx', 'postgres', 'redis', 'mailer', 'queue', 'metrics', 'backup', 'cache', 'search', 'images'];
  let list = Array.from({ length: 12_000 }, (_, i) => ({
    id: `svc-${i}`, name: `${words[i % 10]}-${i}`, state: i % 17 === 3 ? 'failed' : i % 5 === 4 ? 'stopped' : 'running', memory: ((i * 7919) % 900) * 1e6 + 4e6,
    since: new Date(Date.now() - ((i * 37) % 9000) * 60_000).toISOString(), path: `/etc/systemd/system/${words[i % 10]}-${i}.service`,
  }));
  const set = (id: string, state: string) => {
    list = list.map((s) => (s.id === id ? { ...s, state, since: new Date().toISOString() } : s));
    emit('service.state-changed', { kind: 'service', id, name: id }, { state });
  };
  handle('demo.services', ({ search }) => (search ? list.filter((s) => s.name.includes(search)) : list));
  handle('demo.restart', ({ id, name }, c) => {
    c.confirm('Disrupt', name);
    set(id, 'running');
  });
  handle('demo.stop', ({ id }) => set(id, 'stopped'));
  handle('demo.start', ({ id }) => set(id, 'running'));
  handle('demo.delete', ({ id, name }, c) => {
    c.confirm('Destroy', name);
    c.fresh();
    list = list.filter((s) => s.id !== id);
    emit('service.state-changed', { kind: 'service', id, name });
  });
  handle('demo.create', ({ name }) => {
    if (name === 'shop') throw fault('DEM-02-E1', 'This name is already used.', { data: { field: 'name' }, next: 'Choose another name.' });
  });
  handle('demo.job', () => {
    const id = `job-${Date.now()}`;
    let done = 0;
    const t = setInterval(() => {
      const now = job({ id });
      if (now.state === 'stopping') {
        clearInterval(t);
        return void job({ id, state: 'stopped' });
      }
      done += 8;
      job({ id, done, step: `File ${done} of 200` });
      if (done >= 200) {
        clearInterval(t);
        job({ id, state: 'succeeded' });
      }
    }, 400);
    return job({ id, title: 'Copy 200 files to /srv/shop', feature: 'DEM-01', total: 200, unit: 'files', object: { kind: 'service', id: 'svc-0', name: 'nginx-0' } });
  });
  const sample = (at: number) => ({ at, cpu: 0.35 + 0.2 * Math.sin(at / 9000) + 0.1 * Math.sin(at / 2300), rx: 2e6 + 1.2e6 * Math.sin(at / 7000), tx: 8e5 + 5e5 * Math.cos(at / 5000) });
  stream('demo.live', (_, s) => {
    const now = Date.now();
    // Two minutes of history with a gap of twenty seconds.
    if (s.after === null) s.send(Array.from({ length: 120 }, (_, i) => now - (120 - i) * 1000).filter((t) => now - t < 50_000 || now - t > 70_000).map(sample));
    const t = setInterval(() => s.send([sample(Date.now())]), 1000);
    return () => clearInterval(t);
  });
});
