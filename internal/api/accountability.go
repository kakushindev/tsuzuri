package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/events"
	"tsuzuri/internal/query"
)

// Activity and revisions (PRD SET-9, EDT-5): every item write records an
// activity row in the same transaction, and a revision with the item after
// the write and the changed fields when the collection's accountability is
// "all". Revisions keep only model fields, so credentials (password hashes,
// TOTP secrets) never land in them. Writes that change nothing record
// nothing.

type actorKey struct{}

// actor is who is writing, for activity rows.
type actor struct {
	user, ip, userAgent, origin string
	flowDepth                   int  // writes made by flows, nested this deep
	noFlowEvents                bool // a flow operation with "emit events" off
}

func withActor(r *http.Request, c *Caller) *http.Request {
	origin := r.Header.Get("Origin")
	// Saves the studio makes from AI drafts are flagged (AI-3).
	switch r.Header.Get("X-AI-Assisted") {
	case "translation":
		origin = "ai-translation"
	case "assistant":
		origin = "ai-assistant"
	}
	return r.WithContext(context.WithValue(r.Context(), actorKey{}, actor{user: c.User(), ip: c.IP.String(), userAgent: r.UserAgent(), origin: origin}))
}

type activityHooks struct{ a *App }

func (h activityHooks) Written(ctx context.Context, tx pgx.Tx, collection, action, key string, values map[string]any) error {
	e := h.a.CurrentEngine()
	if e == nil {
		return nil
	}
	c := e.Model.Collections[collection]
	if c == nil {
		return nil
	}
	act, _ := ctx.Value(actorKey{}).(actor)
	// Realtime, flows and caches hear about the write once it commits.
	if collection != "tsuzuri_activity" && collection != "tsuzuri_revisions" {
		if err := events.Publish(ctx, tx, events.Event{Collection: collection, Action: action, Key: key, User: act.user, Origin: act.origin}); err != nil {
			return err
		}
		if !act.noFlowEvents {
			if err := h.a.enqueueActions(ctx, tx, collection, action, key, values, act); err != nil {
				return fmt.Errorf("queue flows: %w", err)
			}
		}
	}
	if c.Accountability == "" {
		return nil
	}
	var activity int64
	if err := tx.QueryRow(ctx, `INSERT INTO public.tsuzuri_activity (action, "user", ip, user_agent, collection, item, origin)
		VALUES ($1, $2, nullif($3, ''), nullif($4, ''), $5, $6, nullif($7, '')) RETURNING id`,
		action, nullable(act.user), act.ip, act.userAgent, collection, key, act.origin).Scan(&activity); err != nil {
		return fmt.Errorf("record activity: %w", err)
	}
	if c.Accountability != "all" || action == "delete" {
		return nil
	}
	var raw []byte
	pk := c.Fields[c.PrimaryKey]
	if err := tx.QueryRow(ctx, fmt.Sprintf("SELECT row_to_json(t) FROM %s t WHERE t.%s = $1::%s", query.Table(c.Name), query.Ident(c.PrimaryKey), query.CastFor(pk)),
		key).Scan(&raw); err != nil {
		return fmt.Errorf("read revision: %w", err)
	}
	var row map[string]any
	_ = json.Unmarshal(raw, &row)
	data := map[string]any{}
	for name, v := range row {
		if f := c.Fields[name]; f != nil && (f.Kind == query.Column || f.Kind == query.ManyToOne) && f.Type != "hash" {
			data[name] = v
		}
	}
	delta := map[string]any{}
	for name := range values {
		if v, ok := data[name]; ok {
			delta[name] = v
		}
	}
	if action == "create" {
		delta = data
	}
	d, _ := json.Marshal(data)
	dl, _ := json.Marshal(delta)
	_, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_revisions (activity, collection, item, data, delta) VALUES ($1, $2, $3, $4, $5)`,
		activity, collection, key, d, dl)
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
