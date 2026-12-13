import { Routes } from '@angular/router';

export const routes: Routes = [
  { path: '', loadComponent: () => import('./pages/projects').then((m) => m.ProjectsPage) },
  { path: 'projects/:id', loadComponent: () => import('./pages/board').then((m) => m.BoardPage) },
  { path: '**', redirectTo: '' },
];
