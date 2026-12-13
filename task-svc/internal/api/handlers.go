package api

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/store"
)

// ---- projects ----

func (s *Server) listProjects(c *gin.Context) {
	ps, err := s.Store.ProjectsFor(c.Request.Context(), currentUser(c).ID)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, ps)
}

func (s *Server) createProject(c *gin.Context) {
	var body struct {
		Name string `json:"name" binding:"required,min=1,max=120"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": err.Error()})
		return
	}
	p, err := s.Store.CreateProject(c.Request.Context(), strings.TrimSpace(body.Name), currentUser(c).ID)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, p)
}

func (s *Server) getProject(c *gin.Context) {
	id, err := idParam(c, "id")
	if err == nil {
		var p store.Project
		if p, err = s.Store.Project(c.Request.Context(), id, currentUser(c).ID); err == nil {
			c.JSON(http.StatusOK, p)
			return
		}
	}
	fail(c, err)
}

func (s *Server) deleteProject(c *gin.Context) {
	id, err := idParam(c, "id")
	if err == nil {
		if _, err = s.requireRole(c.Request.Context(), id, currentUser(c), store.Owner); err == nil {
			if err = s.Store.DeleteProject(c.Request.Context(), id); err == nil {
				s.publish(c, id, "project.deleted", gin.H{"id": id})
				c.Status(http.StatusNoContent)
				return
			}
		}
	}
	fail(c, err)
}

func (s *Server) listMembers(c *gin.Context) {
	id, err := idParam(c, "id")
	if err == nil {
		if _, err = s.requireRole(c.Request.Context(), id, currentUser(c), store.Viewer); err == nil {
			var ms []store.Member
			if ms, err = s.Store.Members(c.Request.Context(), id); err == nil {
				c.JSON(http.StatusOK, ms)
				return
			}
		}
	}
	fail(c, err)
}

// setMember lets owners add someone who has signed in at least once, by username or email.
func (s *Server) setMember(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := idParam(c, "id")
	if err != nil {
		fail(c, err)
		return
	}
	if _, err := s.requireRole(ctx, id, currentUser(c), store.Owner); err != nil {
		fail(c, err)
		return
	}
	var body struct {
		Username string     `json:"username" binding:"required"`
		Role     store.Role `json:"role" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !body.Role.Valid() {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": "username and a role of owner, editor or viewer are required"})
		return
	}
	u, err := s.Store.FindUser(ctx, strings.TrimSpace(body.Username))
	if errors.Is(err, store.ErrNotFound) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": "no user with that name has signed in yet"})
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	created, err := s.Store.SetMember(ctx, id, u.ID, body.Role)
	if err != nil {
		fail(c, err)
		return
	}
	m := store.Member{User: u, Role: body.Role}
	s.publish(c, id, "member.updated", m)
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, m)
}

func (s *Server) removeMember(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := idParam(c, "id")
	if err == nil {
		var uid int64
		if uid, err = idParam(c, "userId"); err == nil {
			if _, err = s.requireRole(ctx, id, currentUser(c), store.Owner); err == nil {
				if err = s.Store.RemoveMember(ctx, id, uid); err == nil {
					s.publish(c, id, "member.removed", gin.H{"user": uid})
					c.Status(http.StatusNoContent)
					return
				}
			}
		}
	}
	fail(c, err)
}

// ---- tasks ----

var validStatus = map[string]bool{"todo": true, "doing": true, "done": true}
var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func validDate(d *string) bool {
	if d == nil {
		return true
	}
	if !dateRe.MatchString(*d) {
		return false
	}
	_, err := time.Parse("2006-01-02", *d)
	return err == nil
}

func (s *Server) listTasks(c *gin.Context) {
	id, err := idParam(c, "id")
	if err == nil {
		if _, err = s.requireRole(c.Request.Context(), id, currentUser(c), store.Viewer); err == nil {
			var ts []store.Task
			if ts, err = s.Store.Tasks(c.Request.Context(), id, c.Query("status")); err == nil {
				c.JSON(http.StatusOK, ts)
				return
			}
		}
	}
	fail(c, err)
}

