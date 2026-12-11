package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Project groups issues and ADRs under a short upper-case key such as "ET".
type Project struct {
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Glossary    string    `json:"glossary"`
	ADRs        string    `json:"adrs"`
	Notes       string    `json:"notes"`
	Kind        string    `json:"kind"`
	CreatedAt   time.Time `json:"created_at"`
}

// ProjectPatch holds optional updates to a Project; nil fields are left unchanged.
type ProjectPatch struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Glossary    *string `json:"glossary,omitempty"`
	ADRs        *string `json:"adrs,omitempty"`
	Notes       *string `json:"notes,omitempty"`
	Kind        *string `json:"kind,omitempty"`
}

const projectCols = `key, name, description, glossary, adrs, notes, kind, created_at`

// CheckModes returns an ErrInvalid error unless glossary and adrs are each ""
// or one of GlossaryModes and ADRModes respectively.
func CheckModes(glossary, adrs string) error {
	if glossary != "" && !slices.Contains(GlossaryModes, glossary) {
		return fmt.Errorf("%w: unknown glossary mode %q (valid: %s, or empty to unset)",
			ErrInvalid, glossary, strings.Join(GlossaryModes, ", "))
	}
	if adrs != "" && !slices.Contains(ADRModes, adrs) {
		return fmt.Errorf("%w: unknown adrs mode %q (valid: %s, or empty to unset)",
			ErrInvalid, adrs, strings.Join(ADRModes, ", "))
	}
	return nil
}

// CheckKind returns an ErrInvalid error unless kind is one of ProjectKinds.
func CheckKind(kind string) error {
	return checkOneOf("project kind", kind, ProjectKinds)
}

func scanProject(r scanner) (*Project, error) {
	var p Project
	var created string
	if err := r.Scan(&p.Key, &p.Name, &p.Description, &p.Glossary, &p.ADRs, &p.Notes, &p.Kind, &created); err != nil {
		return nil, err
	}
	var err error
	if p.CreatedAt, err = parseTS(created); err != nil {
		return nil, fmt.Errorf("project %s: %w", p.Key, err)
	}
	return &p, nil
}

func getProject(ctx context.Context, db querier, key string) (*Project, error) {
	key = strings.ToUpper(key)
	p, err := scanProject(db.QueryRowContext(ctx,
		`SELECT `+projectCols+` FROM projects WHERE key = ?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: project %s", ErrNotFound, key)
	}
	return p, err
}

// CreateProject adds a project. The key is upper-cased and the name defaults
// to the key; a duplicate key returns ErrConflict.
func (s *Store) CreateProject(ctx context.Context, p Project) (*Project, error) {
	p.Key = strings.ToUpper(strings.TrimSpace(p.Key))
	p.Name = strings.TrimSpace(p.Name)
	if !keyRe.MatchString(p.Key) {
		return nil, fmt.Errorf("%w: project key %q must be 2-10 chars, A-Z/0-9, starting with a letter", ErrInvalid, p.Key)
	}
	if p.Name == "" {
		p.Name = p.Key
	}
	if err := CheckModes(p.Glossary, p.ADRs); err != nil {
		return nil, err
	}
	if p.Kind == "" {
		p.Kind = ProjectKinds[0]
	}
	if err := CheckKind(p.Kind); err != nil {
		return nil, err
	}
	p.CreatedAt = s.now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO projects (key, name, description, glossary, adrs, notes, kind, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Key, p.Name, p.Description, p.Glossary, p.ADRs, p.Notes, p.Kind, ts(p.CreatedAt))
	if err != nil {
		if isUniqueViolation(err) {
			return nil, fmt.Errorf("%w: project %s already exists", ErrConflict, p.Key)
		}
		return nil, err
	}
	return &p, nil
}

// ListProjects returns all projects ordered by key.
func (s *Store) ListProjects(ctx context.Context) ([]*Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectCols+` FROM projects ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []*Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetProject returns the project with the given key (case-insensitive).
func (s *Store) GetProject(ctx context.Context, key string) (*Project, error) {
	return getProject(ctx, s.db, key)
}

// UpdateProject applies patch to a project and returns the updated project.
func (s *Store) UpdateProject(ctx context.Context, key string, patch ProjectPatch) (*Project, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	p, err := getProject(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: name must not be empty", ErrInvalid)
		}
		p.Name = name
	}
	if patch.Description != nil {
		p.Description = *patch.Description
	}
	if patch.Glossary != nil {
		p.Glossary = *patch.Glossary
	}
	if patch.ADRs != nil {
		p.ADRs = *patch.ADRs
	}
	if patch.Notes != nil {
		p.Notes = *patch.Notes
	}
	if err := CheckModes(p.Glossary, p.ADRs); err != nil {
		return nil, err
	}
	if patch.Kind != nil && *patch.Kind != p.Kind {
		if err := CheckKind(*patch.Kind); err != nil {
			return nil, err
		}
		if err := checkProjectKindSwitch(ctx, tx, p.Key, *patch.Kind); err != nil {
			return nil, err
		}
		p.Kind = *patch.Kind
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE projects SET name = ?, description = ?, glossary = ?, adrs = ?, notes = ?, kind = ? WHERE key = ?`,
		p.Name, p.Description, p.Glossary, p.ADRs, p.Notes, p.Kind, p.Key)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, fmt.Errorf("%w: project %s", ErrNotFound, p.Key)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return p, nil
}

func checkProjectKindSwitch(ctx context.Context, tx *sql.Tx, key, targetKind string) error {
	query := `SELECT COUNT(*) FROM issues c JOIN issues e ON e.id = c.epic_id
		JOIN projects p ON p.id = e.project_id WHERE p.key = ?`
	msg := "%w: project %s has epics with %d child(ren)"
	if targetKind == EpicKind {
		query = `SELECT COUNT(*) FROM issues c JOIN projects p ON p.id = c.project_id
			WHERE p.key = ? AND c.epic_id IS NOT NULL`
		msg = "%w: project %s has %d issue(s) pointing at an epic"
	}
	var count int
	if err := tx.QueryRowContext(ctx, query, key).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf(msg, ErrConflict, key, count)
	}
	return nil
}

// DeleteProject removes a project. Unless force is true, deletion is refused
// with ErrConflict if the project still has issues or ADRs.
func (s *Store) DeleteProject(ctx context.Context, key string, force bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	key = strings.ToUpper(key)
	var id, issueCount, adrCount int64
	err = tx.QueryRowContext(ctx,
		`SELECT p.id,
		        (SELECT COUNT(*) FROM issues WHERE project_id = p.id),
		        (SELECT COUNT(*) FROM adrs WHERE project_id = p.id)
		 FROM projects p WHERE p.key = ?`, key,
	).Scan(&id, &issueCount, &adrCount)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: project %s", ErrNotFound, key)
	}
	if err != nil {
		return err
	}
	if issueCount > 0 && !force {
		return fmt.Errorf("%w: project %s still has %d issue(s)", ErrConflict, key, issueCount)
	}
	if adrCount > 0 && !force {
		return fmt.Errorf("%w: project %s still has %d ADR(s)", ErrConflict, key, adrCount)
	}

	for _, stmt := range []string{
		`DELETE FROM issues WHERE project_id = ?`,
		`DELETE FROM adrs WHERE project_id = ?`,
		`DELETE FROM projects WHERE id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
