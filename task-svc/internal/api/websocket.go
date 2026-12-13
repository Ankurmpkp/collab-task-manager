package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/realtime"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/store"
)

// Close codes sent to the browser.
const (
	closeUnauthorized websocket.StatusCode = 4401
	closeForbidden    websocket.StatusCode = 4403
)

// websocket streams one project's events to a browser tab. The token comes as ?token= because
// browsers cannot set an Authorization header on a WebSocket handshake.
func (s *Server) websocket(c *gin.Context) {
	projectID, err := idParam(c, "id")
	if err != nil {
		fail(c, err)
		return
	}
	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{OriginPatterns: s.OriginPatterns})
	if err != nil {
		return // Accept already wrote the error response
	}
	ctx := c.Request.Context()

	u, err := s.userFromToken(ctx, c.Query("token"))
	if err != nil {
		conn.Close(closeUnauthorized, "invalid token")
		return
	}
	role, err := s.Store.RoleIn(ctx, projectID, u.ID)
	if errors.Is(err, store.ErrNotFound) {
		conn.Close(closeForbidden, "not a member")
		return
	}
	if err != nil {
		conn.Close(websocket.StatusInternalError, "error")
		return
	}

	client := realtime.NewClient(projectID)
	s.Hub.Register(client)
	defer s.Hub.Unregister(client)

	hello, _ := json.Marshal(gin.H{"kind": "hello", "project": projectID, "role": role, "replica": s.Replica})
	client.Send <- hello

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.readLoop(ctx, cancel, conn, client)

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "")
			return
		case <-client.Done():
			conn.Close(websocket.StatusPolicyViolation, "too slow")
			return
		case msg := <-client.Send:
			wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Write(wctx, websocket.MessageText, msg)
			wcancel()
			if err != nil {
				return
			}
		case <-ping.C:
			pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(pctx)
			pcancel()
			if err != nil {
				return
			}
		}
	}
}

func (s *Server) readLoop(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, client *realtime.Client) {
	defer cancel()
	conn.SetReadLimit(4096)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) == -1 && !errors.Is(err, context.Canceled) {
				slog.Debug("websocket read ended", "err", err)
			}
			return
		}
		var msg struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(data, &msg) == nil && msg.Kind == "ping" {
			select {
			case client.Send <- []byte(`{"kind":"pong"}`):
			default:
			}
		}
	}
}

var _ = http.StatusOK
