export const dynamic = 'force-dynamic';

export default function Page() {
  return (
    <main>
      <h1>{"{{title|json}}"}</h1>
      <p>
        This page was made on your server at {new Date().toISOString()}. Change <code>app/page.tsx</code> and save.
      </p>
    </main>
  );
}
