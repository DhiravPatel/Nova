# {{title}}

A small web service with [Fastify](https://fastify.dev).

```sh
npm ci          # install exactly what package-lock.json names
npm run dev     # start, and start again after every change
npm test
npm start       # as in production
```

| Address | Answer |
|---|---|
| `/` | a greeting |
| `/health` | `{"status":"ok"}` while the service works |

The variables are described in `.env.example`.
