// Package store is the Postgres data layer. All SQL uses bound parameters.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
	"github.com/jmoiron/sqlx"
	"github.com/pressly/goose/v3"

	"github.com/Ankurmpkp/collab-task-manager/task-svc/migrations"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrConflict  = errors.New("version conflict")
	ErrLastOwner = errors.New("a project needs at least one owner")
)

type Role string

const (
	Owner  Role = "owner"  // everything, including members and deleting the project
	Editor Role = "editor" // create and edit tasks, comment, attach files
	Viewer Role = "viewer" // read only
)

func (r Role) Rank() int {
	switch r {
	case Owner:
		return 2
	case Editor:
		return 1
	case Viewer:
		return 0
	}
	return -1
}

func (r Role) Valid() bool { return r.Rank() >= 0 }

type User struct {
	ID    int64  `db:"id" json:"id"`
	Sub   string `db:"sub" json:"-"`
	Name  string `db:"name" json:"name"`
	Email string `db:"email" json:"email"`
}

type Project struct {
	ID        int64     `db:"id" json:"id"`
	Name      string    `db:"name" json:"name"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	Role      Role      `db:"role" json:"role"`
}

type Member struct {
	User User `db:"user" json:"user"`
	Role Role `db:"role" json:"role"`
}

type Task struct {
	ID           int64      `db:"id" json:"id"`
	ProjectID    int64      `db:"project_id" json:"project"`
	Title        string     `db:"title" json:"title"`
	Description  string     `db:"description" json:"description"`
	Status       string     `db:"status" json:"status"`
	AssigneeID   *int64     `db:"assignee_id" json:"assignee_id"`
	AssigneeName *string    `db:"assignee_name" json:"assignee_name"`
	DueDate      *string    `db:"due_date" json:"due_date"`
	Version      int        `db:"version" json:"version"`
	CommentCount int        `db:"comment_count" json:"comment_count"`
	CreatedAt    time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt    time.Time  `db:"updated_at" json:"updated_at"`
}

type Comment struct {
	ID         int64     `db:"id" json:"id"`
	TaskID     int64     `db:"task_id" json:"task"`
	AuthorID   int64     `db:"author_id" json:"author_id"`
	AuthorName string    `db:"author_name" json:"author_name"`
	Body       string    `db:"body" json:"body"`
	CreatedAt  time.Time `db:"created_at" json:"created_at"`
}

type Attachment struct {
	ID          int64     `db:"id" json:"id"`
	TaskID      int64     `db:"task_id" json:"task"`
	ObjectKey   string    `db:"object_key" json:"-"`
	Filename    string    `db:"filename" json:"filename"`
	ContentType string    `db:"content_type" json:"content_type"`
	Size        int64     `db:"size" json:"size"`
	UploadedBy  int64     `db:"uploaded_by" json:"uploaded_by"`
	CreatedAt   time.Time `db:"created_at" json:"created_at"`
}

type Store struct {
	db *sqlx.DB
}

func Open(ctx context.Context, url string) (*Store, error) {
	db, err := sqlx.ConnectContext(ctx, "pgx", url)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(25)
	db.SetConnMaxIdleTime(5 * time.Minute)
	return &Store{db: db}, nil
}

// Migrate applies the embedded migrations. Safe to run from several replicas: goose takes a lock.
func (s *Store) Migrate() error {
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	return goose.Up(s.db.DB, ".")
}

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
func (s *Store) Close() error                   { return s.db.Close() }

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// ---- users ----

// UpsertUser creates the user on first sight and keeps name and email in sync with the token.
func (s *Store) UpsertUser(ctx context.Context, sub, name, email string) (User, error) {
	var u User
	err := s.db.GetContext(ctx, &u, `
		INSERT INTO users (sub, name, email) VALUES ($1, $2, $3)
		ON CONFLICT (sub) DO UPDATE SET name = EXCLUDED.name, email = EXCLUDED.email
		    WHERE users.name IS DISTINCT FROM EXCLUDED.name OR users.email IS DISTINCT FROM EXCLUDED.email
		RETURNING id, sub, name, email`, sub, name, email)
	if errors.Is(err, sql.ErrNoRows) { // unchanged row: DO UPDATE ... WHERE returned nothing
		err = s.db.GetContext(ctx, &u, `SELECT id, sub, name, email FROM users WHERE sub = $1`, sub)
	}
	return u, err
}

func (s *Store) FindUser(ctx context.Context, nameOrEmail string) (User, error) {
	var u User
	err := s.db.GetContext(ctx, &u, `
		SELECT id, sub, name, email FROM users
		WHERE lower(name) = lower($1) OR lower(email) = lower($1) ORDER BY id LIMIT 1`, nameOrEmail)
	return u, notFound(err)
}

// ---- projects and roles ----

// RoleIn returns the user's role in the project, or ErrNotFound if they are not a member.
func (s *Store) RoleIn(ctx context.Context, projectID, userID int64) (Role, error) {
	var r Role
	err := s.db.GetContext(ctx, &r, `SELECT role FROM memberships WHERE project_id = $1 AND user_id = $2`, projectID, userID)
	return r, notFound(err)
}

func (s *Store) CreateProject(ctx context.Context, name string, owner int64) (Project, error) {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	var p Project
	if err := tx.GetContext(ctx, &p, `INSERT INTO projects (name, created_by) VALUES ($1, $2) RETURNING id, name, created_at`, name, owner); err != nil {
		return Project{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memberships (project_id, user_id, role) VALUES ($1, $2, 'owner')`, p.ID, owner); err != nil {
		return Project{}, err
	}
	p.Role = Owner
	return p, tx.Commit()
}

