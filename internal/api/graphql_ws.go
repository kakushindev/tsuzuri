package api

// GraphQL subscriptions (PRD API-3) over WebSocket with the
// graphql-transport-ws protocol, at the same /graphql paths. Each event is
// re-checked against the subscriber's current permissions: the caller is
// resolved again and the item read with their rules, as for /websocket.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/parser"
	"github.com/graphql-go/graphql/language/source"

	"tsuzuri/internal/events"
	"tsuzuri/internal/query"
)

var gqlEventEnum = graphql.NewEnum(graphql.EnumConfig{Name: "EventEnum", Values: graphql.EnumValueConfigMap{
	"create": {Value: "create"}, "update": {Value: "update"}, "delete": {Value: "delete"}}})

func (b *gqlBuilder) subscriptionsFor(names []string) graphql.Fields {
	out := graphql.Fields{}
	for _, n := range names {
		root := rootName(n)
		c := b.e.Model.Collections[n]
		if !gqlName.MatchString(root) || !b.readable(n) || c.Singleton {
			continue
		}
		t := graphql.NewObject(graphql.ObjectConfig{Name: typeName(n) + "_mutated", Fields: graphql.Fields{
			"key": {Type: graphql.NewNonNull(graphql.ID)}, "event": {Type: gqlEventEnum}, "data": {Type: b.object(n)}}})
		out[root+"_mutated"] = &graphql.Field{Type: t, Args: graphql.FieldConfigArgument{"event": {Type: gqlEventEnum}},
			Resolve: gqlResolvers{b: b}.mutated(n)}
	}
	return out
}

// mutated resolves one event for one subscriber. nil means "don't send":
// another event type, or an item the subscriber can't read.
func (r gqlResolvers) mutated(collection string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		ev, ok := p.Source.(events.Event)
		if !ok || ev.Collection != collection {
			return nil, nil
		}
		if want, ok := p.Args["event"].(string); ok && want != "" && want != ev.Action {
			return nil, nil
		}
		out := map[string]any{"key": ev.Key, "event": ev.Action, "data": nil}
		if ev.Action == "delete" {
			return out, nil
		}
		c := r.b.e.Model.Collections[collection]
		s := r.sel(p)
		var fields []string
		deep := map[string]any{}
		for _, fa := range p.Info.FieldASTs {
			s.fields(fa.SelectionSet, func(f *ast.Field) {
				if f.Name.Value == "data" {
					s.collect(c, f.SelectionSet, "", &fields, deep)
				}
			})
		}
		if len(fields) == 0 {
			fields = []string{c.PrimaryKey}
		}
		v := url.Values{"fields": {strings.Join(fields, ",")}}
		if len(deep) > 0 {
			b, _ := json.Marshal(deep)
			v.Set("deep", string(b))
		}
		q, err := query.Parse(v, query.DefaultLimits)
		if err != nil {
			return nil, asGQL(err)
		}
		res, err := r.b.e.One(p.Context, r.b.a.DB, collection, ev.Key, q, r.caller(p).Perms)
		if err != nil {
			return nil, nil // not visible to this subscriber
		}
		var row any
		_ = json.Unmarshal(res.Data, &row)
		out["data"] = row
		return out, nil
	}
}

type gqlSub struct {
	id, operation string
	doc           *ast.Document
	vars          map[string]any
	collections   map[string]bool
}

type gqlSocket struct {
	a      *App
	ws     *websocket.Conn
	ctx    context.Context
	system bool
	cred   credentials
	mu     sync.Mutex
	subs   map[string]*gqlSub
}

func (s *gqlSocket) send(m map[string]any) {
	b, _ := json.Marshal(m)
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	_ = s.ws.Write(ctx, websocket.MessageText, b)
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

func (a *App) graphqlWS(w http.ResponseWriter, r *http.Request, system bool) {
	opts := &websocket.AcceptOptions{Subprotocols: []string{"graphql-transport-ws"}}
	if a.Origin != "" {
		u, _ := url.Parse(a.Origin)
		opts.OriginPatterns = []string{u.Host}
	} else {
		opts.InsecureSkipVerify = true
	}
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
	s := &gqlSocket{a: a, ws: ws, ctx: ctx, system: system, subs: map[string]*gqlSub{},
		cred: credentials{ip: clientIP(r), userAgent: r.UserAgent(), surface: "graphql"}}
	if ck, err := r.Cookie(SessionCookie); err == nil {
		s.cred.session = ck.Value
	}
	if q := r.URL.Query().Get("access_token"); q != "" {
		s.cred.bearer = q
	}
	s.serve(cancel)
	ws.Close(websocket.StatusNormalClosure, "")
}

func (s *gqlSocket) serve(cancel context.CancelFunc) {
	msgs := make(chan map[string]any, 16)
	go func() {
		defer close(msgs)
		for {
			_, raw, err := s.ws.Read(s.ctx)
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(raw, &m) != nil {
				s.ws.Close(4400, "Invalid message")
				return
			}
			msgs <- m
		}
	}()
	evs := make(chan events.Event, 256)
	unsub := s.a.Events.Subscribe(func(e events.Event) {
		select {
		case evs <- e:
		default:
			cancel()
		}
	})
	defer unsub()
	acked := false
	initTimer := time.NewTimer(10 * time.Second)
	defer initTimer.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-initTimer.C:
			if !acked {
				s.ws.Close(4408, "Connection initialisation timeout")
				return
			}
		case m, ok := <-msgs:
			if !ok {
				return
			}
			typ, _ := m["type"].(string)
			id, _ := m["id"].(string)
			switch typ {
			case "connection_init":
				if acked {
					s.ws.Close(4429, "Too many initialisation requests")
					return
				}
				if p, ok := m["payload"].(map[string]any); ok {
					if t, ok := p["access_token"].(string); ok && t != "" {
						s.cred.bearer = t
					} else if h, ok := p["Authorization"].(string); ok {
						s.cred.bearer = strings.TrimPrefix(h, "Bearer ")
					} else if h, ok := p["authorization"].(string); ok {
						s.cred.bearer = strings.TrimPrefix(h, "Bearer ")
					}
				}
				if _, err := s.a.resolve(s.ctx, s.cred); err != nil {
					s.ws.Close(4403, "Forbidden")
					return
				}
				acked = true
				s.send(map[string]any{"type": "connection_ack"})
			case "ping":
				s.send(map[string]any{"type": "pong"})
			case "pong":
			case "subscribe":
				if !acked {
					s.ws.Close(4401, "Unauthorized")
					return
				}
				s.subscribe(id, m["payload"])
			case "complete":
				s.mu.Lock()
				delete(s.subs, id)
				s.mu.Unlock()
			default:
				s.ws.Close(4400, "Unknown message type")
				return
			}
		case ev := <-evs:
			s.deliver(ev)
		}
	}
}

