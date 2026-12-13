import { Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router, RouterLink } from '@angular/router';
import { Api } from '../api';
import { Project } from '../models';

@Component({
  selector: 'app-projects',
  imports: [FormsModule, RouterLink],
  template: `
    <h1>Projects</h1>
    <form class="inline" (ngSubmit)="create()">
      <input name="name" [(ngModel)]="name" placeholder="New project name" maxlength="120" required />
      <button type="submit" [disabled]="!name.trim()">Create</button>
    </form>
    @if (projects().length === 0) {
      <p class="muted">No projects yet. Create one, or ask an owner to add you.</p>
    }
    <ul class="cards">
      @for (p of projects(); track p.id) {
        <li><a [routerLink]="['/projects', p.id]">{{ p.name }}</a><span class="badge">{{ p.role }}</span></li>
      }
    </ul>
  `,
})
export class ProjectsPage {
  private readonly api = inject(Api);
  private readonly router = inject(Router);
  protected readonly projects = signal<Project[]>([]);
  protected name = '';

  constructor() {
    this.api.projects().subscribe((p) => this.projects.set(p));
  }

  create(): void {
    this.api.createProject(this.name.trim()).subscribe((p) => this.router.navigate(['/projects', p.id]));
  }
}
