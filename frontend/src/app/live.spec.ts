import { TestBed } from '@angular/core/testing';
import { AUTH } from './auth';
import { Live } from './live';

/** Minimal stand-in for a browser WebSocket that the test drives by hand. */
class FakeSocket {
  onmessage: ((m: { data: string }) => void) | null = null;
  onclose: ((e: { code: number }) => void) | null = null;
  closed = false;
  constructor(readonly url: string) {}
  hello(replica: string) { this.onmessage?.({ data: JSON.stringify({ kind: 'hello', replica }) }); }
  send(event: object) { this.onmessage?.({ data: JSON.stringify(event) }); }
  drop(code = 1006) { this.onclose?.({ code }); }
  close() { this.closed = true; }
}

describe('Live', () => {
  let live: Live;
  let sockets: FakeSocket[];

  beforeEach(() => {
    vi.useFakeTimers();
    TestBed.configureTestingModule({
      providers: [Live, { provide: AUTH, useValue: { token: async () => 'tok' } }],
    });
    live = TestBed.inject(Live);
    sockets = [];
    live.socketFactory = (url) => {
      const s = new FakeSocket(url);
      sockets.push(s);
      return s as unknown as WebSocket;
    };
  });
  afterEach(() => vi.useRealTimers());

  it('connects with the token and goes live on hello', async () => {
    await live.connect(7);
    expect(sockets[0].url).toContain('/ws/projects/7?token=tok');
    expect(live.status()).toBe('connecting');
    sockets[0].hello('task-svc-1');
    expect(live.status()).toBe('live');
    expect(live.replica()).toBe('task-svc-1');
  });

  it('forwards events', async () => {
    const seen: string[] = [];
    live.events.subscribe((e) => seen.push(e.kind));
    await live.connect(7);
    sockets[0].hello('task-svc-1');
    sockets[0].send({ kind: 'task.updated', project: 7, data: { id: 1 } });
    expect(seen).toEqual(['task.updated']);
  });

  it('reconnects after a drop and asks the board to resync', async () => {
    let resyncs = 0;
    live.resync.subscribe(() => resyncs++);
    await live.connect(7);
    sockets[0].hello('task-svc-2');
    sockets[0].drop();
    expect(live.status()).toBe('reconnecting');
    await vi.advanceTimersByTimeAsync(250);
    expect(sockets.length).toBe(2);
    sockets[1].hello('task-svc-1');
    expect(live.status()).toBe('live');
    expect(live.replica()).toBe('task-svc-1');
    expect(resyncs).toBe(1);
  });

  it('backs off between failed attempts', async () => {
    await live.connect(7);
    sockets[0].drop();
    await vi.advanceTimersByTimeAsync(250);
    sockets[1].drop();
    await vi.advanceTimersByTimeAsync(499);
    expect(sockets.length).toBe(2);
    await vi.advanceTimersByTimeAsync(1);
    expect(sockets.length).toBe(3);
  });

  it('does not reconnect when the server rejects the token or membership', async () => {
    await live.connect(7);
    sockets[0].drop(4403);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(sockets.length).toBe(1);
    expect(live.status()).toBe('closed');
  });

  it('stops reconnecting after close()', async () => {
    await live.connect(7);
    live.close();
    sockets[0].drop();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(sockets.length).toBe(1);
    expect(sockets[0].closed).toBe(true);
  });
});
