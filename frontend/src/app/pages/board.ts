import { Component, computed, effect, inject, input, OnDestroy, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Subscription } from 'rxjs';
import { Api, conflictOf, TaskPatch } from '../api';
import { BoardStore } from '../board-store';
import { Live } from '../live';
import { Member, Project, Role, Status, Task } from '../models';
import { TaskPanel } from './task-panel';

@Component({
  selector: 'app-board',
  imports: [FormsModule, TaskPanel],
  providers: [Live],
  template: `
    @if (project(); as p) {
      <div class="board-head">
        <h1>{{ p.name }}</h1>
        <span class="badge">{{ p.role }}</span>
        <span class="live" [class]="live.status()" [title]="'Connected to ' + live.replica()">
          {{ live.status() === 'live' ? 'Live' : live.status() }}
        </span>
        <span class="spacer"></span>
        <span class="muted">{{ members().length }} members</span>
      </div>

      @if (notice()) {
        <div class="notice" (click)="notice.set('')">{{ notice() }}</div>
      }

      @if (canEdit()) {
        <form class="inline" (ngSubmit)="addTask()">
          <input name="title" [(ngModel)]="newTitle" placeholder="Add a task" maxlength="200" />
          <button type="submit" [disabled]="!newTitle.trim()">Add</button>
        </form>
      }

      <div class="columns">
        @for (col of store.columns(); track col.status) {
          <section class="column" (dragover)="$event.preventDefault()" (drop)="drop(col.status)">
            <h2>{{ col.title }} <span class="count">{{ col.tasks.length }}</span></h2>
            @for (t of col.tasks; track t.id) {
              <article class="card" [class.selected]="t.id === selectedId()" [draggable]="canEdit()"
                       (dragstart)="dragging = t" (click)="selectedId.set(t.id)">
                <div class="title">{{ t.title }}</div>
                <div class="meta">
                  @if (t.assignee_name) { <span class="avatar">{{ t.assignee_name[0] }}</span> {{ t.assignee_name }} }
                  @if (t.due_date) { <span>due {{ t.due_date }}</span> }
                  @if (t.comment_count) { <span>{{ t.comment_count }} comments</span> }
                </div>
              </article>
            }
          </section>
        }
      </div>

      @if (selected(); as t) {
        <app-task-panel [task]="t" [members]="members()" [canEdit]="canEdit()" [live]="live"
                        (save)="save(t, $event)" (remove)="remove(t)" (closed)="selectedId.set(null)" />
      }

      @if (p.role === 'owner') {
        <form class="inline members" (ngSubmit)="addMember(p.id)">
          <input name="who" [(ngModel)]="memberName" placeholder="Add member by username or email" />
          <select name="role" [(ngModel)]="memberRole">
            <option value="viewer">viewer</option><option value="editor">editor</option><option value="owner">owner</option>
          </select>
          <button type="submit" [disabled]="!memberName.trim()">Add member</button>
        </form>
      }
    }
  `,
})
export class BoardPage implements OnDestroy {
  readonly id = input.required<string>();
  private readonly api = inject(Api);
  protected readonly live = inject(Live);
  protected readonly store = new BoardStore();
  protected readonly project = signal<Project | null>(null);
  protected readonly members = signal<Member[]>([]);
  protected readonly selectedId = signal<number | null>(null);
  protected readonly selected = computed(() => {
    const id = this.selectedId();
    return id === null ? undefined : this.store.get(id) && this.store.tasks().find((t) => t.id === id);
  });
  protected readonly canEdit = computed(() => (this.project()?.role ?? 'viewer') !== 'viewer');
  protected readonly notice = signal('');
  protected newTitle = '';
  protected memberName = '';
  protected memberRole: Role = 'editor';
  protected dragging: Task | null = null;
  private subs = new Subscription();

  constructor() {
    effect(() => {
      const projectId = Number(this.id());
      this.live.close();
      this.subs.unsubscribe();
      this.subs = new Subscription();
      this.api.project(projectId).subscribe((p) => this.project.set(p));
      this.reload(projectId);
      this.subs.add(this.live.events.subscribe((e) => {
        this.store.apply(e);
        if (e.kind.startsWith('member.')) this.api.members(projectId).subscribe((m) => this.members.set(m));
      }));
      this.subs.add(this.live.resync.subscribe(() => this.reload(projectId)));
      this.live.connect(projectId);
    });
  }

  private reload(projectId: number): void {
    this.api.tasks(projectId).subscribe((ts) => this.store.load(ts));
    this.api.members(projectId).subscribe((m) => this.members.set(m));
  }

  addTask(): void {
    const title = this.newTitle.trim();
    this.newTitle = '';
    this.api.createTask(this.project()!.id, title).subscribe((t) => this.store.upsert(t));
  }

  drop(status: Status): void {
    const t = this.dragging;
    this.dragging = null;
    if (t && t.status !== status) this.save(this.store.get(t.id) ?? t, { status });
  }

  /** Optimistic concurrency: on 409, show the other person's version and keep it. */
  save(task: Task, patch: TaskPatch): void {
    this.api.updateTask(task, patch).subscribe({
      next: (t) => this.store.upsert(t),
      error: (err) => {
        const current = conflictOf(err);
        if (current) {
          this.store.upsert(current);
          this.notice.set(`"${current.title}" was just changed by someone else. Showing their version; make your change again.`);
        } else {
          this.notice.set('Could not save the change.');
        }
      },
    });
  }

  remove(task: Task): void {
    this.api.deleteTask(task.id).subscribe(() => {
      this.store.remove(task.id);
      this.selectedId.set(null);
    });
  }

  addMember(projectId: number): void {
    this.api.addMember(projectId, this.memberName.trim(), this.memberRole).subscribe({
      next: () => { this.memberName = ''; },
      error: (e) => this.notice.set(e.error?.detail ?? 'Could not add member'),
    });
  }

  ngOnDestroy(): void {
    this.subs.unsubscribe();
  }
}
