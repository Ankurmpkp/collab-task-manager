import { HttpClient, HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { inject, Injectable } from '@angular/core';
import { from, Observable, switchMap } from 'rxjs';
import { AUTH } from './auth';
import { Attachment, Comment, Member, Project, Role, Status, Task } from './models';

/** Adds the Keycloak access token to every API call. */
export const authInterceptor: HttpInterceptorFn = (req, next) => {
  if (!req.url.startsWith('/api/')) return next(req);
  const auth = inject(AUTH);
  return from(auth.token()).pipe(
    switchMap((token) => next(req.clone({ setHeaders: { Authorization: `Bearer ${token}` } }))),
  );
};

export interface TaskPatch {
  title?: string;
  description?: string;
  status?: Status;
  assignee_id?: number | null;
  due_date?: string | null;
}

/** A 409 from PATCH: someone else saved first. `current` is the task as it is now. */
export function conflictOf(err: unknown): Task | null {
  return err instanceof HttpErrorResponse && err.status === 409 ? (err.error?.current as Task) : null;
}

@Injectable({ providedIn: 'root' })
export class Api {
  private readonly http = inject(HttpClient);

  projects(): Observable<Project[]> { return this.http.get<Project[]>('/api/projects'); }
  project(id: number): Observable<Project> { return this.http.get<Project>(`/api/projects/${id}`); }
  createProject(name: string): Observable<Project> { return this.http.post<Project>('/api/projects', { name }); }
  members(id: number): Observable<Member[]> { return this.http.get<Member[]>(`/api/projects/${id}/members`); }
  addMember(id: number, username: string, role: Role): Observable<Member> {
    return this.http.post<Member>(`/api/projects/${id}/members`, { username, role });
  }

  tasks(projectId: number): Observable<Task[]> { return this.http.get<Task[]>(`/api/projects/${projectId}/tasks`); }
  createTask(projectId: number, title: string): Observable<Task> {
    return this.http.post<Task>(`/api/projects/${projectId}/tasks`, { title });
  }
  /** Compare-and-set: fails with 409 if `version` is no longer current. */
  updateTask(task: Task, patch: TaskPatch): Observable<Task> {
    return this.http.patch<Task>(`/api/tasks/${task.id}`, { ...patch, version: task.version });
  }
  deleteTask(id: number): Observable<void> { return this.http.delete<void>(`/api/tasks/${id}`); }

  comments(taskId: number): Observable<Comment[]> { return this.http.get<Comment[]>(`/api/tasks/${taskId}/comments`); }
  addComment(taskId: number, body: string): Observable<Comment> {
    return this.http.post<Comment>(`/api/tasks/${taskId}/comments`, { body });
  }

  attachments(taskId: number): Observable<Attachment[]> {
    return this.http.get<Attachment[]>(`/api/tasks/${taskId}/attachments`);
  }
  upload(taskId: number, file: File): Observable<Attachment> {
    const form = new FormData();
    form.append('file', file);
    return this.http.post<Attachment>(`/api/tasks/${taskId}/attachments`, form);
  }
  download(id: number): Observable<Blob> {
    return this.http.get(`/api/attachments/${id}/download`, { responseType: 'blob' });
  }
}
