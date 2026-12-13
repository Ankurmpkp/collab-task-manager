// Package api is the HTTP and WebSocket interface of the task service.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/auth"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/files"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/realtime"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/store"
)

type Server struct {
	Store          *store.Store
	Verifier       *auth.Verifier
	Events         realtime.Publisher
	Hub            *realtime.Hub
	Files          files.Store
	Replica        string
	MaxUpload      int64
	OriginPatterns []string // allowed WebSocket origins, e.g. "localhost:8080"
}

const userKey = "user"

func (s *Server) Router() *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	r.MaxMultipartMemory = 1 << 20

	r.GET("/api/health", s.health)
	r.GET("/ws/projects/:id", s.websocket)

	a := r.Group("/api", s.authenticate)
	a.GET("/me", s.me)
	a.GET("/projects", s.listProjects)
	a.POST("/projects", s.createProject)
	a.GET("/projects/:id", s.getProject)
	a.DELETE("/projects/:id", s.deleteProject)
	a.GET("/projects/:id/members", s.listMembers)
	a.POST("/projects/:id/members", s.setMember)
	a.DELETE("/projects/:id/members/:userId", s.removeMember)
	a.GET("/projects/:id/tasks", s.listTasks)
	a.POST("/projects/:id/tasks", s.createTask)
	a.GET("/tasks/:id", s.getTask)
	a.PATCH("/tasks/:id", s.updateTask)
	a.DELETE("/tasks/:id", s.deleteTask)
	a.GET("/tasks/:id/comments", s.listComments)
	a.POST("/tasks/:id/comments", s.addComment)
	a.GET("/tasks/:id/attachments", s.listAttachments)
	a.POST("/tasks/:id/attachments", s.uploadAttachment)
	a.GET("/attachments/:id/download", s.downloadAttachment)
	return r
}

// ---- helpers ----

type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func errStatus(status int, msg string) error { return &httpError{status, msg} }

// fail writes an error response. Unknown errors are logged and hidden from the client.
func fail(c *gin.Context, err error) {
	var he *httpError
	switch {
	case errors.As(err, &he):
		c.AbortWithStatusJSON(he.status, gin.H{"detail": he.msg})
	case errors.Is(err, store.ErrNotFound):
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"detail": "not found"})
	case errors.Is(err, store.ErrLastOwner):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": err.Error()})
	default:
		slog.Error("request failed", "path", c.FullPath(), "err", err)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"detail": "internal error"})
	}
}

func idParam(c *gin.Context, name string) (int64, error) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, errStatus(http.StatusNotFound, "not found")
	}
	return id, nil
}

func currentUser(c *gin.Context) store.User { return c.MustGet(userKey).(store.User) }

// requireRole checks the caller's project role. Non-members get 404 so they cannot discover
// which project ids exist; members without enough rights get 403.
func (s *Server) requireRole(ctx context.Context, projectID int64, u store.User, minimum store.Role) (store.Role, error) {
	role, err := s.Store.RoleIn(ctx, projectID, u.ID)
	if errors.Is(err, store.ErrNotFound) {
		return "", errStatus(http.StatusNotFound, "project not found")
	}
	if err != nil {
		return "", err
	}
	if role.Rank() < minimum.Rank() {
		return "", errStatus(http.StatusForbidden, "requires "+string(minimum)+" role")
	}
	return role, nil
}

// publish sends a live event after the change is committed. A failure is logged, not returned:
// the change is saved, and clients resync when they reconnect.
func (s *Server) publish(c *gin.Context, projectID int64, kind string, data any) {
	if err := s.Events.Publish(c.Request.Context(), projectID, kind, data); err != nil {
		slog.Warn("publish failed", "kind", kind, "project", projectID, "err", err)
	}
}

// ---- auth ----

func (s *Server) userFromToken(ctx context.Context, token string) (store.User, error) {
	claims, err := s.Verifier.Verify(token)
	if err != nil {
		return store.User{}, err
	}
	return s.Store.UpsertUser(ctx, claims.Subject, claims.PreferredUsername, claims.Email)
}

func (s *Server) authenticate(c *gin.Context) {
	h := c.GetHeader("Authorization")
	token, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || token == "" {
		c.Header("WWW-Authenticate", `Bearer realm="taskapp"`)
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"detail": "missing bearer token"})
		return
	}
	u, err := s.userFromToken(c.Request.Context(), token)
	if errors.Is(err, auth.ErrInvalidToken) {
		c.Header("WWW-Authenticate", `Bearer realm="taskapp", error="invalid_token"`)
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"detail": "invalid token"})
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	c.Set(userKey, u)
	c.Next()
}

func (s *Server) health(c *gin.Context) {
	if err := s.Store.Ping(c.Request.Context()); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "db down", "replica": s.Replica})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "replica": s.Replica, "websockets": s.Hub.Count()})
}

func (s *Server) me(c *gin.Context) { c.JSON(http.StatusOK, currentUser(c)) }