func (s *Server) checkAssignee(c *gin.Context, projectID int64, assignee *int64) error {
	if assignee == nil {
		return nil
	}
	ok, err := s.Store.IsMember(c.Request.Context(), projectID, *assignee)
	if err != nil {
		return err
	}
	if !ok {
		return errStatus(http.StatusBadRequest, "assignee must be a member of the project")
	}
	return nil
}

func (s *Server) createTask(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := idParam(c, "id")
	if err != nil {
		fail(c, err)
		return
	}
	if _, err := s.requireRole(ctx, id, currentUser(c), store.Editor); err != nil {
		fail(c, err)
		return
	}
	var body struct {
		Title       string  `json:"title" binding:"required,min=1,max=200"`
		Description string  `json:"description" binding:"max=10000"`
		Status      string  `json:"status"`
		AssigneeID  *int64  `json:"assignee_id"`
		DueDate     *string `json:"due_date"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": err.Error()})
		return
	}
	if body.Status != "" && !validStatus[body.Status] || !validDate(body.DueDate) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": "invalid status or due_date"})
		return
	}
	if err := s.checkAssignee(c, id, body.AssigneeID); err != nil {
		fail(c, err)
		return
	}
	t, err := s.Store.CreateTask(ctx, id, currentUser(c).ID, store.NewTask{
		Title: body.Title, Description: body.Description, Status: body.Status,
		AssigneeID: body.AssigneeID, DueDate: body.DueDate,
	})
	if err != nil {
		fail(c, err)
		return
	}
	s.publish(c, id, "task.created", t)
	c.JSON(http.StatusCreated, t)
}

// taskWithRole loads a task and checks the caller's role in its project.
func (s *Server) taskWithRole(c *gin.Context, minimum store.Role) (store.Task, error) {
	id, err := idParam(c, "id")
	if err != nil {
		return store.Task{}, err
	}
	t, err := s.Store.Task(c.Request.Context(), id)
	if err != nil {
		return store.Task{}, err
	}
	if _, err := s.requireRole(c.Request.Context(), t.ProjectID, currentUser(c), minimum); err != nil {
		if errors.Is(err, store.ErrNotFound) || isStatus(err, http.StatusNotFound) {
			return store.Task{}, errStatus(http.StatusNotFound, "task not found")
		}
		return store.Task{}, err
	}
	return t, nil
}

func isStatus(err error, status int) bool {
	var he *httpError
	return errors.As(err, &he) && he.status == status
}

func (s *Server) getTask(c *gin.Context) {
	t, err := s.taskWithRole(c, store.Viewer)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// optional distinguishes "field absent" from "field set to null" in a JSON PATCH body.
type optional[T any] struct {
	Set   bool
	Value *T
}

func (o *optional[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		return nil
	}
	var v T
	if err := jsonUnmarshal(b, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

// updateTask applies a PATCH only if the client's version is current; otherwise 409 with the
// current task so the UI can show what changed.
func (s *Server) updateTask(c *gin.Context) {
	t, err := s.taskWithRole(c, store.Editor)
	if err != nil {
		fail(c, err)
		return
	}
	var body struct {
		Version     *int             `json:"version"`
		Title       *string          `json:"title"`
		Description *string          `json:"description"`
		Status      *string          `json:"status"`
		AssigneeID  optional[int64]  `json:"assignee_id"`
		DueDate     optional[string] `json:"due_date"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": err.Error()})
		return
	}
	if body.Version == nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": "send the version you last read"})
		return
	}
	if (body.Title != nil && (len(*body.Title) == 0 || len(*body.Title) > 200)) ||
		(body.Status != nil && !validStatus[*body.Status]) || !validDate(body.DueDate.Value) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": "invalid title, status or due_date"})
		return
	}
	if err := s.checkAssignee(c, t.ProjectID, body.AssigneeID.Value); err != nil {
		fail(c, err)
		return
	}
	updated, err := s.Store.UpdateTask(c.Request.Context(), t.ID, *body.Version, store.TaskPatch{
		Title: body.Title, Description: body.Description, Status: body.Status,
		SetAssignee: body.AssigneeID.Set, AssigneeID: body.AssigneeID.Value,
		SetDueDate: body.DueDate.Set, DueDate: body.DueDate.Value,
	})
	if errors.Is(err, store.ErrConflict) {
		c.JSON(http.StatusConflict, gin.H{"detail": "task was changed by someone else", "current": updated})
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	s.publish(c, t.ProjectID, "task.updated", updated)
	c.JSON(http.StatusOK, updated)
}

