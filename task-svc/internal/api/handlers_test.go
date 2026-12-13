package api_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestAuth(t *testing.T) {
	f := setup(t)
	cases := map[string]string{
		"missing token":   "",
		"expired":         token("dana", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix(); c["iat"] = time.Now().Add(-2 * time.Hour).Unix() }),
		"wrong signature": token("dana", func(c jwt.MapClaims) { c["_key"] = "other" }),
		"wrong audience":  token("dana", func(c jwt.MapClaims) { c["aud"] = "other-api" }),
		"wrong issuer":    token("dana", func(c jwt.MapClaims) { c["iss"] = "https://evil.example/realms/taskapp" }),
		"HS256 token":     func() string { s, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "x", "iss": issuer, "aud": audience, "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("secret")); return s }(),
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			c := &client{t: t, base: f.ts.URL, token: tok}
			c.do("GET", "/api/me", nil).expect(401)
		})
	}
	me := (&client{t: t, base: f.ts.URL, token: token("dana")}).do("GET", "/api/me", nil).expect(200).json()
	if me["name"] != "dana" || me["email"] != "dana@example.com" {
		t.Fatalf("user not created from claims: %v", me)
	}
}

func TestProjectsAndRoles(t *testing.T) {
	f := setup(t)
	p := fmt.Sprintf("/api/projects/%d", f.project)

	if l := f.carol.do("GET", "/api/projects", nil).expect(200).list(); len(l) != 1 || l[0]["role"] != "viewer" {
		t.Fatalf("carol should see one project as viewer: %v", l)
	}
	eve := newClient(t, f.ts, "eve")
	eve.do("GET", p, nil).expect(404) // non-members cannot tell the project exists
	eve.do("GET", f.tasks(), nil).expect(404)

	f.carol.do("POST", f.tasks(), map[string]any{"title": "x"}).expect(403)
	f.bob.do("POST", p+"/members", map[string]any{"username": "carol", "role": "owner"}).expect(403)
	f.alice.do("POST", p+"/members", map[string]any{"username": "nobody", "role": "viewer"}).expect(400)
	f.alice.do("POST", p+"/members", map[string]any{"username": "bob", "role": "superuser"}).expect(400)

	alice := f.alice.do("GET", "/api/me", nil).json()
	f.alice.do("DELETE", fmt.Sprintf("%s/members/%d", p, id(alice)), nil).expect(400) // last owner
	f.alice.do("POST", p+"/members", map[string]any{"username": "alice", "role": "viewer"}).expect(400)

	f.bob.do("DELETE", p, nil).expect(403)
	f.alice.do("DELETE", p, nil).expect(204)
	f.alice.do("GET", p, nil).expect(404)
}

func TestTaskLifecycle(t *testing.T) {
	f := setup(t)
	task := f.newTask(t, f.bob, nil)
	if task["version"].(float64) != 1 || task["status"] != "todo" {
		t.Fatalf("unexpected new task: %v", task)
	}
	path := fmt.Sprintf("/api/tasks/%d", id(task))

	upd := f.bob.do("PATCH", path, map[string]any{"status": "doing", "version": 1}).expect(200).json()
	if upd["status"] != "doing" || upd["version"].(float64) != 2 {
		t.Fatalf("update not applied: %v", upd)
	}
	f.bob.do("PATCH", path, map[string]any{"title": "x"}).expect(400)                  // no version
	f.bob.do("PATCH", path, map[string]any{"status": "blocked", "version": 2}).expect(400) // bad status
	f.carol.do("PATCH", path, map[string]any{"title": "x", "version": 2}).expect(403)
	f.carol.do("GET", path, nil).expect(200)
	f.carol.do("DELETE", path, nil).expect(403)
	f.alice.do("DELETE", path, nil).expect(204)
	f.alice.do("GET", path, nil).expect(404)
}

func TestStaleUpdateGets409WithCurrentState(t *testing.T) {
	f := setup(t)
	path := fmt.Sprintf("/api/tasks/%d", id(f.newTask(t, f.alice, nil)))
	f.alice.do("PATCH", path, map[string]any{"title": "Alice's title", "version": 1}).expect(200)
	r := f.bob.do("PATCH", path, map[string]any{"title": "Bob's title", "version": 1}).expect(409).json()
	cur := r["current"].(map[string]any)
	if cur["title"] != "Alice's title" || cur["version"].(float64) != 2 {
		t.Fatalf("409 should carry the current task: %v", cur)
	}
}

