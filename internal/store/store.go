// Package store persists projects, issues, comments, labels, and ADRs in SQLite.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

var migrations = loadMigrations()

func loadMigrations() []string {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		panic(err)
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		want := fmt.Sprintf("%03d.sql", i+1)
		if e.Name() != want {
			panic(fmt.Sprintf("store: unexpected migration %q, want %q", e.Name(), want))
		}
		data, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			panic(err)
		}
		out[i] = string(data)
	}
	return out
}

// Sentinel errors; callers match them with errors.Is.
var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrInvalid  = errors.New("invalid")
)

const (
	statusDone   = "done"
	statusClosed = "closed"

	// EpicKind is the ProjectKinds entry for epic projects and the IssueKinds
	// entry for epics in a normal project.
	EpicKind = "epic"
)

// Statuses lists the valid issue statuses in workflow order.
var Statuses = []string{"open", "in_progress", "review", statusDone, statusClosed}

// ActiveStatuses is the default issue filter for work not yet finished.
var ActiveStatuses = []string{"open", "in_progress", "review"}

// FinishedStatuses are the terminal issue statuses eligible for pruning.
var FinishedStatuses = []string{statusDone, statusClosed}

// GlossaryModes lists the valid project glossary settings ("repo" or "off").
// An empty string indicates the mode has not been configured yet.
var GlossaryModes = []string{"repo", "off"}

// ADRModes lists the valid project ADR settings ("et", "repo", or "off").
// An empty string indicates the mode has not been configured yet.
var ADRModes = []string{"et", "repo", "off"}

// ProjectKinds lists the valid project kinds; new projects default to the first.
var ProjectKinds = []string{"normal", EpicKind}

// IssueKinds lists the valid issue kinds; new issues default to the first.
var IssueKinds = []string{"normal", EpicKind}

// ADRStatuses lists the valid ADR statuses; new ADRs start as the first.
var ADRStatuses = []string{"accepted", "superseded", "deprecated"}

// ActiveADRStatuses is the default ADR filter for decisions still in force.
var ActiveADRStatuses = []string{"accepted"}

var (
	keyRe    = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)
	labelRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)
	refRe    = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{1,9})-([0-9]+)$`)
	adrRefRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{1,9})-(?i:adr)-([0-9]+)$`)
)

// Store is a handle to the SQLite tracker database. It is safe for concurrent use.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// PathIn returns the database path under the XDG data directory dataDir:
// dataDir/embedded-tracker/tracker.db.
func PathIn(dataDir string) string {
	return filepath.Join(dataDir, "embedded-tracker", "tracker.db")
}

// DefaultPath returns PathIn($XDG_DATA_HOME), falling back to ~/.local/share.
func DefaultPath() string {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "tracker.db"
		}
		dir = filepath.Join(home, ".local", "share")
	}
	return PathIn(dir)
}

// Open opens (creating if necessary) the SQLite database at path and applies
// any pending schema migrations.
func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}
	s := &Store{
		db:  db,
		now: func() time.Time { return time.Now().UTC() },
	}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database handle.
func (s *Store) Close() error {
	return s.db.Close()
}

// dsn constructs a file: URI with percent-encoded path segments so characters
// such as '?', '#', '%' and spaces reach SQLite literally, while keeping
// relative paths relative via Opaque.
func dsn(path string) string {
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Set("_txlock", "immediate")
	u := url.URL{
		Scheme:   "file",
		Opaque:   (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath(),
		RawQuery: q.Encode(),
	}
	return u.String()
}

func (s *Store) migrate() error {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	var version int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version >= len(migrations) {
		return nil
	}

	// Disable foreign keys at the connection level so table-rebuilding
	// migrations (such as 008) do not trigger cascading deletes; each step
	// verifies integrity with PRAGMA foreign_key_check before committing.
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`)
	}()

	for i := version; i < len(migrations); i++ {
		if err := applyMigration(ctx, conn, i); err != nil {
			return err
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *sql.Conn, idx int) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, migrations[idx]); err != nil {
		return fmt.Errorf("migration %d: %w", idx+1, err)
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	hasViolation := rows.Next()
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if hasViolation {
		return fmt.Errorf("migration %d: breaks a foreign key", idx+1)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, idx+1)); err != nil {
		return err
	}
	return tx.Commit()
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type scanner interface {
	Scan(dest ...any) error
}

func ts(t time.Time) string {
	return t.Format(time.RFC3339Nano)
}

func parseTS(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("bad timestamp %q in database: %w", raw, err)
	}
	return t, nil
}

func parseNullTS(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid {
		return nil, nil
	}
	t, err := parseTS(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func nullTS(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ts(*t)
}

func isUniqueViolation(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}

func parseRef(ref string) (string, int64, error) {
	m := refRe.FindStringSubmatch(ref)
	if m == nil {
		return "", 0, fmt.Errorf("%w: bad issue ref %q (want KEY-N, e.g. ET-12)", ErrInvalid, ref)
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("%w: bad issue number in %q", ErrInvalid, ref)
	}
	return strings.ToUpper(m[1]), n, nil
}

func parseADRRef(ref string) (string, int64, error) {
	m := adrRefRe.FindStringSubmatch(ref)
	if m == nil {
		return "", 0, fmt.Errorf("%w: bad ADR ref %q (want KEY-ADR-N, e.g. ET-ADR-3)", ErrInvalid, ref)
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("%w: bad ADR number in %q", ErrInvalid, ref)
	}
	return strings.ToUpper(m[1]), n, nil
}

func normTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("%w: title must not be empty", ErrInvalid)
	}
	return title, nil
}

func likePattern(query string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
	return "%" + escaped + "%"
}

const (
	issuesTable = "issues"
	adrsTable   = "adrs"
)

func nextNumber(ctx context.Context, tx *sql.Tx, table, projectKey string) (int64, int64, error) {
	var pid, next int64
	err := tx.QueryRowContext(ctx,
		`SELECT p.id, COALESCE((SELECT MAX(number) FROM `+table+` WHERE project_id = p.id), 0) + 1
		 FROM projects p WHERE p.key = ?`, projectKey,
	).Scan(&pid, &next)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, fmt.Errorf("%w: project %s", ErrNotFound, projectKey)
	}
	return pid, next, err
}

func statusFilterClause(col string, statuses []string, check func(string) error) (string, []any, error) {
	if len(statuses) == 0 {
		return "", nil, nil
	}
	ph := make([]string, len(statuses))
	args := make([]any, len(statuses))
	for i, st := range statuses {
		if err := check(st); err != nil {
			return "", nil, err
		}
		ph[i] = "?"
		args[i] = st
	}
	return ` AND ` + col + ` IN (` + strings.Join(ph, ",") + `)`, args, nil
}

func checkOneOf(kind, val string, valid []string) error {
	if !slices.Contains(valid, val) {
		return fmt.Errorf("%w: unknown %s %q (valid: %s)", ErrInvalid, kind, val, strings.Join(valid, ", "))
	}
	return nil
}
