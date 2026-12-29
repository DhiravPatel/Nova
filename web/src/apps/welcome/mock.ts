import { defineMock } from '@/mock';

export default defineMock(({ handle }) => {
  let w = { choice: '', done: [] as string[], project: '', hidden: false, team: false };
  handle('ins.welcome.get', () => w);
  handle('ins.welcome.set', (n) => (w = { ...w, ...n }));
  handle('ins.connection.get', () => ({
    mode: 'tunnel', address: '203.0.113.20', addresses: ['10.0.0.5'], hostName: 'web-1', sshPort: 2222, port: 8443, previews: 8444, account: 'robin',
    hostKeys: [{ kind: 'ED25519', fingerprint: 'SHA256:uNiVztksCsDhcc0u9e8BrsNfZPeQqW5+2Z1cQfX3n4I' }],
  }));
  handle('ins.doctor.run', ({ address }) => ({
    links: [
      ...(address ? [{ id: 'address', state: 'broken', finding: 'not-local', data: { port: 8443 } }] : []),
      { id: 'ssh', state: 'ok', finding: 'answers', data: { port: 2222 } },
      { id: 'forwarding', state: address ? 'broken' : 'ok', finding: address ? 'forbidden' : 'allowed', data: {} },
      { id: 'clock', state: 'warn', finding: 'not-compared', data: {} },
      { id: 'new', state: 'unknown', finding: 'thing', data: {} },
    ],
    first: address ? 'address' : '', broken: address ? 2 : 0,
  }));
});
