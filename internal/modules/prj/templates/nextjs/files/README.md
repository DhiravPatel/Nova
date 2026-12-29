# {{title}}

An application with [Next.js](https://nextjs.org) and TypeScript.

```sh
npm ci          # install exactly what package-lock.json names
npm run dev     # development server that follows every change
npm run build   # needs about 700 MB of memory
npm start       # serve what was built
```

`/api/health` answers `{"status":"ok"}` while the application works. On a server with less than 2 GB of memory it is better to build elsewhere.
