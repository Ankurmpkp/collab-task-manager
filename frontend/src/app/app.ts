import { Component, inject } from '@angular/core';
import { RouterLink, RouterOutlet } from '@angular/router';
import { AUTH } from './auth';

@Component({
  selector: 'app-root',
  imports: [RouterOutlet, RouterLink],
  template: `
    <header class="topbar">
      <a routerLink="/" class="brand">Taskboard</a>
      <span class="spacer"></span>
      <span class="user">{{ auth.username }}</span>
      <button class="ghost" (click)="auth.logout()">Sign out</button>
    </header>
    <main><router-outlet /></main>
  `,
})
export class App {
  protected readonly auth = inject(AUTH);
}
