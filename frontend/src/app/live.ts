import { inject, Injectable, OnDestroy, signal } from '@angular/core';
import { Subject } from 'rxjs';
import { AUTH } from './auth';
import { LiveEvent } from './models';

export type LiveStatus = 'connecting' | 'live' | 'reconnecting' | 'closed';

/**
 * One WebSocket per open board. If the connection drops (for example the replica it was on
 * restarts), it reconnects with backoff through the gateway, which routes it to a healthy
 * replica, and emits `resync` so the board reloads anything it missed.
 */
@Injectable()
export class Live implements OnDestroy {
  private readonly auth = inject(AUTH);
  private socket?: WebSocket;
  private attempts = 0;
  private stopped = false;
  private timer?: ReturnType<typeof setTimeout>;

  readonly status = signal<LiveStatus>('closed');
  readonly replica = signal<string>('');
  readonly events = new Subject<LiveEvent>();
  readonly resync = new Subject<void>();

  /** Factory so tests can supply a fake socket. */
  socketFactory = (url: string): WebSocket => new WebSocket(url);

  async connect(projectId: number): Promise<void> {
    this.stopped = false;
    this.status.set(this.attempts === 0 ? 'connecting' : 'reconnecting');
    const token = await this.auth.token();
    const proto = location.protocol === 'https:' ? 'wss' : 'ws';
    const ws = this.socketFactory(`${proto}://${location.host}/ws/projects/${projectId}?token=${encodeURIComponent(token)}`);
    this.socket = ws;

    ws.onmessage = (msg) => {
      const event = JSON.parse(msg.data) as LiveEvent;
      if (event.kind === 'hello') {
        const wasReconnect = this.attempts > 0;
        this.attempts = 0;
        this.status.set('live');
        this.replica.set(event.replica ?? '');
        if (wasReconnect) this.resync.next();
        return;
      }
      this.events.next(event);
    };
    ws.onclose = (e) => {
      if (this.stopped || e.code === 4401 || e.code === 4403) {
        this.status.set('closed');
        return;
      }
      this.attempts++;
      this.status.set('reconnecting');
      const delay = Math.min(250 * 2 ** (this.attempts - 1), 5000);
      this.timer = setTimeout(() => this.connect(projectId), delay);
    };
  }

  close(): void {
    this.stopped = true;
    clearTimeout(this.timer);
    this.socket?.close();
    this.status.set('closed');
  }

  ngOnDestroy(): void {
    this.close();
  }
}
