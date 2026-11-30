package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/go-fuego/fuego"
	"go.uber.org/zap/zapcore"
)

// LogRing keeps recent log entries and fans them out to live viewers
// (PRD SET-11). It's a zapcore.Core, so it sees the runtime's request logs,
// which carry route templates and status codes only: no paths, query
// strings, tokens or bodies.
type LogRing struct {
	mu      sync.Mutex
	entries []map[string]any
	max     int
	subs    map[chan map[string]any]bool
	fields  []zapcore.Field
	level   zapcore.Level
}

func NewLogRing(max int) *LogRing {
	return &LogRing{max: max, subs: map[chan map[string]any]bool{}, level: zapcore.InfoLevel}
}

func (l *LogRing) Enabled(lv zapcore.Level) bool { return lv >= l.level }

func (l *LogRing) With(fields []zapcore.Field) zapcore.Core {
	return &ringCore{l, append(append([]zapcore.Field{}, l.fields...), fields...)}
}

func (l *LogRing) Check(e zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	return (&ringCore{l, nil}).Check(e, ce)
}

func (l *LogRing) Write(e zapcore.Entry, fields []zapcore.Field) error {
	return (&ringCore{l, nil}).Write(e, fields)
}

func (l *LogRing) Sync() error { return nil }

type ringCore struct {
	ring   *LogRing
	fields []zapcore.Field
}

func (c *ringCore) Enabled(lv zapcore.Level) bool { return c.ring.Enabled(lv) }
func (c *ringCore) With(f []zapcore.Field) zapcore.Core {
	return &ringCore{c.ring, append(append([]zapcore.Field{}, c.fields...), f...)}
}
func (c *ringCore) Check(e zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(e.Level) {
		return ce.AddCore(e, c)
	}
	return ce
}
func (c *ringCore) Sync() error { return nil }
func (c *ringCore) Write(e zapcore.Entry, fields []zapcore.Field) error {
	enc := zapcore.NewMapObjectEncoder()
	for _, f := range append(append([]zapcore.Field{}, c.fields...), fields...) {
		f.AddTo(enc)
	}
	entry := map[string]any{"time": e.Time.UTC().Format(time.RFC3339Nano), "level": e.Level.String(), "message": e.Message}
	for k, v := range enc.Fields {
		entry[k] = v
	}
	r := c.ring
	r.mu.Lock()
	r.entries = append(r.entries, entry)
	if len(r.entries) > r.max {
		r.entries = r.entries[len(r.entries)-r.max:]
	}
	for ch := range r.subs {
		select {
		case ch <- entry:
		default: // a slow viewer drops lines rather than blocking requests
		}
	}
	r.mu.Unlock()
	return nil
}

func (l *LogRing) subscribe() (chan map[string]any, []map[string]any) {
	ch := make(chan map[string]any, 64)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.subs[ch] = true
	return ch, append([]map[string]any(nil), l.entries...)
}

func (l *LogRing) unsubscribe(ch chan map[string]any) {
	l.mu.Lock()
	delete(l.subs, ch)
	l.mu.Unlock()
}

// logRoutes: GET /server/logs streams recent and live entries to admins as
// server-sent events.
func (a *App) logRoutes() {
	a.std("GET", "/server/logs", func(w http.ResponseWriter, r *http.Request) {
		if !a.requireAdmin(w, r) {
			return
		}
		if a.Logs == nil {
			fail(w, r, &Error{Status: 404, Code: "not_found", Message: "The log stream isn't enabled."})
			return
		}
		flusher := http.NewResponseController(w)
		ch, backlog := a.Logs.subscribe()
		defer a.Logs.unsubscribe(ch)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		write := func(e map[string]any) {
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		for _, e := range backlog {
			write(e)
		}
		_ = flusher.Flush()
		ping := time.NewTicker(20 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case e := <-ch:
				write(e)
				_ = flusher.Flush()
			case <-ping.C:
				fmt.Fprint(w, ": ping\n\n")
				_ = flusher.Flush()
			}
		}
	}, fuego.OptionSummary("Stream recent server logs (admin)"), fuego.OptionTags("Server"))
}
