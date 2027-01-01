import { Box, Boxes, Broom, HardDrive, Network, Package, type LucideIcon } from 'lucide-react';
import { lazy } from '@/sdk';

/** One section of the application. Its page keeps its own place in the parameters of the window (useWindow). */
export interface SectionDef {
  /** The value of the parameter `section`. */
  id: string;
  /** Key of its name in en.json. */
  title: string;
  icon: LucideIcon;
  permission?: string;
  /** Left out only for the containers themselves, which App draws. */
  component?: ReturnType<typeof lazy>;
}

/**
 * The sections in their order. To add one, add one line with
 * `component: lazy(() => import('./images/Page.tsx'))` (lazy from '@/sdk') and its name in en.json.
 */
export const sections: SectionDef[] = [
  { id: 'containers', title: 'section.containers', icon: Box, permission: 'containers.read' },
  { id: 'stacks', title: 'section.stacks', icon: Boxes, permission: 'containers.read', component: lazy(() => import('./stacks/Page.tsx')) },
  { id: 'images', title: 'section.images', icon: Package, permission: 'containers.read', component: lazy(() => import('./images/Page.tsx')) },
  { id: 'volumes', title: 'section.volumes', icon: HardDrive, permission: 'containers.read', component: lazy(() => import('./volumes/Page.tsx')) },
  { id: 'networks', title: 'section.networks', icon: Network, permission: 'containers.read', component: lazy(() => import('./networks/Page.tsx')) },
  { id: 'cleanup', title: 'section.cleanup', icon: Broom, permission: 'containers.delete', component: lazy(() => import('./cleanup/Page.tsx')) },
];
