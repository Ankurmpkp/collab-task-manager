// Package realtime pushes project changes to browsers over WebSockets, across replicas.
//
// Every change is PUBLISHed to the Redis channel "project:<id>". Each replica runs one Hub that
// PSUBSCRIBEs to "project:*" and forwards each message to the WebSocket clients connected to it
// for that project. So a task saved through replica A reaches a browser connected to replica B,
// and any replica can die without the others losing their clients.
package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Event is what clients receive.
type Event struct {
	Kind    string `json:"kind"`
	Project int64  `json:"project"`
	Data    any    `json:"data,omitempty"`
	// Wall-clock ms when the server published the event; the latency test compares it with
	// the time the event arrives at each client.
	SentAtMs float64 `json:"sent_at_ms"`
	Replica  string  `json:"replica"`
}

// Publisher sends events. The API depends on this interface so tests can capture events.
type Publisher interface {
	Publish(ctx context.Context, projectID int64, kind string, data any) error
}

type RedisPublisher struct {
	rdb     *redis.Client
	replica string
}

func NewRedisPublisher(rdb *redis.Client, replica string) *RedisPublisher {
	return &RedisPublisher{rdb: rdb, replica: replica}
}

func channel(projectID int64) string { return "project:" + strconv.FormatInt(projectID, 10) }

func (p *RedisPublisher) Publish(ctx context.Context, projectID int64, kind string, data any) error {
	b, err := json.Marshal(Event{Kind: kind, Project: projectID, Data: data,
		SentAtMs: float64(time.Now().UnixMicro()) / 1000, Replica: p.replica})
	if err != nil {
		return err
	}
	return p.rdb.Publish(ctx, channel(projectID), b).Err()
}

// Client is one connected browser tab. Messages are queued on Send; a client that falls too far
// behind is disconnected rather than allowed to slow everyone down.
type Client struct {
	Project int64
	Send    chan []byte
	closed  chan struct{}
	once    sync.Once
}

func NewClient(project int64) *Client {
	return &Client{Project: project, Send: make(chan []byte, 256), closed: make(chan struct{})}
}

func (c *Client) Close()                  { c.once.Do(func() { close(c.closed) }) }
func (c *Client) Done() <-chan struct{}   { return c.closed }

type Hub struct {
	mu      sync.RWMutex
	clients map[int64]map[*Client]struct{}
}

func NewHub() *Hub { return &Hub{clients: map[int64]map[*Client]struct{}{}} }

func (h *Hub) Register(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[c.Project] == nil {
		h.clients[c.Project] = map[*Client]struct{}{}
	}
	h.clients[c.Project][c] = struct{}{}
}

func (h *Hub) Unregister(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients[c.Project], c)
	if len(h.clients[c.Project]) == 0 {
		delete(h.clients, c.Project)
	}
}

func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for _, cs := range h.clients {
		n += len(cs)
	}
	return n
}

// Broadcast delivers a raw event to this replica's clients for the project.
func (h *Hub) Broadcast(projectID int64, msg []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients[projectID] {
		select {
		case c.Send <- msg:
		default:
			slog.Warn("dropping slow websocket client", "project", projectID)
			c.Close()
		}
	}
}

// Run subscribes to every project channel and fans messages out until ctx ends. If Redis drops,
// go-redis reconnects and resubscribes on its own.
func (h *Hub) Run(ctx context.Context, rdb *redis.Client) error {
	sub := rdb.PSubscribe(ctx, "project:*")
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	ch := sub.Channel(redis.WithChannelSize(1024))
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-ch:
			if !ok {
				return nil
			}
			id, err := strconv.ParseInt(strings.TrimPrefix(m.Channel, "project:"), 10, 64)
			if err != nil {
				continue
			}
			h.Broadcast(id, []byte(m.Payload))
		}
	}
}
