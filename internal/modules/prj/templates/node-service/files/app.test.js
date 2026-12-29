import assert from 'node:assert/strict';
import { test } from 'node:test';
import { build } from './app.js';

test('the service is healthy', async () => {
  const app = build();
  const response = await app.inject('/health');
  assert.equal(response.statusCode, 200);
  assert.deepEqual(response.json(), { status: 'ok' });
  await app.close();
});