func (s *Store) ProjectsFor(ctx context.Context, userID int64) ([]Project, error) {
	ps := []Project{}
	err := s.db.SelectContext(ctx, &ps, `
		SELECT p.id, p.name, p.created_at, m.role FROM projects p
		JOIN memberships m ON m.project_id = p.id WHERE m.user_id = $1 ORDER BY p.id`, userID)
	return ps, err
}

func (s *Store) Project(ctx context.Context, projectID, userID int64) (Project, error) {
	var p Project
	err := s.db.GetContext(ctx, &p, `
		SELECT p.id, p.name, p.created_at, m.role FROM projects p
		JOIN memberships m ON m.project_id = p.id WHERE p.id = $1 AND m.user_id = $2`, projectID, userID)
	return p, notFound(err)
}

func (s *Store) DeleteProject(ctx context.Context, projectID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM projects WHERE id = $1`, projectID)
	return err
}

func (s *Store) Members(ctx context.Context, projectID int64) ([]Member, error) {
	ms := []Member{}
	err := s.db.SelectContext(ctx, &ms, `
		SELECT u.id AS "user.id", u.sub AS "user.sub", u.name AS "user.name", u.email AS "user.email", m.role
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.project_id = $1 ORDER BY u.id`, projectID)
	return ms, err
}

// SetMember adds a member or changes their role. Returns true if the member is new.
func (s *Store) SetMember(ctx context.Context, projectID, userID int64, role Role) (bool, error) {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := lockOwners(ctx, tx, projectID); err != nil {
		return false, err
	}
	var prev sql.NullString
	_ = tx.GetContext(ctx, &prev, `SELECT role FROM memberships WHERE project_id = $1 AND user_id = $2`, projectID, userID)
	if prev.String == string(Owner) && role != Owner {
		if err := ensureAnotherOwner(ctx, tx, projectID, userID); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO memberships (project_id, user_id, role) VALUES ($1, $2, $3)
		ON CONFLICT (project_id, user_id) DO UPDATE SET role = EXCLUDED.role`, projectID, userID, role); err != nil {
		return false, err
	}
	return !prev.Valid, tx.Commit()
}