func (s *gqlSocket) schema() (*query.Engine, *Caller, *graphql.Schema, error) {
	c, err := s.a.resolve(s.ctx, s.cred)
	if err != nil {
		return nil, nil, nil, err
	}
	e, err := s.a.Engine(s.ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	sc, err := s.a.gqlSchema(e, c, s.system)
	return e, c, sc, err
}

func (s *gqlSocket) subscribe(id string, payload any) {
	p, _ := payload.(map[string]any)
	q, _ := p["query"].(string)
	vars, _ := p["variables"].(map[string]any)
	op, _ := p["operationName"].(string)
	s.mu.Lock()
	_, dup := s.subs[id]
	s.mu.Unlock()
	if id == "" || dup {
		s.ws.Close(4409, "Subscriber for "+id+" already exists")
		return
	}
	e, caller, sc, err := s.schema()
	if err != nil {
		s.send(map[string]any{"type": "error", "id": id, "payload": []any{map[string]any{"message": toError(err).Message}}})
		return
	}
	doc, err := parser.Parse(parser.ParseParams{Source: source.NewSource(&source.Source{Body: []byte(q), Name: "GraphQL request"})})
	if err != nil {
		s.send(map[string]any{"type": "error", "id": id, "payload": []any{map[string]any{"message": err.Error()}}})
		return
	}
	if vr := graphql.ValidateDocument(sc, doc, nil); !vr.IsValid {
		list := make([]any, 0, len(vr.Errors))
		for _, fe := range vr.Errors {
			list = append(list, map[string]any{"message": fe.Message})
		}
		s.send(map[string]any{"type": "error", "id": id, "payload": list})
		return
	}
	sub := &gqlSub{id: id, operation: op, doc: doc, vars: vars, collections: map[string]bool{}}
	for _, d := range doc.Definitions {
		od, ok := d.(*ast.OperationDefinition)
		if !ok || (op != "" && (od.Name == nil || od.Name.Value != op)) {
			continue
		}
		if od.Operation != ast.OperationTypeSubscription {
			// Queries and mutations over the socket: run once, then complete.
			res := graphql.Execute(graphql.ExecuteParams{Schema: *sc, AST: doc, OperationName: op, Args: vars, Context: context.WithValue(s.ctx, gqlCallerKey{}, caller)})
			s.send(map[string]any{"type": "next", "id": id, "payload": res})
			s.send(map[string]any{"type": "complete", "id": id})
			return
		}
		for _, sel := range od.SelectionSet.Selections {
			if f, ok := sel.(*ast.Field); ok {
				root := strings.TrimSuffix(f.Name.Value, "_mutated")
				for n := range e.Model.Collections {
					if rootName(n) == root {
						sub.collections[n] = true
					}
				}
			}
		}
	}
	s.mu.Lock()
	s.subs[id] = sub
	s.mu.Unlock()
}

func (s *gqlSocket) deliver(ev events.Event) {
	s.mu.Lock()
	var matching []*gqlSub
	for _, sub := range s.subs {
		if sub.collections[ev.Collection] {
			matching = append(matching, sub)
		}
	}
	s.mu.Unlock()
	if len(matching) == 0 {
		return
	}
	// Permissions as of now: a revoked token or permission stops events.
	_, caller, sc, err := s.schema()
	if err != nil {
		s.ws.Close(4403, "Forbidden")
		return
	}
	for _, sub := range matching {
		if vr := graphql.ValidateDocument(sc, sub.doc, nil); !vr.IsValid {
			s.send(map[string]any{"type": "error", "id": sub.id, "payload": []any{map[string]any{"message": "This subscription is no longer permitted."}}})
			s.mu.Lock()
			delete(s.subs, sub.id)
			s.mu.Unlock()
			continue
		}
		res := graphql.Execute(graphql.ExecuteParams{Schema: *sc, AST: sub.doc, OperationName: sub.operation, Args: sub.vars, Root: ev, Context: context.WithValue(s.ctx, gqlCallerKey{}, caller)})
		data, _ := res.Data.(map[string]any)
		send := false
		for _, v := range data {
			if v != nil {
				send = true
			}
		}
		if send || len(res.Errors) > 0 {
			s.send(map[string]any{"type": "next", "id": sub.id, "payload": res})
		}
	}
}
