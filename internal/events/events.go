// Package events carries item changes to realtime subscribers, flows and
// caches (PRD API-4, FLW-2, API-7). Writers publish with pg_notify inside
// their transaction, so an event is delivered only if the write commits,
// and every API instance listening on the database receives it.
package events

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Channel is the PostgreSQL notification channel.
const Channel = "tsuzuri_events"

// Event is one committed change.
type Event struct {
	Collection string `json:"c"`
	Action     string `json:"a"` // create, update, delete
	Key        string `json:"k"`
	User       string `json:"u,omitempty"`
	Origin     string `json:"o,omitempty"` // e.g. "mcp", "flow"
}

// Publish queues the event in tx; it's delivered on commit. Keys longer
// than notification payloads allow are truncated away (never expected:
// keys are UUIDs, integers or short strings).
func Publish(ctx context.Context, tx pgx.Tx, e Event) error {
	b, _ := json.Marshal(e)
	if len(b) > 7900 {
		return nil
	}
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, string(b))
	return err
}

// Bus fans committed events out to in-process subscribers.
type Bus struct {
	mu   sync.RWMutex
	subs map[int]func(Event)
	next int
}

func NewBus() *Bus { return &Bus{subs: map[int]func(Event){}} }

// Subscribe registers fn; the returned function unsubscribes. fn runs on
// the listener goroutine and must not block.
func (b *Bus) Subscribe(fn func(Event)) func() {
	b.mu.Lock()
	id := b.next
	b.next++
	b.subs[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

// Deliver hands an event to every subscriber (also used by tests).
func (b *Bus) Deliver(e Event) {
	b.mu.RLock()
	fns := make([]func(Event), 0, len(b.subs))
	for _, fn := range b.subs {
		fns = append(fns, fn)
	}
	b.mu.RUnlock()
	for _, fn := range fns {
		fn(e)
	}
}

// Listen receives notifications on a dedicated connection until ctx ends,
// reconnecting after errors. The connection is opened outside the pool so
// listening never takes capacity from requests.
func (b *Bus) Listen(ctx context.Context, pool *pgxpool.Pool) {
	for ctx.Err() == nil {
		if err := b.listenOnce(ctx, pool); err != nil && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
}

func (b *Bus) listenOnce(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var e Event
		if json.Unmarshal([]byte(n.Payload), &e) == nil {
			b.Deliver(e)
		}
	}
}
