package api

import (
	"fmt"
	"net/http"
	"sync"
	"time"
)

// hub fans small change notices out to connected browsers.
type hub struct {
	mu     sync.Mutex
	subs   map[chan string]bool
	closed bool
}

func (h *hub) subscribe() chan string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan string, 64)
	if h.closed || len(h.subs) >= 500 {
		return nil
	}
	if h.subs == nil {
		h.subs = map[chan string]bool{}
	}
	h.subs[ch] = true
	return ch
}

func (h *hub) unsubscribe(ch chan string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[ch] {
		delete(h.subs, ch)
		close(ch)
	}
}

// publish never blocks: a slow browser misses notices and catches up on its next refresh.
func (h *hub) publish(kind string, serverID int64) {
	msg := fmt.Sprintf(`{"type":%q,"server_id":%d}`, kind, serverID)
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

// Close ends every event stream so that the HTTP server can shut down.
func (a *API) Close() {
	a.hub.mu.Lock()
	defer a.hub.mu.Unlock()
	a.hub.closed = true
	for ch := range a.hub.subs {
		delete(a.hub.subs, ch)
		close(ch)
	}
}

// events streams notices as server-sent events; EventSource reconnects by itself.
func (a *API) events(w http.ResponseWriter, r *http.Request, _ user) {
	ch := a.hub.subscribe()
	if ch == nil {
		tooBusy(w, http.StatusServiceUnavailable, 30)
		return
	}
	defer a.hub.unsubscribe(ch)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	fmt.Fprint(w, "retry: 3000\n\n")
	rc.Flush()
	c, _ := r.Cookie("session")
	check := time.NewTicker(25 * time.Second)
	defer check.Stop()
	for {
		var err error
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			_, err = fmt.Fprintf(w, "data: %s\n\n", msg)
		case <-check.C:
			// The session may have ended since the stream opened.
			var valid bool
			if a.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM sessions s JOIN users u ON u.id = s.user_id
				WHERE s.token_hash = $1 AND s.expires_at > now() AND NOT u.disabled)`, hashToken(c.Value)).Scan(&valid) != nil || !valid {
				return
			}
			_, err = fmt.Fprint(w, ": ping\n\n")
		}
		if err != nil || rc.Flush() != nil {
			return
		}
	}
}
