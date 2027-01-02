import { defineMock, fault } from '@/mock';
import type { Detail, Ending, Func } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const ending: Ending = { version: '2', after: '2028-01-31', use: 'services.restart' };
const f = (name: string, title: string, more: Partial<Func> = {}): Func => {
  const i = name.lastIndexOf('.');
  return { name, words: `${name.slice(i + 1)} ${name.slice(0, i).replaceAll('.', '-')}`, module: 'SVC', title, feature: 'SVC-01', permission: 'services.read', allows: 'See services', risk: 'View', confirm: false, state: 'stable', kind: 'wish', may: true, ...more };
};

export default defineMock(({ handle, server }) => {
  const control = { permission: 'services.control', allows: 'Start, stop and restart services', risk: 'Disrupt', confirm: true, feature: 'SVC-02' };
  const list = [
    f('services.list', 'See all services'),
    f('services.restart', 'Start, stop and restart a service', control),
    f('services.start-again', 'Start, stop and restart a service', { ...control, state: 'ending', ends: ending }),
    f('logs.search', 'Search in logs', { module: 'LOG', permission: 'logs.read', allows: 'Read logs', state: 'trial' }),
    f('files.download', 'Download a file', { module: 'FIL', permission: 'files.read', allows: 'Read files', kind: 'down' }),
    f('containers.remove', 'Remove a container', { module: 'CTR', permission: 'containers.delete', allows: 'Remove containers', risk: 'Destroy', confirm: true, may: false }),
  ];
  handle('api.functions.list', () => ({ functions: list, gone: [{ name: 'services.kick', ends: { version: '1', use: 'services.restart' } }], interface: '1', limit: 300 }));
  handle('api.functions.get', ({ name }): Detail => {
    const x = list.find((y) => y.name === name);
    if (!x) throw fault('NOT-FOUND', 'This does not exist, or you cannot see it.', { status: 404 });
    const one = name.startsWith('services.') && name !== 'services.list';
    return {
      ...x,
      input: one ? { type: 'object', properties: { id: { type: 'string' }, wait: { type: 'boolean' }, seconds: { type: 'integer' }, env: { $ref: '#/components/schemas/svc.Env' } }, required: ['id'] } : { type: 'object', properties: {} },
      output: { type: 'array', items: { $ref: '#/components/schemas/svc.Service' } },
      schemas: {
        'svc.Service': { type: 'object', properties: { id: { type: 'string' }, state: { type: 'string' }, needs: { type: 'array', items: { $ref: '#/components/schemas/svc.Service' } }, since: { type: 'string', format: 'date-time' } }, required: ['id', 'state'] },
        'svc.Env': { type: 'object', additionalProperties: { type: 'string' } },
      },
      errors: one ? [{ code: 'SVC-02-E1', when: 'The service does not start.', says: 'The service ended right after its start.', next: 'The last lines of its log are shown.' }] : [], picks: one ? { id: 'service' } : {},
    };
  });
  handle('api.objects.list', () => [{ kind: 'service', id: 'nginx.service', name: 'nginx' }, { kind: 'service', id: 'ssh.service', name: 'ssh' }]);
  handle('api.enough', ({ action, input }) => {
    const x = list.find((y) => y.name === action)!;
    const id = (input as { id?: string } | undefined)?.id;
    return { rights: [{ permission: x.permission, scope: id ? { kind: 'service', id } : { kind: 'everything' } }], sentence: `This needs the right to ${x.allows.toLowerCase()}.`, may: x.may, any: false, touches: id ? [{ kind: 'service', id, name: id.split('.')[0]! }] : [], confirm: x.confirm };
  });
  handle('api.describe', () => ({ openapi: '3.1.0', info: { title: 'NOVA', version: server.me.server.version }, paths: {} }));
  handle('api.uses.list', () => [
    { token: 'tb', name: 'Build system', person: 'Robin Example', action: 'services.start-again', state: 'ending', ends: ending, count: 120, firstAt: ago(90_000), lastAt: ago(30) },
    { token: 'tn', name: 'Night check', person: 'Robin Example', action: 'logs.search', state: 'trial', count: 7, firstAt: ago(9000), lastAt: ago(600) },
  ]);
});
