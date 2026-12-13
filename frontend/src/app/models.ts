export type Role = 'owner' | 'editor' | 'viewer';
export type Status = 'todo' | 'doing' | 'done';

export interface User { id: number; name: string; email: string; }
export interface Project { id: number; name: string; created_at: string; role: Role; }
export interface Member { user: User; role: Role; }

export interface Task {
  id: number;
  project: number;
  title: string;
  description: string;
  status: Status;
  assignee_id: number | null;
  assignee_name: string | null;
  due_date: string | null;
  version: number;
  comment_count: number;
  created_at: string;
  updated_at: string;
}

export interface Comment { id: number; task: number; author_id: number; author_name: string; body: string; created_at: string; }
export interface Attachment { id: number; task: number; filename: string; content_type: string; size: number; created_at: string; }

/** Pushed over the WebSocket by the server. */
export interface LiveEvent {
  kind: string;
  project: number;
  data?: any;
  sent_at_ms?: number;
  replica?: string;
  role?: Role;
}
