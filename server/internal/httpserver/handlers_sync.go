package httpserver

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/files"
)

func queryInt(r *http.Request, key string) (int64, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, files.ErrInvalidCursor
	}
	return n, nil
}

// GET /api/v1/sync/snapshot?path=/Photos (or id=...)&page_token=&limit=
func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	user, q := currentUser(r), r.URL.Query()
	var start files.Node
	var err error
	if id := q.Get("id"); id != "" {
		start, err = s.files.Get(r.Context(), user, id)
	} else {
		p := q.Get("path")
		if p == "" {
			p = "/"
		}
		start, err = s.files.Resolve(r.Context(), user, p)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page, err := s.files.Snapshot(r.Context(), user, start, q.Get("page_token"), int(limit))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	resp := map[string]any{"nodes": toNodeDTOs(page.Nodes), "cursor": page.Cursor, "next_page_token": nil}
	if page.NextPageToken != "" {
		resp["next_page_token"] = page.NextPageToken
	}
	writeJSON(w, http.StatusOK, resp)
}

type changeDTO struct {
	ID      string   `json:"id"`
	Deleted bool     `json:"deleted"`
	Node    *nodeDTO `json:"node,omitempty"`
}

// GET /api/v1/sync/changes?cursor=&limit=
func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	cursor, err := queryInt(r, "cursor")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page, err := s.files.Changes(r.Context(), currentUser(r), cursor, int(limit))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]changeDTO, len(page.Changes))
	for i, c := range page.Changes {
		out[i] = changeDTO{ID: c.ID, Deleted: c.Deleted}
		if c.Node != nil {
			d := toNodeDTO(*c.Node)
			out[i].Node = &d
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": out, "cursor": page.Cursor, "has_more": page.HasMore})
}

const sseHeartbeat = 25 * time.Second

// GET /api/v1/sync/events: a Server-Sent Events stream. It sends "ready" with
// the current cursor, then "change" with the new cursor whenever the user's
// files change. Clients then call /sync/changes.
func (s *Server) handleSyncEvents(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	events, cancel := s.files.Events.Subscribe(user)
	defer cancel()
	cursor, err := s.files.CurrentCursor(r.Context(), user)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no") // don't let proxies buffer the stream
	rc := http.NewResponseController(w)
	send := func(format string, args ...any) bool {
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("event: ready\ndata: {\"cursor\":%d}\n\n", cursor) {
		return
	}
	tick := time.NewTicker(sseHeartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case c, ok := <-events:
			if !ok || !send("event: change\ndata: {\"cursor\":%d}\n\n", c) {
				return
			}
		case <-tick.C:
			if !send(": ping\n\n") {
				return
			}
		}
	}
}
