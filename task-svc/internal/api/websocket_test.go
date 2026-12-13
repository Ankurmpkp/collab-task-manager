package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func dial(t *testing.T, ts *httptest.Server, project int64, tok string) (*websocket.Conn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := strings.Replace(ts.URL, "http", "ws", 1) + fmt.Sprintf("/ws/projects/%d?token=%s", project, tok)
	conn, _, err := websocket.Dial(ctx, url, nil)
	return conn, err
}

func next(t *testing.T, conn *websocket.Conn, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, b, err := conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

func mustNext(t *testing.T, conn *websocket.Conn, kind string) map[string]any {
	t.Helper()
	m, err := next(t, conn, 3*time.Second)
	if err != nil {
		t.Fatalf("waiting for %s: %v", kind, err)
	}
	if m["kind"] != kind {
		t.Fatalf("want %s, got %v", kind, m)
	}
	return m
}

func TestMemberReceivesLiveEvents(t *testing.T) {
	f := setup(t)
	conn, err := dial(t, f.ts, f.project, token("carol"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if hello := mustNext(t, conn, "hello"); hello["role"] != "viewer" {
		t.Fatalf("hello: %v", hello)
	}
	task := f.newTask(t, f.alice, nil)
	created := mustNext(t, conn, "task.created")
	if created["data"].(map[string]any)["id"].(float64) != float64(id(task)) || created["sent_at_ms"] == nil {
		t.Fatalf("created: %v", created)
	}
	path := fmt.Sprintf("/api/tasks/%d", id(task))
	f.alice.do("PATCH", path, map[string]any{"status": "done", "version": 1}).expect(200)
	mustNext(t, conn, "task.updated")

	// A rejected (409) update must not produce an event.
	f.bob.do("PATCH", path, map[string]any{"status": "todo", "version": 1}).expect(409)
	f.bob.do("POST", path+"/comments", map[string]any{"body": "hi"}).expect(201)
	mustNext(t, conn, "comment.created")
}

func TestEventsCrossReplicas(t *testing.T) {
	f := setup(t)
	b := replica(t, "replica-b")
	conn, err := dial(t, b, f.project, token("carol")) // connected to replica B
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if mustNext(t, conn, "hello")["replica"] != "replica-b" {
		t.Fatal("expected to be on replica-b")
	}
	f.newTask(t, f.alice, nil) // saved through replica A
	ev := mustNext(t, conn, "task.created")
	if ev["replica"] != "replica-a" {
		t.Fatalf("event should come from replica-a: %v", ev)
	}
}

func TestWebSocketRejectsBadTokenAndNonMembers(t *testing.T) {
	f := setup(t)
	newClient(t, f.ts, "eve")
	for name, tc := range map[string]struct {
		tok  string
		code websocket.StatusCode
	}{
		"no token":   {"", 4401},
		"non-member": {token("eve"), 4403},
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := dial(t, f.ts, f.project, tc.tok)
			if err != nil {
				t.Fatal(err)
			}
			_, err = next(t, conn, 3*time.Second)
			if websocket.CloseStatus(err) != tc.code {
				t.Fatalf("want close %d, got %v", tc.code, err)
			}
		})
	}
}

func TestPing(t *testing.T) {
	f := setup(t)
	conn, err := dial(t, f.ts, f.project, token("bob"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	mustNext(t, conn, "hello")
	conn.Write(context.Background(), websocket.MessageText, []byte(`{"kind":"ping"}`))
	mustNext(t, conn, "pong")
}
