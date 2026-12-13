import { Component, effect, inject, input, OnDestroy, output, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Subscription } from 'rxjs';
import { Api, TaskPatch } from '../api';
import { Live } from '../live';
import { Attachment, Comment, Member, Task } from '../models';

@Component({
  selector: 'app-task-panel',
  imports: [FormsModule],
  template: `
    <aside class="panel">
      <button class="ghost close" (click)="closed.emit()">Close</button>
      <input class="title-input" [ngModel]="task().title" (change)="edit({ title: $any($event.target).value })"
             [disabled]="!canEdit()" maxlength="200" />
      <div class="row">
        <label>Assignee
          <select [ngModel]="task().assignee_id" (ngModelChange)="edit({ assignee_id: $event })" [disabled]="!canEdit()">
            <option [ngValue]="null">Unassigned</option>
            @for (m of members(); track m.user.id) { <option [ngValue]="m.user.id">{{ m.user.name }}</option> }
          </select>
        </label>
        <label>Due
          <input type="date" [ngModel]="task().due_date" (change)="edit({ due_date: $any($event.target).value || null })"
                 [disabled]="!canEdit()" />
        </label>
        <span class="muted">v{{ task().version }}</span>
      </div>
      <textarea rows="4" [ngModel]="task().description" placeholder="Description"
                (change)="edit({ description: $any($event.target).value })" [disabled]="!canEdit()"></textarea>

      <h3>Attachments</h3>
      <ul class="files">
        @for (a of attachments(); track a.id) {
          <li><a href="" (click)="$event.preventDefault(); download(a)">{{ a.filename }}</a>
              <span class="muted">{{ (a.size / 1024).toFixed(1) }} KB</span></li>
        }
      </ul>
      @if (canEdit()) { <input type="file" (change)="upload($event)" /> }

      <h3>Comments</h3>
      <ul class="comments">
        @for (c of comments(); track c.id) {
          <li><b>{{ c.author_name }}</b> {{ c.body }}</li>
        }
      </ul>
      @if (canEdit()) {
        <form class="inline" (ngSubmit)="comment()">
          <input name="c" [(ngModel)]="draft" placeholder="Write a comment" maxlength="5000" />
          <button type="submit" [disabled]="!draft.trim()">Send</button>
        </form>
        <button class="danger" (click)="remove.emit()">Delete task</button>
      }
    </aside>
  `,
})
export class TaskPanel implements OnDestroy {
  readonly task = input.required<Task>();
  readonly members = input<Member[]>([]);
  readonly canEdit = input(false);
  readonly live = input.required<Live>();
  readonly save = output<TaskPatch>();
  readonly remove = output<void>();
  readonly closed = output<void>();

  private readonly api = inject(Api);
  protected readonly comments = signal<Comment[]>([]);
  protected readonly attachments = signal<Attachment[]>([]);
  protected draft = '';
  private sub?: Subscription;
  private loadedFor = 0;

  constructor() {
    effect(() => {
      const id = this.task().id;
      if (id === this.loadedFor) return;
      this.loadedFor = id;
      this.api.comments(id).subscribe((c) => this.comments.set(c));
      this.api.attachments(id).subscribe((a) => this.attachments.set(a));
      this.sub?.unsubscribe();
      this.sub = this.live().events.subscribe((e) => {
        if (e.kind === 'comment.created' && e.data.task === id && !this.comments().some((c) => c.id === e.data.id)) {
          this.comments.update((cs) => [...cs, e.data]);
        }
        if (e.kind === 'attachment.created' && e.data.task === id && !this.attachments().some((a) => a.id === e.data.id)) {
          this.attachments.update((as) => [...as, e.data]);
        }
      });
    });
  }

  edit(patch: TaskPatch): void {
    this.save.emit(patch);
  }

  comment(): void {
    const body = this.draft.trim();
    this.draft = '';
    this.api.addComment(this.task().id, body).subscribe((c) => {
      if (!this.comments().some((x) => x.id === c.id)) this.comments.update((cs) => [...cs, c]);
    });
  }

  upload(event: Event): void {
    const file = (event.target as HTMLInputElement).files?.[0];
    if (!file) return;
    this.api.upload(this.task().id, file).subscribe((a) => {
      if (!this.attachments().some((x) => x.id === a.id)) this.attachments.update((as) => [...as, a]);
    });
  }

  download(a: Attachment): void {
    this.api.download(a.id).subscribe((blob) => {
      const url = URL.createObjectURL(blob);
      const link = document.createElement('a');
      link.href = url;
      link.download = a.filename;
      link.click();
      URL.revokeObjectURL(url);
    });
  }

  ngOnDestroy(): void {
    this.sub?.unsubscribe();
  }
}