func (s *Server) deleteTask(c *gin.Context) {
	t, err := s.taskWithRole(c, store.Editor)
	if err == nil {
		if err = s.Store.DeleteTask(c.Request.Context(), t.ID); err == nil {
			s.publish(c, t.ProjectID, "task.deleted", gin.H{"id": t.ID})
			c.Status(http.StatusNoContent)
			return
		}
	}
	fail(c, err)
}

// ---- comments ----

func (s *Server) listComments(c *gin.Context) {
	t, err := s.taskWithRole(c, store.Viewer)
	if err == nil {
		var cs []store.Comment
		if cs, err = s.Store.Comments(c.Request.Context(), t.ID); err == nil {
			c.JSON(http.StatusOK, cs)
			return
		}
	}
	fail(c, err)
}

func (s *Server) addComment(c *gin.Context) {
	t, err := s.taskWithRole(c, store.Editor)
	if err != nil {
		fail(c, err)
		return
	}
	var body struct {
		Body string `json:"body" binding:"required,min=1,max=5000"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": err.Error()})
		return
	}
	cm, err := s.Store.AddComment(c.Request.Context(), t.ID, currentUser(c).ID, body.Body)
	if err != nil {
		fail(c, err)
		return
	}
	s.publish(c, t.ProjectID, "comment.created", cm)
	c.JSON(http.StatusCreated, cm)
}

// ---- attachments ----

func (s *Server) listAttachments(c *gin.Context) {
	t, err := s.taskWithRole(c, store.Viewer)
	if err == nil {
		var as []store.Attachment
		if as, err = s.Store.Attachments(c.Request.Context(), t.ID); err == nil {
			c.JSON(http.StatusOK, as)
			return
		}
	}
	fail(c, err)
}

func (s *Server) uploadAttachment(c *gin.Context) {
	t, err := s.taskWithRole(c, store.Editor)
	if err != nil {
		fail(c, err)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, s.MaxUpload+(1<<20))
	fh, err := c.FormFile("file")
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": "attach a file of at most 10 MB in the 'file' field"})
		return
	}
	if fh.Size > s.MaxUpload {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"detail": "files are limited to 10 MB"})
		return
	}
	f, err := fh.Open()
	if err != nil {
		fail(c, err)
		return
	}
	defer f.Close()
	contentType := fh.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	name := path.Base(strings.ReplaceAll(fh.Filename, "\\", "/"))
	key := fmt.Sprintf("tasks/%d/%d-%s", t.ID, time.Now().UnixNano(), randomHex(6))
	if err := s.Files.Put(c.Request.Context(), key, f, fh.Size, contentType); err != nil {
		fail(c, err)
		return
	}
	a, err := s.Store.AddAttachment(c.Request.Context(), store.Attachment{
		TaskID: t.ID, ObjectKey: key, Filename: name, ContentType: contentType,
		Size: fh.Size, UploadedBy: currentUser(c).ID,
	})
	if err != nil {
		fail(c, err)
		return
	}
	s.publish(c, t.ProjectID, "attachment.created", a)
	c.JSON(http.StatusCreated, a)
}

// downloadAttachment streams the file through the API so access checks apply and the object
// store never has to be reachable from browsers.
func (s *Server) downloadAttachment(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := idParam(c, "id")
	if err != nil {
		fail(c, err)
		return
	}
	a, err := s.Store.Attachment(ctx, id)
	if err != nil {
		fail(c, err)
		return
	}
	t, err := s.Store.Task(ctx, a.TaskID)
	if err != nil {
		fail(c, err)
		return
	}
	if _, err := s.requireRole(ctx, t.ProjectID, currentUser(c), store.Viewer); err != nil {
		fail(c, err)
		return
	}
	r, err := s.Files.Get(ctx, a.ObjectKey)
	if err != nil {
		fail(c, err)
		return
	}
	defer r.Close()
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, a.Filename))
	c.DataFromReader(http.StatusOK, a.Size, a.ContentType, r, nil)
}
