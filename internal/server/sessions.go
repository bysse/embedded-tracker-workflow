package server

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/sessions"
	"github.com/erikbystrom/embedded-tracker-workflow/internal/store"
)

func (s *Server) recordSessionEvent(w http.ResponseWriter, r *http.Request) {
	var ev sessions.Event
	if !decode(w, r, &ev) {
		return
	}
	if err := s.sessions.Record(ev); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.ListProjects(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	byRepo := make(map[string]string, len(ps))
	for _, p := range ps {
		byRepo[strings.ToLower(p.Name)] = p.Key
	}
	all := s.sessions.List(func(repo string) string {
		return byRepo[strings.ToLower(repo)]
	})

	// Clear issue refs that no longer exist or are no longer active.
	for i, ss := range all {
		if ss.Issue == "" {
			continue
		}
		is, err := s.store.GetIssue(r.Context(), ss.Issue)
		switch {
		case errors.Is(err, store.ErrNotFound):
			all[i].Issue = ""
		case err != nil:
			s.fail(w, err)
			return
		case !slices.Contains(store.ActiveStatuses, is.Status):
			all[i].Issue = ""
		}
	}

	key := strings.ToUpper(r.URL.Query().Get("project"))
	out := []sessions.Session{}
	for _, ss := range all {
		if key == "" || ss.Project == key {
			out = append(out, ss)
		}
	}
	writeJSON(w, http.StatusOK, out)
}
