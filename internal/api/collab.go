package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-fuego/fuego"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"tsuzuri/internal/access"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/mail"
	"tsuzuri/internal/query"
)

// Revisions, comments, shares, notifications and one-time links (PRD
// EDT-5..7, SET-10, AUTH-1). Everything item-scoped requires read access to
// the item first, and revision data is cut down to the fields the caller
// may read.

// canRead checks the caller may read collection/key.
func (a *App) canRead(ctx context.Context, c *Caller, collection, key string) error {
	e, err := a.Engine(ctx)
	if err != nil {
		return err
	}
	col := e.Model.Collections[collection]
	if col == nil {
		return &Error{Status: 404, Code: "not_found", Message: "item not found"}
	}
	q, _ := query.Parse(url.Values{"fields": {col.PrimaryKey}}, query.DefaultLimits)
	if _, err := e.One(ctx, a.DB, collection, key, q, c.Perms); err != nil {
		return &Error{Status: 404, Code: "not_found", Message: "item not found"}
	}
	return nil
}

// readable lists the fields the caller may read in a collection; nil: all.
func readable(c *Caller, collection string) map[string]bool {
	if c.Perms.Admin() {
		return nil
	}
	rules, _ := c.Perms.ReadRules(collection)
	out := map[string]bool{}
	for _, r := range rules {
		for _, f := range r.Fields {
			if f == "*" {
				return nil
			}
			out[f] = true
		}
	}
	return out
}

func filterFields(raw []byte, allowed map[string]bool) any {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil
	}
	if allowed == nil {
		return m
	}
	for k := range m {
		if !allowed[k] {
			delete(m, k)
		}
	}
	return m
}