func TestConcurrentUpdatesExactlyOneWins(t *testing.T) {
	f := setup(t)
	path := fmt.Sprintf("/api/tasks/%d", id(f.newTask(t, f.alice, nil)))
	var ok, conflict atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch f.bob.do("PATCH", path, map[string]any{"title": fmt.Sprintf("edit %d", i), "version": 1}).status {
			case 200:
				ok.Add(1)
			case 409:
				conflict.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 1 || conflict.Load() != 19 {
		t.Fatalf("want 1 success and 19 conflicts, got %d and %d", ok.Load(), conflict.Load())
	}
}

func TestAssignee(t *testing.T) {
	f := setup(t)
	outsider := newClient(t, f.ts, "frank").do("GET", "/api/me", nil).json()
	carol := f.carol.do("GET", "/api/me", nil).json()
	f.alice.do("POST", f.tasks(), map[string]any{"title": "x", "assignee_id": id(outsider)}).expect(400)
	task := f.newTask(t, f.alice, map[string]any{"title": "x", "assignee_id": id(carol), "due_date": "2027-01-15"})
	if task["assignee_name"] != "carol" || task["due_date"] != "2027-01-15" {
		t.Fatalf("assignee or due date not set: %v", task)
	}
	cleared := f.alice.do("PATCH", fmt.Sprintf("/api/tasks/%d", id(task)), map[string]any{"assignee_id": nil, "version": 1}).expect(200).json()
	if cleared["assignee_id"] != nil || cleared["due_date"] != "2027-01-15" {
		t.Fatalf("null should clear only the assignee: %v", cleared)
	}
	f.alice.do("POST", f.tasks(), map[string]any{"title": "x", "due_date": "2027-02-30"}).expect(400)
}

func TestFilterAndCommentCount(t *testing.T) {
	f := setup(t)
	a := f.newTask(t, f.alice, nil)
	f.newTask(t, f.alice, map[string]any{"title": "done one", "status": "done"})
	f.bob.do("POST", fmt.Sprintf("/api/tasks/%d/comments", id(a)), map[string]any{"body": "On it"}).expect(201)
	f.carol.do("POST", fmt.Sprintf("/api/tasks/%d/comments", id(a)), map[string]any{"body": "no"}).expect(403)

	todo := f.carol.do("GET", f.tasks()+"?status=todo", nil).expect(200).list()
	if len(todo) != 1 || todo[0]["comment_count"].(float64) != 1 {
		t.Fatalf("filter or comment count wrong: %v", todo)
	}
	comments := f.carol.do("GET", fmt.Sprintf("/api/tasks/%d/comments", id(a)), nil).expect(200).list()
	if len(comments) != 1 || comments[0]["author_name"] != "bob" {
		t.Fatalf("comments wrong: %v", comments)
	}
}

func TestAttachments(t *testing.T) {
	f := setup(t)
	task := f.newTask(t, f.alice, nil)
	a := upload(t, f.alice, id(task), "../../notes.txt", []byte("hello world")).expect(201).json()
	if a["size"].(float64) != 11 || a["filename"] != "notes.txt" {
		t.Fatalf("bad attachment: %v", a)
	}
	dl := f.carol.do("GET", fmt.Sprintf("/api/attachments/%d/download", id(a)), nil).expect(200)
	if string(dl.body) != "hello world" {
		t.Fatalf("download returned %q", dl.body)
	}
	upload(t, f.carol, id(task), "x.txt", []byte("x")).expect(403)
	upload(t, f.alice, id(task), "big.bin", make([]byte, 2<<20)).expect(400)
	newClient(t, f.ts, "mallory").do("GET", fmt.Sprintf("/api/attachments/%d/download", id(a)), nil).expect(404)
	if l := f.carol.do("GET", fmt.Sprintf("/api/tasks/%d/attachments", id(task)), nil).expect(200).list(); len(l) != 1 {
		t.Fatalf("want 1 attachment, got %v", l)
	}
}
