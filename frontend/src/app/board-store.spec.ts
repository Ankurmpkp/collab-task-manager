import { BoardStore } from './board-store';
import { Task } from './models';

function task(id: number, version: number, extra: Partial<Task> = {}): Task {
  return {
    id, project: 1, title: `Task ${id}`, description: '', status: 'todo', assignee_id: null,
    assignee_name: null, due_date: null, version, comment_count: 0,
    created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z', ...extra,
  };
}

describe('BoardStore', () => {
  let store: BoardStore;
  beforeEach(() => {
    store = new BoardStore();
    store.load([task(1, 1), task(2, 1, { status: 'doing' })]);
  });

  it('groups tasks into columns by status', () => {
    const cols = store.columns();
    expect(cols.map((c) => c.tasks.map((t) => t.id))).toEqual([[1], [2], []]);
  });

  it('applies a newer version', () => {
    expect(store.upsert(task(1, 2, { status: 'done' }))).toBe(true);
    expect(store.get(1)?.status).toBe('done');
    expect(store.columns()[2].tasks.map((t) => t.id)).toEqual([1]);
  });

  it('ignores an event older than what it has (late echo of our own change)', () => {
    store.upsert(task(1, 3, { title: 'saved' }));
    expect(store.upsert(task(1, 2, { title: 'stale' }))).toBe(false);
    expect(store.get(1)?.title).toBe('saved');
  });

  it('keeps the comment count when an update event leaves it out', () => {
    store.apply({ kind: 'comment.created', project: 1, data: { id: 9, task: 1 } } as any);
    const { comment_count, ...withoutCount } = task(1, 2, { title: 'renamed' });
    store.apply({ kind: 'task.updated', project: 1, data: withoutCount } as any);
    expect(store.get(1)).toMatchObject({ title: 'renamed', comment_count: 1 });
  });

  it('adds created tasks and removes deleted ones', () => {
    store.apply({ kind: 'task.created', project: 1, data: task(3, 1) } as any);
    store.apply({ kind: 'task.deleted', project: 1, data: { id: 2 } } as any);
    expect(store.tasks().map((t) => t.id)).toEqual([1, 3]);
  });
});
