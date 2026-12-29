import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Plugin } from 'vite';

const ID = 'virtual:nova-app-texts';

/**
 * The first load needs only the names and commands of the applications, so the
 * "app" part of every src/apps/<id>/en.json is collected here. The rest of a
 * file is loaded together with its application.
 */
export function appTexts(root: string): Plugin {
  const dir = join(root, 'src/apps');
  return {
    name: 'nova-app-texts',
    resolveId: (id) => (id === ID ? `\0${ID}` : undefined),
    // An application that is added while the server runs is found without a restart.
    configureServer(server) {
      server.watcher.on('all', (event, file) => {
        if (!file.startsWith(dir) || !(file.endsWith('/en.json') || file.endsWith('/index.ts')) || event.endsWith('Dir')) return;
        const m = server.moduleGraph.getModuleById(`\0${ID}`);
        if (m) server.moduleGraph.invalidateModule(m);
        server.ws.send({ type: 'full-reload' });
      });
    },
    load(id) {
      if (id !== `\0${ID}`) return undefined;
      const out: Record<string, { module: string; texts: unknown }> = {};
      for (const app of existsSync(dir) ? readdirSync(dir).sort() : []) {
        const texts = join(dir, app, 'en.json');
        const index = join(dir, app, 'index.ts');
        if (!existsSync(texts) || !existsSync(index)) continue;
        this.addWatchFile(texts);
        this.addWatchFile(index);
        const module = /\bmodule:\s*['"]([A-Z]{3})['"]/.exec(readFileSync(index, 'utf8'))?.[1] ?? app;
        let all: Record<string, unknown>;
        try {
          all = JSON.parse(readFileSync(texts, 'utf8')) as Record<string, unknown>;
        } catch (e) {
          this.error(`${texts}: ${(e as Error).message}`);
        }
        out[app] = { module: module.toLowerCase(), texts: { app: all['app'] } };
      }
      return `export default ${JSON.stringify(out)}`;
    },
  };
}
