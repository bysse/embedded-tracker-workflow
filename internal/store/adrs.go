package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ADR is an architecture decision record in a project, referred to as KEY-ADR-N.
type ADR struct {
	Ref       string    `json:"ref"`
	Project   string    `json:"project"`
	Number    int64     `json:"number"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ADRPatch holds optional updates to an ADR; nil fields are left unchanged.
type ADRPatch struct {
	Title  *string `json:"title,omitempty"`
	Body   *string `json:"body,omitempty"`
	Status *string `json:"status,omitempty"`
}

// ADRFilter narrows ListADRs; zero fields match all ADRs.
type ADRFilter struct {
	Statuses []string
	Query    string
}

const adrCols = `a.id, p.key, a.number, a.title, a.body, a.status, a.created_at, a.updated_at`

func adrRef(key string, n int64) string {
	return fmt.Sprintf("%s-ADR-%d", key, n)
}

func checkADRStatus(st string) error {
	return checkOneOf("ADR status", st, ADRStatuses)
}

func scanADR(r scanner) (*ADR, int64, error) {
	var a ADR
	var id int64
	var created, updated string
	if err := r.Scan(&id, &a.Project, &a.Number, &a.Title, &a.Body, &a.Status, &created, &updated); err != nil {
		return nil, 0, err
	}
	a.Ref = adrRef(a.Project, a.Number)
	var err error
	if a.CreatedAt, err = parseTS(created); err != nil {
		return nil, 0, fmt.Errorf("ADR %s: %w", a.Ref, err)
	}
	if a.UpdatedAt, err = parseTS(updated); err != nil {
		return nil, 0, fmt.Errorf("ADR %s: %w", a.Ref, err)
	}
	return &a, id, nil
}

func (s *Store) getADR(ctx context.Context, db querier, ref string) (*ADR, int64, error) {
	key, n, err := parseADRRef(ref)
	if err != nil {
		return nil, 0, err
	}
	a, id, err := scanADR(db.QueryRowContext(ctx,
		`SELECT `+adrCols+` FROM adrs a JOIN projects p ON p.id = a.project_id
		 WHERE p.key = ? AND a.number = ?`, key, n))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, fmt.Errorf("%w: ADR %s", ErrNotFound, adrRef(key, n))
	}
	return a, id, err
}

// CreateADR adds an ADR to projectKey, numbered after the project's last ADR.
// An empty status defaults to the first entry in ADRStatuses.
func (s *Store) CreateADR(ctx context.Context, projectKey, title, body, status string) (*ADR, error) {
	title, err := normTitle(title)
	if err != nil {
		return nil, err
	}
	if status == "" {
		status = ADRStatuses[0]
	}
	if err := checkADRStatus(status); err != nil {
		return nil, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	projectKey = strings.ToUpper(projectKey)
	pid, next, err := nextNumber(ctx, tx, adrsTable, projectKey)
	if err != nil {
		return nil, err
	}
	now := s.now()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO adrs (project_id, number, title, body, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		pid, next, title, body, status, ts(now), ts(now))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &ADR{
		Ref:       adrRef(projectKey, next),
		Project:   projectKey,
		Number:    next,
		Title:     title,
		Body:      body,
		Status:    status,
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

// ListADRs lists a project's ADRs ordered by number.
func (s *Store) ListADRs(ctx context.Context, projectKey string, f ADRFilter) ([]*ADR, error) {
	if _, err := s.GetProject(ctx, projectKey); err != nil {
		return nil, err
	}
	query := `SELECT ` + adrCols + ` FROM adrs a JOIN projects p ON p.id = a.project_id WHERE p.key = ?`
	args := []any{strings.ToUpper(projectKey)}

	if clause, statusArgs, err := statusFilterClause("a.status", f.Statuses, checkADRStatus); err != nil {
		return nil, err
	} else if clause != "" {
		query += clause
		args = append(args, statusArgs...)
	}
	if f.Query != "" {
		query += ` AND (a.title LIKE ? ESCAPE '\' OR a.body LIKE ? ESCAPE '\')`
		like := likePattern(f.Query)
		args = append(args, like, like)
	}

	rows, err := s.db.QueryContext(ctx, query+` ORDER BY a.number`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []*ADR{}
	for rows.Next() {
		a, _, err := scanADR(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetADR returns the ADR with the given ref, such as "ET-ADR-3".
func (s *Store) GetADR(ctx context.Context, ref string) (*ADR, error) {
	a, _, err := s.getADR(ctx, s.db, ref)
	return a, err
}

// UpdateADR applies patch to an ADR, bumps updated_at, and returns the result.
func (s *Store) UpdateADR(ctx context.Context, ref string, patch ADRPatch) (*ADR, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	a, id, err := s.getADR(ctx, tx, ref)
	if err != nil {
		return nil, err
	}
	if patch.Title != nil {
		if a.Title, err = normTitle(*patch.Title); err != nil {
			return nil, err
		}
	}
	if patch.Body != nil {
		a.Body = *patch.Body
	}
	if patch.Status != nil {
		if err := checkADRStatus(*patch.Status); err != nil {
			return nil, err
		}
		a.Status = *patch.Status
	}
	a.UpdatedAt = s.now()
	if _, err := tx.ExecContext(ctx,
		`UPDATE adrs SET title = ?, body = ?, status = ?, updated_at = ? WHERE id = ?`,
		a.Title, a.Body, a.Status, ts(a.UpdatedAt), id,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return a, nil
}
