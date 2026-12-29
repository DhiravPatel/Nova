import Fastify from 'fastify';

export function build(options = {}) {
  const app = Fastify(options);

  app.get('/', async () => ({ message: 'Hello from your own server.', time: new Date().toISOString() }));

  // Answers as long as the service can do its work.
  app.get('/health', async () => ({ status: 'ok' }));

  return app;
}
