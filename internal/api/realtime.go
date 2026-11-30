package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/go-fuego/fuego"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/events"
	"tsuzuri/internal/query"
)

// Realtime (PRD API-4, EDT-9) at /websocket, with the reference message
// shapes: auth, ping/pong, subscribe/unsubscribe, items CRUD, plus
// presence for collaborative editing. Every event is re-checked against
// the subscriber's current permissions (resolved again from their
// credentials), so a revoked permission stops events on the next one.

// RealtimeConfig controls the socket.
type RealtimeConfig struct {
	// Auth: "handshake" (default: a session cookie, or an auth message
	// within AuthTimeout) or "public" (anonymous connections allowed, with
	// the public policy).
	Auth        string
	AuthTimeout time.Duration
	Heartbeat   time.Duration
}

type wsMessage struct {
	Type        string          `json:"type"`
	UID         string          `json:"uid,omitempty"`
	AccessToken string          `json:"access_token,omitempty"`
	Collection  string          `json:"collection,omitempty"`
	Item        string          `json:"item,omitempty"`
	Field       string          `json:"field,omitempty"`
	Action      string          `json:"action,omitempty"`
	Query       map[string]any  `json:"query,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
	ID          json.RawMessage `json:"id,omitempty"`
}

type subscription struct {
	uid, collection, item string
	query                 url.Values
	pk                    string
	// seen holds keys this subscriber was shown: delete events go only to
	// subscribers who could see the item, so hidden rows' keys never leak.
	seen map[string]bool
}

func (s *subscription) remember(data json.RawMessage) {
	var rows []map[string]any
	if json.Unmarshal(data, &rows) != nil {
		var one map[string]any
		if json.Unmarshal(data, &one) == nil {
			rows = []map[string]any{one}
		}
	}
	for _, r := range rows {
		if k, ok := keyText(r[s.pk]); ok {
			s.seen[k] = true
		}
	}
}

type conn struct {
	a      *App
	ws     *websocket.Conn
	ctx    context.Context
	cred   credentials
	mu     sync.Mutex
	caller *Caller
	subs   map[string]*subscription
	events chan events.Event
	writeM sync.Mutex
	// presence: the item this connection is looking at, and its field
	presence *presenceSpot
}

type presenceSpot struct{ collection, item, field string }

func (c *conn) send(v any) {
	b, _ := json.Marshal(v)
	c.writeM.Lock()
	defer c.writeM.Unlock()
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	_ = c.ws.Write(ctx, websocket.MessageText, b)
}

func (c *conn) fail(uid, typ string, err error) {
	e := toError(err)
	c.send(map[string]any{"type": typ, "status": "error", "uid": nonEmpty(uid), "error": map[string]any{"code": e.Code, "message": e.Message}})
}

func nonEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// current resolves the caller again, so permission changes apply now.
func (c *conn) current() (*Caller, error) {
	caller, err := c.a.resolve(c.ctx, c.cred)
	if err == nil {
		c.mu.Lock()
		c.caller = caller
		c.mu.Unlock()
	}
	return caller, err
}

func (a *App) realtimeConfig() RealtimeConfig {
	c := a.Realtime
	if c.Auth == "" {
		c.Auth = "handshake"
	}
	if c.AuthTimeout == 0 {
		c.AuthTimeout = 10 * time.Second
	}
	if c.Heartbeat == 0 {
		c.Heartbeat = 30 * time.Second
	}
	return c
}

func (a *App) realtimeRoutes() {
	handler := func(w http.ResponseWriter, r *http.Request) {
		if a.Events == nil {
			writeError(w, r, &Error{Status: 404, Code: "not_found", Message: "Realtime isn't enabled."})
			return
		}
		// Browsers send cookies with the upgrade; check the origin for them.
		opts := &websocket.AcceptOptions{}
		if a.Origin != "" {
			u, _ := url.Parse(a.Origin)
			opts.OriginPatterns = []string{u.Host}
		} else {
			opts.InsecureSkipVerify = true
		}
		// The server's read/write timeouts must not end a long-lived socket.
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Time{})
		_ = rc.SetWriteDeadline(time.Time{})
		ws, err := websocket.Accept(w, r, opts)
		if err != nil {
			return
		}
		ws.SetReadLimit(1 << 20)
		ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
		defer cancel()
		c := &conn{a: a, ws: ws, ctx: ctx, subs: map[string]*subscription{}, events: make(chan events.Event, 256),
			cred: credentials{ip: clientIP(r), userAgent: r.UserAgent(), surface: "realtime"}}
		if ck, err := r.Cookie(SessionCookie); err == nil {
			c.cred.session = ck.Value
		}
		if q := r.URL.Query().Get("access_token"); q != "" {
			c.cred.bearer = q
		}
		c.serve(cancel)
		a.presenceLeave(c)
		ws.Close(websocket.StatusNormalClosure, "")
	}
	// Outside the /api/v1 base, at the path the reference CMS uses.
	fuego.GetStd(a.server.F, "/websocket", handler, fuego.OptionHide())
}

func (c *conn) serve(cancel context.CancelFunc) {
	cfg := c.a.realtimeConfig()
	authed := false
	if c.cred.session != "" || c.cred.bearer != "" {
		if _, err := c.current(); err == nil && c.caller.Principal != nil {
			authed = true
		}
	}
	if !authed && cfg.Auth == "public" {
		if _, err := c.current(); err == nil {
			authed = true
		}
	}
	if authed {
		c.send(map[string]any{"type": "auth", "status": "ok"})
	}
	unsub := c.a.Events.Subscribe(func(e events.Event) {
		select {
		case c.events <- e:
		default:
			cancel() // too slow to keep up: drop the connection
		}
	})
	defer unsub()
	go c.pump()

	messages := make(chan wsMessage)
	go func() {
		defer cancel()
		for {
			_, b, err := c.ws.Read(c.ctx)
			if err != nil {
				return
			}
			var m wsMessage
			if json.Unmarshal(b, &m) != nil {
				c.send(map[string]any{"type": "error", "error": map[string]any{"code": "invalid_payload", "message": "Messages must be JSON."}})
				continue
			}
			select {
			case messages <- m:
			case <-c.ctx.Done():
				return
			}
		}
	}()
	authDeadline := time.After(cfg.AuthTimeout)
	ping := time.NewTicker(cfg.Heartbeat)
	defer ping.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-authDeadline:
			if !authed {
				c.send(map[string]any{"type": "auth", "status": "error", "error": map[string]any{"code": "auth_timeout", "message": "Authenticate within the time limit."}})
				return
			}
		case <-ping.C:
			c.send(map[string]any{"type": "ping"})
		case m := <-messages:
			if m.Type == "auth" {
				c.cred.bearer = m.AccessToken
				if _, err := c.current(); err != nil || (c.caller.Principal == nil && cfg.Auth != "public") {
					if err == nil {
						err = &Error{Status: 401, Code: "invalid_token", Message: "Invalid credentials."}
					}
					c.fail(m.UID, "auth", err)
					if !authed {
						return
					}
					continue
				}
				authed = true
				c.send(map[string]any{"type": "auth", "status": "ok", "uid": nonEmpty(m.UID)})
				continue
			}
			if m.Type == "ping" {
				c.send(map[string]any{"type": "pong", "uid": nonEmpty(m.UID)})
				continue
			}
			if m.Type == "pong" {
				continue
			}
			if !authed {
				typ := m.Type
				if typ == "subscribe" || typ == "unsubscribe" {
					typ = "subscription"
				}
				c.fail(m.UID, typ, &Error{Status: 401, Code: "unauthorized", Message: "Authenticate first."})
				continue
			}
			c.handle(m)
		}
	}
}

func queryValues(q map[string]any) url.Values {
	v := url.Values{}
	for k, x := range q {
		switch t := x.(type) {
		case string:
			v.Set(k, t)
		case []any:
			parts := make([]string, 0, len(t))
			for _, p := range t {
				if s, ok := p.(string); ok {
					parts = append(parts, s)
				}
			}
			v.Set(k, joinComma(parts))
		default:
			b, _ := json.Marshal(t)
			v.Set(k, string(b))
		}
	}
	return v
}

func joinComma(p []string) string {
	out := ""
	for i, s := range p {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

func (c *conn) handle(m wsMessage) {
	switch m.Type {
	case "subscribe":
		caller, err := c.current()
		if err != nil {
			c.fail(m.UID, "subscription", err)
			return
		}
		e, err := c.a.Engine(c.ctx)
		if err != nil {
			c.fail(m.UID, "subscription", err)
			return
		}
		qv := queryValues(m.Query)
		q, err := query.Parse(qv, query.DefaultLimits)
		if err != nil {
			c.fail(m.UID, "subscription", err)
			return
		}
		var data json.RawMessage
		if m.Item != "" {
			res, err := e.One(c.ctx, c.a.DB, m.Collection, m.Item, q, caller.Perms)
			if err != nil {
				c.fail(m.UID, "subscription", err)
				return
			}
			data = res.Data
		} else {
			res, err := e.List(c.ctx, c.a.DB, m.Collection, q, caller.Perms)
			if err != nil {
				c.fail(m.UID, "subscription", err)
				return
			}
			data = res.Data
		}
		uid := m.UID
		if uid == "" {
			uid = m.Collection
		}
		sub := &subscription{uid: uid, collection: m.Collection, item: m.Item, query: qv, seen: map[string]bool{}}
		if col := e.Model.Collections[m.Collection]; col != nil {
			sub.pk = col.PrimaryKey
			// The key must come back so deletes can be matched.
			if f := qv.Get("fields"); f != "" && !strings.Contains(","+f+",", ","+col.PrimaryKey+",") && !strings.Contains(f, "*") {
				qv.Set("fields", f+","+col.PrimaryKey)
			}
		}
		if m.Item != "" {
			sub.seen[m.Item] = true
		}
		sub.remember(data)
		c.mu.Lock()
		c.subs[uid] = sub
		c.mu.Unlock()
		c.send(map[string]any{"type": "subscription", "event": "init", "data": data, "uid": uid})
	case "unsubscribe":
		c.mu.Lock()
		delete(c.subs, m.UID)
		c.mu.Unlock()
		c.send(map[string]any{"type": "subscription", "event": "unsubscribe", "uid": nonEmpty(m.UID)})
	case "items":
		c.items(m)
	case "presence":
		c.a.presence(c, m)
	default:
		c.send(map[string]any{"type": "error", "uid": nonEmpty(m.UID), "error": map[string]any{"code": "invalid_payload", "message": "Unknown message type."}})
	}
}

// items runs CRUD over the socket with the connection's permissions.
func (c *conn) items(m wsMessage) {
	caller, err := c.current()
	if err != nil {
		c.fail(m.UID, "items", err)
		return
	}
	ctx := context.WithValue(c.ctx, actorKey{}, actor{user: caller.User(), ip: caller.IP.String(), userAgent: c.cred.userAgent, origin: "websocket"})
	e, err := c.a.Engine(ctx)
	if err != nil {
		c.fail(m.UID, "items", err)
		return
	}
	q, err := query.Parse(queryValues(m.Query), query.DefaultLimits)
	if err != nil {
		c.fail(m.UID, "items", err)
		return
	}
	id := ""
	if len(m.ID) > 0 {
		var raw any
		_ = json.Unmarshal(m.ID, &raw)
		id, _ = keyText(raw)
	}
	readBack := func(key string) json.RawMessage {
		res, err := e.One(ctx, c.a.DB, m.Collection, key, q, caller.Perms)
		if err != nil {
			return json.RawMessage("null")
		}
		return res.Data
	}
	switch m.Action {
	case "read":
		if id != "" {
			res, err := e.One(ctx, c.a.DB, m.Collection, id, q, caller.Perms)
			if err != nil {
				c.fail(m.UID, "items", err)
				return
			}
			c.send(map[string]any{"type": "items", "data": res.Data, "uid": nonEmpty(m.UID)})
			return
		}
		res, err := e.List(ctx, c.a.DB, m.Collection, q, caller.Perms)
		if err != nil {
			c.fail(m.UID, "items", err)
			return
		}
		c.send(map[string]any{"type": "items", "data": res.Data, "uid": nonEmpty(m.UID)})
	case "create":
		var payload map[string]any
		if err := decodeNumbers(m.Data, &payload); err != nil {
			c.fail(m.UID, "items", BadRequest("invalid_payload", "data must be an object.", nil))
			return
		}
		payload, err := c.a.runFilters(ctx, caller, m.Collection, "create", nil, payload)
		if err != nil {
			c.fail(m.UID, "items", err)
			return
		}
		var key string
		err = pgx.BeginFunc(ctx, c.a.DB, func(tx pgx.Tx) error {
			var err error
			key, err = c.a.Items.Create(ctx, tx, caller.Writer, caller.User(), m.Collection, payload, nil)
			return err
		})
		if err != nil {
			c.fail(m.UID, "items", err)
			return
		}
		c.send(map[string]any{"type": "items", "data": readBack(key), "uid": nonEmpty(m.UID)})
	case "update":
		var payload map[string]any
		if id == "" || decodeNumbers(m.Data, &payload) != nil {
			c.fail(m.UID, "items", BadRequest("invalid_payload", "update needs an id and a data object.", nil))
			return
		}
		payload, err := c.a.runFilters(ctx, caller, m.Collection, "update", []string{id}, payload)
		if err != nil {
			c.fail(m.UID, "items", err)
			return
		}
		err = pgx.BeginFunc(ctx, c.a.DB, func(tx pgx.Tx) error {
			return c.a.Items.Update(ctx, tx, caller.Writer, caller.User(), m.Collection, id, payload, "", nil)
		})
		if err != nil {
			c.fail(m.UID, "items", err)
			return
		}
		c.send(map[string]any{"type": "items", "data": readBack(id), "uid": nonEmpty(m.UID)})
	case "delete":
		if id == "" {
			c.fail(m.UID, "items", BadRequest("invalid_payload", "delete needs an id.", nil))
			return
		}
		if _, err := c.a.runFilters(ctx, caller, m.Collection, "delete", []string{id}, nil); err != nil {
			c.fail(m.UID, "items", err)
			return
		}
		err := pgx.BeginFunc(ctx, c.a.DB, func(tx pgx.Tx) error {
			return c.a.Items.Delete(ctx, tx, caller.Writer, m.Collection, id, nil)
		})
		if err != nil {
			c.fail(m.UID, "items", err)
			return
		}
		c.send(map[string]any{"type": "items", "data": map[string]any{"id": id}, "uid": nonEmpty(m.UID)})
	default:
		c.fail(m.UID, "items", BadRequest("invalid_payload", "action must be create, read, update or delete.", nil))
	}
}

func keyText(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, t != ""
	case float64:
		b, _ := json.Marshal(t)
		return string(b), true
	}
	return "", false
}

func decodeNumbers(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return errors.New("empty")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
}

// pump turns committed events into subscription messages for this caller.
func (c *conn) pump() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case ev := <-c.events:
			c.mu.Lock()
			var matching []*subscription
			for _, s := range c.subs {
				if s.collection == ev.Collection && (s.item == "" || s.item == ev.Key) {
					matching = append(matching, s)
				}
			}
			c.mu.Unlock()
			if len(matching) == 0 {
				continue
			}
			caller, err := c.current() // permissions as of now
			if err != nil {
				c.send(map[string]any{"type": "auth", "status": "error", "error": map[string]any{"code": "invalid_token", "message": "Your credentials stopped working."}})
				c.ws.Close(websocket.StatusPolicyViolation, "credentials revoked")
				return
			}
			e, err := c.a.Engine(c.ctx)
			if err != nil {
				continue
			}
			for _, s := range matching {
				if ev.Action == "delete" {
					c.mu.Lock()
					seen := s.seen[ev.Key]
					delete(s.seen, ev.Key)
					c.mu.Unlock()
					if seen || readsAll(caller, ev.Collection) {
						c.send(map[string]any{"type": "subscription", "event": "delete", "data": []string{ev.Key}, "uid": s.uid})
					}
					continue
				}
				q, err := query.Parse(s.query, query.DefaultLimits)
				if err != nil {
					continue
				}
				res, err := e.One(c.ctx, c.a.DB, ev.Collection, ev.Key, q, caller.Perms)
				if err != nil {
					continue // not visible to this subscriber
				}
				c.mu.Lock()
				s.seen[ev.Key] = true
				c.mu.Unlock()
				c.send(map[string]any{"type": "subscription", "event": ev.Action, "data": []json.RawMessage{res.Data}, "uid": s.uid})
			}
		}
	}
}

// readsAll reports whether the caller may read every row of a collection;
// such subscribers learn nothing new from any delete event.
func readsAll(caller *Caller, collection string) bool {
	if caller.Perms.Admin() {
		return true
	}
	rules, ok := caller.Perms.ReadRules(collection)
	if !ok {
		return false
	}
	for _, r := range rules {
		if len(r.Filter) == 0 {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- presence

type presenceUser struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Field string `json:"field,omitempty"`
}

type presenceHub struct {
	mu    sync.Mutex
	rooms map[string]map[*conn]*presenceUser // collection\x00item → viewers
}

func (a *App) hub() *presenceHub {
	a.presenceOnce.Do(func() { a.presenceRooms = &presenceHub{rooms: map[string]map[*conn]*presenceUser{}} })
	return a.presenceRooms
}

// presence handles join (looking at an item), focus (a field) and leave.
// Only users who can read the item may join its room.
func (a *App) presence(c *conn, m wsMessage) {
	h := a.hub()
	switch m.Action {
	case "join", "focus":
		caller := c.callerNow()
		if caller == nil || caller.Principal == nil {
			c.fail(m.UID, "presence", &Error{Status: 401, Code: "unauthorized", Message: "Sign in to share presence."})
			return
		}
		var on bool
		if err := a.DB.QueryRow(c.ctx, `SELECT collaborative_editing FROM public.tsuzuri_settings`).Scan(&on); err == nil && !on {
			c.fail(m.UID, "presence", &Error{Status: 403, Code: "forbidden", Message: "Collaborative editing is switched off for this project."})
			return
		}
		if m.Action == "join" || c.presence == nil || c.presence.collection != m.Collection || c.presence.item != m.Item {
			if err := a.canRead(c.ctx, caller, m.Collection, m.Item); err != nil {
				c.fail(m.UID, "presence", err)
				return
			}
		}
		a.presenceLeave(c)
		var name string
		_ = a.DB.QueryRow(c.ctx, `SELECT coalesce(nullif(trim(concat_ws(' ', first_name, last_name)), ''), email, 'Someone') FROM public.tsuzuri_users WHERE id = $1`, caller.User()).Scan(&name)
		key := m.Collection + "\x00" + m.Item
		h.mu.Lock()
		if h.rooms[key] == nil {
			h.rooms[key] = map[*conn]*presenceUser{}
		}
		h.rooms[key][c] = &presenceUser{ID: caller.User(), Name: name, Field: m.Field}
		h.mu.Unlock()
		c.presence = &presenceSpot{m.Collection, m.Item, m.Field}
		a.broadcastPresence(m.Collection, m.Item)
	case "leave":
		a.presenceLeave(c)
	}
}

func (c *conn) callerNow() *Caller {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caller
}

func (a *App) presenceLeave(c *conn) {
	if c.presence == nil {
		return
	}
	spot := *c.presence
	h := a.hub()
	key := spot.collection + "\x00" + spot.item
	h.mu.Lock()
	delete(h.rooms[key], c)
	if len(h.rooms[key]) == 0 {
		delete(h.rooms, key)
	}
	h.mu.Unlock()
	c.presence = nil
	a.broadcastPresence(spot.collection, spot.item)
}

// broadcastPresence tells everyone in a room who is there (each user once,
// with the field they're in).
func (a *App) broadcastPresence(collection, item string) {
	h := a.hub()
	key := collection + "\x00" + item
	h.mu.Lock()
	conns := make([]*conn, 0, len(h.rooms[key]))
	byUser := map[string]presenceUser{}
	for c, u := range h.rooms[key] {
		conns = append(conns, c)
		if prev, ok := byUser[u.ID]; !ok || prev.Field == "" {
			byUser[u.ID] = *u
		}
	}
	h.mu.Unlock()
	users := make([]presenceUser, 0, len(byUser))
	for _, u := range byUser {
		users = append(users, u)
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Name < users[j].Name })
	for _, c := range conns {
		c.send(map[string]any{"type": "presence", "collection": collection, "item": item, "users": users})
	}
}
