import { build } from './app.js';

// Every request becomes one line of JSON in the log.
const app = build({ logger: true });

// Finish what is running before the end.
for (const signal of ['SIGINT', 'SIGTERM']) {
  process.on(signal, async () => {
    await app.close();
    process.exit(0);
  });
}

try {
  await app.listen({ port: Number(process.env.PORT ?? 3000), host: process.env.HOST ?? '127.0.0.1' });
} catch (error) {
  app.log.error(error);
  process.exit(1);
}
