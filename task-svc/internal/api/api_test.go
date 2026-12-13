package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/api"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/auth"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/realtime"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/store"
)

const (
	issuer   = "http://keycloak.test/realms/taskapp"
	audience = "taskapp-api"
)

var (
	signingKey, _ = rsa.GenerateKey(rand.Reader, 2048)
	otherKey, _   = rsa.GenerateKey(rand.Reader, 2048)
	db            *store.Store
	rdb           *redis.Client
)

// TestMain starts real Postgres and Redis containers once for the whole package.
func TestMain(m *testing.M) {
	ctx := context.Background()
	pg, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("taskapp"), tcpostgres.WithUsername("taskapp"), tcpostgres.WithPassword("taskapp"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(60*time.Second)))
	if err != nil {
		panic(err)
	}
	rc, err := tcredis.Run(ctx, "redis:7-alpine")
	if err != nil {
		panic(err)
	}
	dsn, _ := pg.ConnectionString(ctx, "sslmode=disable")
	if db, err = store.Open(ctx, dsn); err != nil {
		panic(err)
	}
	if err := db.Migrate(); err != nil {
		panic(err)
	}
	redisURL, _ := rc.ConnectionString(ctx)
	opts, _ := redis.ParseURL(redisURL)
	rdb = redis.NewClient(opts)
	gin.SetMode(gin.TestMode)

	code := m.Run()
	_ = pg.Terminate(ctx)
	_ = rc.Terminate(ctx)
	os.Exit(code)
}

// memFiles is an in-memory object store.
type memFiles struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (f *memFiles) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	b, err := io.ReadAll(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[key] = b
	return err
}

func (f *memFiles) Get(_ context.Context, key string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return io.NopCloser(bytes.NewReader(f.m[key])), nil
}

// replica starts one API server (one "replica") with its own Hub, sharing Postgres and Redis.
func replica(t *testing.T, name string) *httptest.Server {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	hub := realtime.NewHub()
	go hub.Run(ctx, rdb)
	srv := &api.Server{
		Store: db,
		Verifier: auth.NewStaticVerifier(func(*jwt.Token) (any, error) { return &signingKey.PublicKey, nil },
			issuer, audience),
		Events: realtime.NewRedisPublisher(rdb, name), Hub: hub, Files: &memFiles{m: map[string][]byte{}},
		Replica: name, MaxUpload: 1 << 20, OriginPatterns: []string{"*"},
	}
	ts := httptest.NewServer(srv.Router())
	t.Cleanup(func() { ts.Close(); cancel() })
	time.Sleep(50 * time.Millisecond) // let the hub subscribe
	return ts
}

func token(user string, mutate ...func(jwt.MapClaims)) string {
	now := time.Now()
	claims := jwt.MapClaims{
		"sub": "sub-" + user, "preferred_username": user, "email": user + "@example.com",
		"iss": issuer, "aud": audience, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	key := signingKey
	for _, m := range mutate {
		m(claims)
	}
	if claims["_key"] == "other" {
		key = otherKey
		delete(claims, "_key")
	}
	s, _ := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
	return s
}

type client struct {
	t     *testing.T
	base  string
	token string
}

func newClient(t *testing.T, ts *httptest.Server, user string) *client {
	c := &client{t: t, base: ts.URL, token: token(user)}
	c.do("GET", "/api/me", nil).expect(200)
	return c
}

type resp struct {
	t      *testing.T
	status int
	body   []byte
}

func (r resp) expect(status int) resp {
	r.t.Helper()
	if r.status != status {
		r.t.Fatalf("expected %d, got %d: %s", status, r.status, r.body)
	}
	return r
}

func (r resp) json() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(r.body, &m)
	return m
}

func (r resp) list() []map[string]any {
	var l []map[string]any
	_ = json.Unmarshal(r.body, &l)
	return l
}

func (c *client) do(method, path string, body any) resp {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return send(c.t, req)
}

func send(t *testing.T, req *http.Request) resp {
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{t: t, status: res.StatusCode, body: b}
}

func id(m map[string]any) int64 { return int64(m["id"].(float64)) }

// fixture: Alice owns a project, Bob is an editor, Carol a viewer.
type fixture struct {
	ts                 *httptest.Server
	alice, bob, carol  *client
	project            int64
}

func setup(t *testing.T) fixture {
	t.Helper()
	if err := db.TruncateAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := replica(t, "replica-a")
	f := fixture{ts: ts, alice: newClient(t, ts, "alice"), bob: newClient(t, ts, "bob"), carol: newClient(t, ts, "carol")}
	f.project = id(f.alice.do("POST", "/api/projects", map[string]any{"name": "Launch"}).expect(201).json())
	f.alice.do("POST", fmt.Sprintf("/api/projects/%d/members", f.project), map[string]any{"username": "bob", "role": "editor"}).expect(201)
	f.alice.do("POST", fmt.Sprintf("/api/projects/%d/members", f.project), map[string]any{"username": "carol", "role": "viewer"}).expect(201)
	return f
}

func (f fixture) tasks() string { return fmt.Sprintf("/api/projects/%d/tasks", f.project) }

func (f fixture) newTask(t *testing.T, c *client, body map[string]any) map[string]any {
	t.Helper()
	if body == nil {
		body = map[string]any{"title": "Write launch post"}
	}
	return c.do("POST", f.tasks(), body).expect(201).json()
}

func upload(t *testing.T, c *client, taskID int64, name string, content []byte) resp {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, _ := w.CreateFormFile("file", name)
	part.Write(content)
	w.Close()
	req, _ := http.NewRequest("POST", fmt.Sprintf("%s/api/tasks/%d/attachments", c.base, taskID), &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+c.token)
	return send(t, req)
}
