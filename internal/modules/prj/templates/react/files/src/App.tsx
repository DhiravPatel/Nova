import { useState } from 'react';

export function App() {
  const [count, setCount] = useState(0);
  return (
    <main>
      <h1>{"{{title|json}}"}</h1>
      <p>
        Change <code>src/App.tsx</code> and save. The page follows at once.
      </p>
      <button type="button" onClick={() => setCount((n) => n + 1)}>
        Clicked {count} times
      </button>
    </main>
  );
}
