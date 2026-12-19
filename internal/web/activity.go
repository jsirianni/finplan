package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"finplan/internal/storage"
)

type activityItem struct {
	storage.KeyEvent
	Route *string
}

func activityCursor(r *http.Request) (string, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	cursor := q.Get("cursor")
	if err != nil || (r.URL.RawQuery != "" && (len(q) != 1 || len(q["cursor"]) != 1 || cursor == "")) {
		return "", storage.ErrInvalid
	}
	return cursor, nil
}

func activityPage(owner *storage.Store) http.HandlerFunc {
	return endpoint(func(r *http.Request) (any, error) {
		cursor, err := activityCursor(r)
		if err != nil {
			return nil, err
		}
		events, next, err := owner.APIKeyActivityPage(r.Context(), cursor)
		if err != nil {
			return nil, err
		}
		items := make([]activityItem, len(events))
		for i, event := range events {
			items[i].KeyEvent = event
			if event.OperationID != nil {
				for pattern, policy := range bearerPolicy {
					if policy.op == *event.OperationID {
						items[i].Route = &pattern
						break
					}
				}
			}
		}
		return struct {
			Items      []activityItem
			NextCursor *string
		}{items, next}, nil
	})
}

// Capture only the first final status and the registered operation.
// No headers, targets, request data or response bytes are retained.
type activityWriter struct {
	http.ResponseWriter
	op               storage.Operation
	status           int
	matched, settled bool
	problem          error
}

func (w *activityWriter) WriteHeader(code int) {
	if w.status == 0 && code >= 200 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *activityWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.ResponseWriter.Write(p)
}

// Observe storage completion before a canceled context or failed delivery
// can obscure a committed mutation.
func (w *activityWriter) result(err error) {
	switch {
	case errors.Is(err, storage.ErrCommitUnknown), errors.Is(err, storage.ErrActivityUnavailable), errors.Is(err, storage.ErrActivityInvariant):
		w.problem = err
		w.settled = true
	case err == nil && w.op.Mutation():
		w.settled = true
	}
}

type notice struct {
	next       time.Time
	suppressed int
}

type activityMaintenance struct {
	sweep                                    sync.Mutex
	next                                     time.Time
	mu                                       sync.Mutex
	unavailable, cleanup, unknown, invariant notice
	report                                   func(string, ...any)
}

func (m *activityMaintenance) warn(n *notice, category string) {
	m.mu.Lock()
	now := time.Now()
	if now.Before(n.next) {
		n.suppressed++
		m.mu.Unlock()
		return
	}
	count := n.suppressed
	*n = notice{next: now.Add(time.Minute)}
	m.mu.Unlock()
	report := m.report
	if report == nil {
		report = slog.Warn
	}
	report(category, "suppressed", count)
}

func (m *activityMaintenance) failure(err error) {
	switch {
	case errors.Is(err, storage.ErrCommitUnknown):
		m.warn(&m.unknown, "commit_unknown")
	case errors.Is(err, storage.ErrActivityInvariant):
		m.warn(&m.invariant, "activity_invariant")
	case err != nil:
		m.warn(&m.unavailable, "activity_unavailable")
	}
}

// Run only after the dispatcher's projection slot and SQL resources have
// been released. Cleanup shares the recording budget and never queues.
func (h *hosted) dispatch(w http.ResponseWriter, r *http.Request, next http.Handler, key *storage.Store, start time.Time) {
	response := &activityWriter{ResponseWriter: w}
	next.ServeHTTP(response, r)
	m := &h.maintenance
	m.failure(response.problem)
	deadline := start.Add(29500 * time.Millisecond)
	if d := time.Now().Add(500 * time.Millisecond); d.Before(deadline) {
		deadline = d
	}
	if d, ok := r.Context().Deadline(); ok && r.Context().Err() == nil && d.Before(deadline) {
		deadline = d
	}
	// Record completed operations even if the client disconnected.
	ctx, cancel := context.WithDeadline(context.WithoutCancel(r.Context()), deadline)
	defer cancel()
	if key != nil && response.matched && !response.settled {
		m.failure(key.RecordAPIKeyUse(ctx, response.op, response.status))
	}
	h.sweepActivity(ctx)
}

func (h *hosted) sweepActivity(ctx context.Context) {
	m := &h.maintenance
	if !m.sweep.TryLock() {
		return
	}
	defer m.sweep.Unlock()
	if time.Now().Before(m.next) {
		return
	}
	m.next = time.Now().Add(time.Minute)
	if ctx.Err() != nil || h.store.CleanupAPIKeys(ctx) != nil {
		m.warn(&m.cleanup, "cleanup_failed")
	}
}
