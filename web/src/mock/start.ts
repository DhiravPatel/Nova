import { registerTexts } from '@/i18n';
import { setTransport } from '@/sdk/transport.ts';
import { registerApp } from '@/shell/registry.ts';
import demo from './apps/demo/index.ts';
import texts from './apps/demo/en.json';
import demoMock from './apps/demo/mock.ts';
import { desktopMock } from './desktop.ts';
import { MockServer, type MockApi } from './server.ts';

/** Runs before the interface. window.mock lets tests cut the connection, send messages and so on. */
export function start(): void {
  const server = new MockServer();
  const desktop = desktopMock(server, sessionStorage);
  registerTexts('demo', 'DEM', texts, () => Promise.resolve(texts));
  registerApp(demo);
  demoMock(server);
  const own = import.meta.glob<{ default: (api: MockApi) => void }>('../apps/*/mock.ts', { eager: true });
  for (const m of Object.values(own)) m.default(server);
  if (sessionStorage.getItem('nova.mock.signedOut')) server.hello = { ...server.hello, signedIn: false };
  setTransport(server.transport);
  Object.assign(globalThis, { mock: Object.assign(server, { notify: desktop.notify, elsewhere: desktop.elsewhere }) });
}
