import { createRoot } from 'react-dom/client';
import './styles/index.css';
import { App } from './shell/Root.tsx';
import { recallLook } from './shell/persist.ts';

// The condition is constant when building, so nothing of the mock reaches the product.
if (import.meta.env.MODE === 'mock') await import('./mock/start.ts').then((m) => m.start());
recallLook();
createRoot(document.getElementById('root')!).render(<App />);