func (s *Store) RemoveMember(ctx context.Context, projectID, userID int64) error {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockOwners(ctx, tx, projectID); err != nil {
		return err
	}
	var role Role
	if err := tx.GetContext(ctx, &role, `SELECT role FROM memberships WHERE project_id = $1 AND user_id = $2`, projectID, userID); err != nil {
		return notFound(err)
	}
	if role == Owner {
		if err := ensureAnotherOwner(ctx, tx, projectID, userID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memberships WHERE project_id = $1 AND user_id = $2`, projectID, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// lockOwners serializes membership changes per project so two owners cannot demote each other
// at the same moment and leave the project ownerless.
func lockOwners(ctx context.Context, tx *sqlx.Tx, projectID int64) error {
	_, err := tx.ExecContext(ctx, `SELECT id FROM projects WHERE id = $1 FOR UPDATE`, projectID)
	return err
}

func ensureAnotherOwner(ctx context.Context, tx *sqlx.Tx, projectID, userID int64) error {
	var n int
	if err := tx.GetContext(ctx, &n, `SELECT count(*) FROM memberships WHERE project_id = $1 AND role = 'owner' AND user_id <> $2`, projectID, userID); err != nil {
		return err
	}
	if n == 0 {
		return ErrLastOwner
	}
	return nil
}

// ---- tasks ----

const taskSelect = `
	SELECT t.id, t.project_id, t.title, t.description, t.status, t.assignee_id, u.name AS assignee_name,
	       to_char(t.due_date, 'YYYY-MM-DD') AS due_date, t.version, t.created_at, t.updated_at,
	       (SELECT count(*) FROM comments c WHERE c.task_id = t.id) AS comment_count
	FROM tasks t LEFT JOIN users u ON u.id = t.assignee_id`

func (s *Store) Tasks(ctx context.Context, projectID int64, status string) ([]Task, error) {
	ts := []Task{}
	err := s.db.SelectContext(ctx, &ts, taskSelect+` WHERE t.project_id = $1 AND ($2 = '' OR t.status = $2) ORDER BY t.id`, projectID, status)
	return ts, err
}

func (s *Store) Task(ctx context.Context, taskID int64) (Task, error) {
	var t Task
	err := s.db.GetContext(ctx, &t, taskSelect+` WHERE t.id = $1`, taskID)
	return t, notFound(err)
}

func (s *Store) IsMember(ctx context.Context, projectID, userID int64) (bool, error) {
	_, err := s.RoleIn(ctx, projectID, userID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

type NewTask struct {
	Title       string
	Description string
	Status      string
	AssigneeID  *int64
	DueDate     *string
}

func (s *Store) CreateTask(ctx context.Context, projectID, creator int64, n NewTask) (Task, error) {
	if n.Status == "" {
		n.Status = "todo"
	}
	var id int64
	err := s.db.GetContext(ctx, &id, `
		INSERT INTO tasks (project_id, title, description, status, assignee_id, due_date, created_by)
		VALUES ($1, $2, $3, $4, $5, $6::date, $7) RETURNING id`,
		projectID, n.Title, n.Description, n.Status, n.AssigneeID, n.DueDate, creator)
	if err != nil {
		return Task{}, err
	}
	return s.Task(ctx, id)
}

// TaskPatch holds the fields a PATCH changes. Nil means "leave as is". For assignee and due date,
// Set*=true with a nil value clears the field.
type TaskPatch struct {
	Title          *string
	Description    *string
	Status         *string
	SetAssignee    bool
	AssigneeID     *int64
	SetDueDate     bool
	DueDate        *string
}

// UpdateTask is a compare-and-set on the version column: it only applies if nobody else saved
// since the client read version `expected`. On a mismatch it returns ErrConflict and the current
// task, so the client can show what changed.
func (s *Store) UpdateTask(ctx context.Context, taskID int64, expected int, p TaskPatch) (Task, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET
		    title       = COALESCE($3, title),
		    description = COALESCE($4, description),
		    status      = COALESCE($5, status),
		    assignee_id = CASE WHEN $6 THEN $7 ELSE assignee_id END,
		    due_date    = CASE WHEN $8 THEN $9::date ELSE due_date END,
		    version     = version + 1,
		    updated_at  = now()
		WHERE id = $1 AND version = $2`,
		taskID, expected, p.Title, p.Description, p.Status, p.SetAssignee, p.AssigneeID, p.SetDueDate, p.DueDate)
	if err != nil {
		return Task{}, err
	}
	n, _ := res.RowsAffected()
	current, err := s.Task(ctx, taskID)
	if err != nil {
		return Task{}, err
	}
	if n == 0 {
		return current, ErrConflict
	}
	return current, nil
}

func (s *Store) DeleteTask(ctx context.Context, taskID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM tasks WHERE id = $1`, taskID)
	return err
}

// ---- comments ----

func (s *Store) Comments(ctx context.Context, taskID int64) ([]Comment, error) {
	cs := []Comment{}
	err := s.db.SelectContext(ctx, &cs, `
		SELECT c.id, c.task_id, c.author_id, u.name AS author_name, c.body, c.created_at
		FROM comments c JOIN users u ON u.id = c.author_id WHERE c.task_id = $1 ORDER BY c.id`, taskID)
	return cs, err
}

func (s *Store) AddComment(ctx context.Context, taskID, author int64, body string) (Comment, error) {
	var c Comment
	err := s.db.GetContext(ctx, &c, `
		WITH ins AS (INSERT INTO comments (task_id, author_id, body) VALUES ($1, $2, $3) RETURNING *)
		SELECT ins.id, ins.task_id, ins.author_id, u.name AS author_name, ins.body, ins.created_at
		FROM ins JOIN users u ON u.id = ins.author_id`, taskID, author, body)
	return c, err
}

// ---- attachments ----

func (s *Store) Attachments(ctx context.Context, taskID int64) ([]Attachment, error) {
	as := []Attachment{}
	err := s.db.SelectContext(ctx, &as, `SELECT * FROM attachments WHERE task_id = $1 ORDER BY id`, taskID)
	return as, err
}

func (s *Store) Attachment(ctx context.Context, id int64) (Attachment, error) {
	var a Attachment
	err := s.db.GetContext(ctx, &a, `SELECT * FROM attachments WHERE id = $1`, id)
	return a, notFound(err)
}

func (s *Store) AddAttachment(ctx context.Context, a Attachment) (Attachment, error) {
	err := s.db.GetContext(ctx, &a, `
		INSERT INTO attachments (task_id, object_key, filename, content_type, size, uploaded_by)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING *`,
		a.TaskID, a.ObjectKey, a.Filename, a.ContentType, a.Size, a.UploadedBy)
	return a, err
}

// TruncateAll empties every table. Tests only.
func (s *Store) TruncateAll(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `TRUNCATE attachments, comments, tasks, memberships, projects, users RESTART IDENTITY CASCADE`)
	if err != nil {
		return fmt.Errorf("truncate: %w", err)
	}
	return nil
}