var mention = regexp.MustCompile(`@([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

// notify creates a notification and emails the recipient when they want it.
func (a *App) notify(ctx context.Context, db DBTX, recipient, sender, subject, message, collection, item string) error {
	if _, err := db.Exec(ctx, `INSERT INTO public.tsuzuri_notifications (recipient, sender, subject, message, collection, item)
		VALUES ($1, $2, $3, $4, nullif($5, ''), nullif($6, ''))`, recipient, nullable(sender), subject, message, collection, item); err != nil {
		return err
	}
	var email *string
	var wants bool
	if err := db.QueryRow(ctx, `SELECT email, email_notifications FROM public.tsuzuri_users WHERE id = $1`, recipient).Scan(&email, &wants); err == nil && wants && email != nil {
		a.send(mail.Message{To: *email, Subject: subject, Text: message})
	}
	return nil
}

// DBTX is a pool or a transaction.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// send delivers in the background; failures are logged by the sender.
func (a *App) send(m mail.Message) {
	if a.Mail == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = a.Mail.Send(ctx, m)
	}()
}

func (a *App) link(path string, q url.Values) string {
	origin := a.Origin
	if origin == "" {
		origin = "http://localhost:8080"
	}
	return origin + path + "?" + q.Encode()
}

func newLinkToken() (string, []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte("tsuzuri user link\x00" + tok))
	return tok, sum[:]
}

func linkHash(tok string) []byte {
	sum := sha256.Sum256([]byte("tsuzuri user link\x00" + tok))
	return sum[:]
}

func (a *App) collabRoutes() {
	tag := fuego.OptionTags("Collaboration")
	sum := fuego.OptionSummary

	// ---------------------------------------------------------------- revisions
	a.std("GET", "/items/{collection}/{id}/revisions", func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r)
		collection, key := r.PathValue("collection"), r.PathValue("id")
		if err := a.canRead(r.Context(), c, collection, key); err != nil {
			fail(w, r, err)
			return
		}
		rows, err := a.DB.Query(r.Context(), `SELECT r.id, a.action, a.timestamp, a."user"::text,
				nullif(trim(concat_ws(' ', u.first_name, u.last_name)), ''), u.email, r.data, r.delta
			FROM public.tsuzuri_revisions r JOIN public.tsuzuri_activity a ON a.id = r.activity
			LEFT JOIN public.tsuzuri_users u ON u.id = a."user"
			WHERE r.collection = $1 AND r.item = $2 ORDER BY r.id DESC LIMIT 200`, collection, key)
		if err != nil {
			fail(w, r, err)
			return
		}
		allowed := readable(c, collection)
		out := []any{}
		for rows.Next() {
			var id int64
			var action string
			var at time.Time
			var user, name, email *string
			var data, delta []byte
			if err := rows.Scan(&id, &action, &at, &user, &name, &email, &data, &delta); err != nil {
				rows.Close()
				fail(w, r, err)
				return
			}
			who := map[string]any{"id": user, "name": name}
			if name == nil {
				who["name"] = email
			}
			out = append(out, map[string]any{"id": id, "action": action, "timestamp": at.UTC().Format(time.RFC3339Nano),
				"user": who, "data": filterFields(data, allowed), "delta": filterFields(delta, allowed)})
		}
		rows.Close()
		WritePage(w, r, out, Pagination{Limit: 200})
	}, sum("List an item's revisions (fields you can read)"), tag)

	// ---------------------------------------------------------------- comments
	a.std("GET", "/items/{collection}/{id}/comments", func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r)
		collection, key := r.PathValue("collection"), r.PathValue("id")
		if err := a.canRead(r.Context(), c, collection, key); err != nil {
			fail(w, r, err)
			return
		}
		rows, err := a.DB.Query(r.Context(), `SELECT c.id::text, c.comment, c.date_created, c.date_updated, c.user_created::text,
				nullif(trim(concat_ws(' ', u.first_name, u.last_name)), ''), u.email
			FROM public.tsuzuri_comments c LEFT JOIN public.tsuzuri_users u ON u.id = c.user_created
			WHERE c.collection = $1 AND c.item = $2 ORDER BY c.date_created`, collection, key)
		if err != nil {
			fail(w, r, err)
			return
		}
		out := []any{}
		for rows.Next() {
			var id, text string
			var created time.Time
			var updated *time.Time
			var user, name, email *string
			if err := rows.Scan(&id, &text, &created, &updated, &user, &name, &email); err != nil {
				rows.Close()
				fail(w, r, err)
				return
			}
			if name == nil {
				name = email
			}
			out = append(out, map[string]any{"id": id, "comment": text, "date_created": created.UTC().Format(time.RFC3339Nano),
				"date_updated": updated, "user": map[string]any{"id": user, "name": name}, "mine": user != nil && *user == c.User()})
		}
		rows.Close()
		WritePage(w, r, out, Pagination{Limit: len(out)})
	}, sum("List an item's comments"), tag)

	a.std("POST", "/items/{collection}/{id}/comments", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		collection, key := r.PathValue("collection"), r.PathValue("id")
		if err := a.canRead(r.Context(), c, collection, key); err != nil {
			fail(w, r, err)
			return
		}
		var in struct{ Comment string }
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		in.Comment = strings.TrimSpace(in.Comment)
		if in.Comment == "" || len(in.Comment) > 10000 {
			fail(w, r, BadRequest("invalid_payload", "A comment needs 1 to 10,000 characters.", map[string]any{"field": "comment"}))
			return
		}
		// Mentions notify users who can read the item. Resolved before the
		// transaction, so it never waits on a second pool connection.
		var targets []string
		seen := map[string]bool{}
		for _, m := range mention.FindAllStringSubmatch(in.Comment, 20) {
			target := m[1]
			if seen[target] || target == c.User() {
				continue
			}
			seen[target] = true
			acc, err := access.ForUser(r.Context(), a.DB, target, c.IP)
			if err != nil {
				continue
			}
			set, err := access.Load(r.Context(), a.DB, acc)
			if err != nil {
				continue
			}
			if a.canRead(r.Context(), &Caller{Perms: set, Set: set}, collection, key) == nil {
				targets = append(targets, target)
			}
		}
		var who string
		_ = a.DB.QueryRow(r.Context(), `SELECT coalesce(nullif(trim(concat_ws(' ', first_name, last_name)), ''), email, 'Someone') FROM public.tsuzuri_users WHERE id = $1`, c.User()).Scan(&who)
		var id string
		err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
			if err := tx.QueryRow(r.Context(), `INSERT INTO public.tsuzuri_comments (collection, item, comment, user_created) VALUES ($1, $2, $3, $4) RETURNING id::text`,
				collection, key, in.Comment, c.User()).Scan(&id); err != nil {
				return err
			}
			act, _ := r.Context().Value(actorKey{}).(actor)
			if _, err := tx.Exec(r.Context(), `INSERT INTO public.tsuzuri_activity (action, "user", ip, user_agent, collection, item, origin)
				VALUES ('comment', $1, nullif($2, ''), nullif($3, ''), $4, $5, nullif($6, ''))`, c.User(), act.ip, act.userAgent, collection, key, act.origin); err != nil {
				return err
			}
			for _, target := range targets {
				text := fmt.Sprintf("%s mentioned you on %s %s:\n\n%s\n\n%s", who, collection, key, in.Comment, a.link("/admin/content/"+url.PathEscape(collection)+"/"+url.PathEscape(key), url.Values{}))
				if err := a.notify(r.Context(), tx, target, c.User(), fmt.Sprintf("%s mentioned you", who), text, collection, key); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"id": id})
	}, sum("Comment on an item; @<user id> mentions notify"), tag)

	ownComment := func(w http.ResponseWriter, r *http.Request) (*Caller, string, bool) {
		c, ok := requireUser(w, r)
		if !ok {
			return nil, "", false
		}
		var owner *string
		err := a.DB.QueryRow(r.Context(), `SELECT user_created::text FROM public.tsuzuri_comments WHERE id::text = $1`, r.PathValue("id")).Scan(&owner)
		if err != nil || ((owner == nil || *owner != c.User()) && !c.Perms.Admin()) {
			fail(w, r, &Error{Status: 404, Code: "not_found", Message: "comment not found"})
			return nil, "", false
		}
		return c, r.PathValue("id"), true
	}
	a.std("PATCH", "/comments/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, id, ok := ownComment(w, r)
		if !ok {
			return
		}
		var in struct{ Comment string }
		if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Comment) == "" {
			fail(w, r, BadRequest("invalid_payload", "A comment needs text.", map[string]any{"field": "comment"}))
			return
		}
		if _, err := a.DB.Exec(r.Context(), `UPDATE public.tsuzuri_comments SET comment = $2, date_updated = clock_timestamp(), user_updated = $3 WHERE id::text = $1`,
			id, strings.TrimSpace(in.Comment), c.User()); err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"id": id})
	}, sum("Edit your comment"), tag)
	a.std("DELETE", "/comments/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, id, ok := ownComment(w, r)
		if !ok {
			return
		}
		if _, err := a.DB.Exec(r.Context(), `DELETE FROM public.tsuzuri_comments WHERE id::text = $1`, id); err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, nil)
	}, sum("Delete your comment"), tag)

	// ---------------------------------------------------------------- shares
	a.std("POST", "/shares", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		var in struct {
			Name, Collection, Item, Password string
			Role                             *string
			DateStart                        *time.Time `json:"date_start"`
			DateEnd                          *time.Time `json:"date_end"`
			MaxUses                          *int       `json:"max_uses"`
		}
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		if err := a.canRead(r.Context(), c, in.Collection, in.Item); err != nil {
			fail(w, r, err)
			return
		}
		if _, ok := c.Set.Rules(in.Collection, "share"); !ok && !c.Perms.Admin() {
			fail(w, r, Forbidden("You can't share items in this collection."))
			return
		}
		if in.Role != nil && *in.Role != "" && !c.Perms.Admin() {
			fail(w, r, Forbidden("Only administrators can share as another role."))
			return
		}
		if in.MaxUses != nil && *in.MaxUses < 1 {
			fail(w, r, BadRequest("invalid_payload", "max_uses must be at least 1.", map[string]any{"field": "max_uses"}))
			return
		}
		var hash any
		if in.Password != "" {
			h, err := auth.HashPassword(r.Context(), in.Password)
			if err != nil {
				fail(w, r, err)
				return
			}
			hash = h
		}
		var role any
		if in.Role != nil && *in.Role != "" {
			role = *in.Role
		}
		var id string
		err := a.DB.QueryRow(r.Context(), `INSERT INTO public.tsuzuri_shares (name, collection, item, role, password, user_created, date_start, date_end, max_uses)
			VALUES (nullif($1, ''), $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
			in.Name, in.Collection, in.Item, role, hash, c.User(), in.DateStart, in.DateEnd, in.MaxUses).Scan(&id)
		if err != nil {
			fail(w, r, BadRequest("invalid_payload", "The share couldn't be created.", nil))
			return
		}
		WriteOK(w, r, 200, map[string]any{"id": id, "url": a.link("/admin/shared/"+id, url.Values{})})
	}, sum("Share an item through a link"), tag)

	a.std("GET", "/items/{collection}/{id}/shares", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		collection, key := r.PathValue("collection"), r.PathValue("id")
		if err := a.canRead(r.Context(), c, collection, key); err != nil {
			fail(w, r, err)
			return
		}
		rows, err := a.DB.Query(r.Context(), `SELECT id::text, name, password IS NOT NULL, date_start, date_end, times_used, max_uses, user_created::text
			FROM public.tsuzuri_shares WHERE collection = $1 AND item = $2 AND (user_created = $3 OR $4) ORDER BY date_created`,
			collection, key, c.User(), c.Perms.Admin())
		if err != nil {
			fail(w, r, err)
			return
		}
		out := []any{}
		for rows.Next() {
			var id string
			var name, by *string
			var protected bool
			var start, end *time.Time
			var used int
			var max *int
			if err := rows.Scan(&id, &name, &protected, &start, &end, &used, &max, &by); err != nil {
				rows.Close()
				fail(w, r, err)
				return
			}
			out = append(out, map[string]any{"id": id, "name": name, "password": protected, "date_start": start, "date_end": end,
				"times_used": used, "max_uses": max, "url": a.link("/admin/shared/"+id, url.Values{})})
		}
		rows.Close()
		WritePage(w, r, out, Pagination{Limit: len(out)})
	}, sum("List an item's share links"), tag)

	a.std("DELETE", "/shares/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		tag, err := a.DB.Exec(r.Context(), `DELETE FROM public.tsuzuri_shares WHERE id::text = $1 AND (user_created = $2 OR $3)`, r.PathValue("id"), c.User(), c.Perms.Admin())
		if err != nil || tag.RowsAffected() == 0 {
			fail(w, r, &Error{Status: 404, Code: "not_found", Message: "share not found"})
			return
		}
		WriteOK(w, r, 200, nil)
	}, sum("Revoke a share link"), tag)

	type share struct {
		id, collection, item, creator string
		name, role, password          *string
		start, end                    *time.Time
		used                          int
		max                           *int
	}
	loadShare := func(ctx context.Context, id string) (*share, error) {
		s := &share{id: id}
		var creator *string
		err := a.DB.QueryRow(ctx, `SELECT collection, item, user_created::text, name, role::text, password, date_start, date_end, times_used, max_uses
			FROM public.tsuzuri_shares WHERE id::text = $1`, id).Scan(&s.collection, &s.item, &creator, &s.name, &s.role, &s.password, &s.start, &s.end, &s.used, &s.max)
		if err != nil {
			return nil, &Error{Status: 404, Code: "not_found", Message: "This share link doesn't exist."}
		}
		if creator != nil {
			s.creator = *creator
		}
		return s, nil
	}
	valid := func(s *share) string {
		now := time.Now()
		switch {
		case s.start != nil && now.Before(*s.start):
			return "This share link isn't active yet."
		case s.end != nil && now.After(*s.end):
			return "This share link has expired."
		case s.max != nil && s.used >= *s.max:
			return "This share link has been used up."
		}
		return ""
	}

	a.std("GET", "/shares/{id}/info", func(w http.ResponseWriter, r *http.Request) {
		s, err := loadShare(r.Context(), r.PathValue("id"))
		if err != nil {
			fail(w, r, err)
			return
		}
		reason := valid(s)
		WriteOK(w, r, 200, map[string]any{"name": s.name, "collection": s.collection, "password": s.password != nil, "valid": reason == "", "reason": nullable(reason)})
	}, sum("Public: describe a share link"), tag)

	a.std("POST", "/shares/{id}/view", func(w http.ResponseWriter, r *http.Request) {
		s, err := loadShare(r.Context(), r.PathValue("id"))
		if err != nil {
			fail(w, r, err)
			return
		}
		if reason := valid(s); reason != "" {
			fail(w, r, &Error{Status: 410, Code: "share_unavailable", Message: reason})
			return
		}
		var in struct{ Password string }
		_ = readJSON(r, &in)
		if s.password != nil {
			ok, err := auth.VerifyPassword(r.Context(), *s.password, in.Password)
			if err != nil || !ok {
				time.Sleep(250 * time.Millisecond) // slow down guessing
				fail(w, r, &Error{Status: 401, Code: "invalid_credentials", Message: "That password doesn't open this share."})
				return
			}
		}
		// Read as the share's role, or as its creator.
		var acc *access.Accountability
		if s.role != nil {
			acc, err = access.ForRole(r.Context(), a.DB, *s.role, clientIP(r))
		} else {
			acc, err = access.ForUser(r.Context(), a.DB, s.creator, clientIP(r))
		}
		if err != nil {
			fail(w, r, &Error{Status: 410, Code: "share_unavailable", Message: "This share link no longer works."})
			return
		}
		set, err := access.Load(r.Context(), a.DB, acc)
		if err != nil {
			fail(w, r, err)
			return
		}
		e, err := a.Engine(r.Context())
		if err != nil {
			fail(w, r, err)
			return
		}
		q, _ := query.Parse(url.Values{"fields": {"*"}}, query.DefaultLimits)
		res, err := e.One(r.Context(), a.DB, s.collection, s.item, q, set)
		if err != nil {
			fail(w, r, &Error{Status: 410, Code: "share_unavailable", Message: "The shared item is no longer available."})
			return
		}
		tag, err := a.DB.Exec(r.Context(), `UPDATE public.tsuzuri_shares SET times_used = times_used + 1 WHERE id::text = $1 AND (max_uses IS NULL OR times_used < max_uses)`, s.id)
		if err != nil || tag.RowsAffected() == 0 {
			fail(w, r, &Error{Status: 410, Code: "share_unavailable", Message: "This share link has been used up."})
			return
		}
		fields := []map[string]any{}
		if col := e.Model.Collections[s.collection]; col != nil {
			for _, name := range col.Order {
				if f := col.Fields[name]; f.Kind == query.Column || f.Kind == query.ManyToOne {
					fields = append(fields, map[string]any{"field": name, "type": f.Type})
				}
			}
		}
		WriteOK(w, r, 200, map[string]any{"collection": s.collection, "name": s.name, "item": res.Data, "fields": fields})
	}, sum("Public: open a share link (counts one use)"), tag)

	// ---------------------------------------------------------------- password reset and invitations
	a.std("POST", "/auth/password/request", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Email string }
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		email := auth.NormalizeEmail(in.Email)
		var user string
		err := a.DB.QueryRow(r.Context(), `SELECT id::text FROM public.tsuzuri_users WHERE email = $1 AND status = 'active' AND provider = 'default' AND NOT service`, email).Scan(&user)
		if err == nil {
			tok, hash := newLinkToken()
			if _, err := a.DB.Exec(r.Context(), `INSERT INTO public.tsuzuri_user_links (token_hash, kind, "user", expires_at) VALUES ($1, 'password_reset', $2, clock_timestamp() + interval '1 hour')`, hash, user); err == nil {
				a.send(mail.Message{To: email, Subject: "Reset your password", Text: "Someone asked to reset the password for this account. If it was you, open this link within an hour:\n\n" +
					a.link("/admin/reset-password", url.Values{"token": {tok}}) + "\n\nIf it wasn't you, ignore this email."})
			}
		}
		// The same answer whether or not the address exists.
		WriteOK(w, r, 200, nil)
	}, sum("Send a password reset link"), fuego.OptionTags("Auth"))

	setPassword := func(ctx context.Context, tx pgx.Tx, user, password, status string) error {
		if err := a.Auth.CheckPassword(ctx, password); err != nil {
			return err
		}
		hash, err := auth.HashPassword(ctx, password)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE public.tsuzuri_users SET password = $2, failed_logins = 0, status = coalesce(nullif($3, ''), status) WHERE id::text = $1`, user, hash, status); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM public.tsuzuri_sessions WHERE "user"::text = $1`, user)
		return err
	}
	expired := errors.New("expired")
	linkRoute := func(kind, status string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var in struct{ Token, Password string }
			if err := readJSON(r, &in); err != nil {
				fail(w, r, err)
				return
			}
			err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
				var user string
				var ok bool
				err := tx.QueryRow(r.Context(), `DELETE FROM public.tsuzuri_user_links WHERE token_hash = $1 AND kind = $2 RETURNING "user"::text, expires_at > clock_timestamp()`,
					linkHash(in.Token), kind).Scan(&user, &ok)
				if err != nil {
					return &Error{Status: 400, Code: "invalid_token", Message: "This link is invalid or was already used."}
				}
				if !ok {
					return expired
				}
				return setPassword(r.Context(), tx, user, in.Password, status)
			})
			if errors.Is(err, expired) {
				err = &Error{Status: 400, Code: "invalid_token", Message: "This link has expired. Ask for a new one."}
			}
			if err != nil {
				fail(w, r, err)
				return
			}
			WriteOK(w, r, 200, nil)
		}
	}
	a.std("POST", "/auth/password/reset", linkRoute("password_reset", ""), sum("Set a new password from a reset link"), fuego.OptionTags("Auth"))
	a.std("POST", "/users/invite/accept", linkRoute("invite", "active"), sum("Accept an invitation and set a password"), fuego.OptionTags("Users"))

	a.std("POST", "/users/invite", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		if _, ok := c.Set.Rules("tsuzuri_users", "create"); !ok && !c.Perms.Admin() {
			fail(w, r, Forbidden("You can't invite users."))
			return
		}
		var in struct {
			Email string
			Role  *string
		}
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		email := auth.NormalizeEmail(in.Email)
		role := ""
		if in.Role != nil {
			role = *in.Role
		}
		var id string
		err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
			var err error
			id, err = a.Auth.CreateUser(r.Context(), tx, auth.NewUser{Email: email, Role: role, Status: "invited"})
			if err != nil {
				return err
			}
			tok, hash := newLinkToken()
			if _, err := tx.Exec(r.Context(), `INSERT INTO public.tsuzuri_user_links (token_hash, kind, "user", expires_at) VALUES ($1, 'invite', $2, clock_timestamp() + interval '7 days')`, hash, id); err != nil {
				return err
			}
			var project string
			_ = tx.QueryRow(r.Context(), `SELECT project_name FROM public.tsuzuri_settings`).Scan(&project)
			a.send(mail.Message{To: email, Subject: "You're invited to " + project, Text: "You've been invited to " + project + ". Open this link within 7 days to choose your password:\n\n" +
				a.link("/admin/accept-invite", url.Values{"token": {tok}})})
			return nil
		})
		if err != nil {
			fail(w, r, userError(mapError(err)))
			return
		}
		WriteOK(w, r, 200, map[string]any{"id": id})
	}, sum("Invite a user by email"), fuego.OptionTags("Users"))
}
