import { computed, signal } from '@angular/core';
import { LiveEvent, Status, Task } from './models';

export const COLUMNS: { status: Status; title: string }[] = [
  { status: 'todo', title: 'To do' },
  { status: 'doing', title: 'In progress' },
  { status: 'done', title: 'Done' },
];

/**
 * The board's tasks, kept in sync from REST responses and live events.
 *
 * Events can arrive late or twice (for example our own change echoed back after we already
 * applied the PATCH response), so a task is only replaced by one with an equal or higher version.
 */
export class BoardStore {
  private readonly byId = signal(new Map<number, Task>());

  readonly tasks = computed(() => [...this.byId().values()].sort((a, b) => a.id - b.id));
  readonly columns = computed(() =>
    COLUMNS.map((c) => ({ ...c, tasks: this.tasks().filter((t) => t.status === c.status) })),
  );

  load(tasks: Task[]): void {
    this.byId.set(new Map(tasks.map((t) => [t.id, t])));
  }

  get(id: number): Task | undefined {
    return this.byId().get(id);
  }

  /** Applies a task from any source. Returns false if it was older than what we have. */
  upsert(task: Task): boolean {
    const current = this.byId().get(task.id);
    if (current && current.version > task.version) return false;
    const next = new Map(this.byId());
    next.set(task.id, { ...task, comment_count: task.comment_count ?? current?.comment_count ?? 0 });
    this.byId.set(next);
    return true;
  }

  remove(id: number): void {
    if (!this.byId().has(id)) return;
    const next = new Map(this.byId());
    next.delete(id);
    this.byId.set(next);
  }

  apply(event: LiveEvent): void {
    switch (event.kind) {
      case 'task.created':
      case 'task.updated':
        this.upsert(event.data as Task);
        break;
      case 'task.deleted':
        this.remove(event.data.id);
        break;
      case 'comment.created': {
        const t = this.byId().get(event.data.task);
        if (t) {
          const next = new Map(this.byId());
          next.set(t.id, { ...t, comment_count: t.comment_count + 1 });
          this.byId.set(next);
        }
        break;
      }
    }
  }
}
