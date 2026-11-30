package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-fuego/fuego"
	"github.com/jackc/pgx/v5"

	"tsuzuri/internal/access"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/events"
	"tsuzuri/internal/flows"
	"tsuzuri/internal/mail"
	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
)

// FlowsConfig tunes the flow engine (PRD FLW-1..4).
type FlowsConfig struct {
	ScriptTimeout       time.Duration
	ScriptMemoryMB      int
	EnvAllow            []string // environment variables flows may read as $env
	RequestAllowPrivate bool     // Request URL may reach private networks
	Workers             int      // concurrent background runs
	Logf                func(format string, args ...any)
}

type flowState struct {
	mu     sync.Mutex
	list   []*flows.Flow
	loaded time.Time
	engine *flows.Engine
	wake   chan struct{}
}

func (a *App) flowsState() *flowState {
	a.flowOnce.Do(func() {
		cfg := a.Flows
		st := &flowState{wake: make(chan struct{}, 1)}
		st.engine = &flows.Engine{Host: flowHost{a}, EnvAllow: cfg.EnvAllow, ScriptTimeout: cfg.ScriptTimeout, ScriptMemory: cfg.ScriptMemoryMB << 20,
			Log: func(flow, message string) { a.flowLogf("flow %s: %s", flow, message) }}
		a.flowSt = st
	})
	return a.flowSt
}

func (a *App) flowLogf(format string, args ...any) {
	if a.Flows.Logf != nil {
		a.Flows.Logf(format, args...)
	}
}

// flowCacheTTL bounds how stale the flow list can be if an invalidation
// is missed; changes normally apply on the next committed event.
const flowCacheTTL = 10 * time.Second

// loadedFlows returns every flow with its operations. db may be the
// current transaction: code inside a write must not take a second pool
// connection.
func (a *App) loadedFlows(ctx context.Context, db DBTX) ([]*flows.Flow, error) {
	st := a.flowsState()
	st.mu.Lock()
	if st.list != nil && time.Since(st.loaded) < flowCacheTTL {
		list := st.list
		st.mu.Unlock()
		return list, nil
	}
	st.mu.Unlock()
	var raw []byte
	err := db.QueryRow(ctx, `SELECT coalesce(json_agg(json_build_object('flow', to_jsonb(f) - 'next_run' - 'next_run_cron',
		'ops', (SELECT coalesce(json_agg(o), '[]') FROM public.tsuzuri_operations o WHERE o.flow = f.id)) ORDER BY f.date_created, f.id), '[]')
		FROM public.tsuzuri_flows f`).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Flow flows.Flow  `json:"flow"`
		Ops  []*flows.Op `json:"ops"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	list := make([]*flows.Flow, 0, len(rows))
	for i := range rows {
		f := rows[i].Flow
		if f.Options == nil {
			f.Options = map[string]any{}
		}
		f.Operations = map[string]*flows.Op{}
		for _, op := range rows[i].Ops {
			if op.Options == nil {
				op.Options = map[string]any{}
			}
			f.Operations[op.ID] = op
		}
		list = append(list, &f)
	}
	st.mu.Lock()
	st.list, st.loaded = list, time.Now()
	st.mu.Unlock()
	return list, nil
}

func (a *App) invalidateFlows() {
	st := a.flowsState()
	st.mu.Lock()
	st.list = nil
	st.mu.Unlock()
}

func (a *App) flowByID(ctx context.Context, id string) *flows.Flow {
	list, err := a.loadedFlows(ctx, a.DB)
	if err != nil {
		return nil
	}
	for _, f := range list {
		if f.ID == id {
			return f
		}
	}
	return nil
}

// eventName is the hook name for a write: items.<action> for collections,
// <endpoint>.<action> for system collections (users.create, files.update…).
func eventName(collection, action string) string {
	if !schema.IsSystem(collection) {
		return "items." + action
	}
	switch collection {
	case "tsuzuri_flows", "tsuzuri_operations", "tsuzuri_flow_runs", "tsuzuri_activity", "tsuzuri_revisions":
		return ""
	}
	if p := schema.SystemEndpoints[collection]; p != "" {
		return p + "." + action
	}
	return ""
}

func stringList(v any) []string {
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if t == "" {
			return nil
		}
		return strings.Split(t, ",")
	}
	return nil
}

// eventFlows lists active event flows of a kind (filter or action) for an
// event on a collection.
func (a *App) eventFlows(ctx context.Context, db DBTX, kind, event, collection string) ([]*flows.Flow, error) {
	if event == "" {
		return nil, nil
	}
	list, err := a.loadedFlows(ctx, db)
	if err != nil {
		return nil, err
	}
	var out []*flows.Flow
	for _, f := range list {
		if f.Status != "active" || f.Trigger != "event" || f.Opt("type") != kind {
			continue
		}
		if !slices.Contains(stringList(f.Options["scope"]), event) {
			continue
		}
		if strings.HasPrefix(event, "items.") && !slices.Contains(stringList(f.Options["collections"]), collection) {
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

// flow context: how deep in nested flows a write is, so loops stop.
type flowDepthKey struct{}

func flowDepth(ctx context.Context) int {
	d, _ := ctx.Value(flowDepthKey{}).(int)
	return d
}

func callerAccountability(c *Caller) *flows.Accountability {
	if c == nil {
		return nil
	}
	acc := &flows.Accountability{User: c.User()}
	if c.IP.IsValid() {
		acc.IP = c.IP.String()
	}
	if c.Set != nil && c.Set.Acc != nil {
		acc.Role, acc.Admin = c.Set.Acc.Role, c.Set.Acc.Admin
	}
	return acc
}

// runFilters runs blocking event flows before a write (FLW-2). A failing
// flow cancels the write with its error; a flow whose "return" option is
// $last replaces the payload with its last result when that's an object.
// Filters run before the write's transaction, so their own reads and
// writes never wait on it.
func (a *App) runFilters(ctx context.Context, c *Caller, collection, action string, keys []string, payload map[string]any) (map[string]any, error) {
	list, err := a.eventFlows(ctx, a.DB, "filter", eventName(collection, action), collection)
	if err != nil || len(list) == 0 {
		return payload, err
	}
	for _, f := range list {
		data := map[string]any{"event": eventName(collection, action), "collection": collection}
		if payload != nil {
			data["payload"] = flows.Normalize(payload)
		} else {
			data["payload"] = stringsAny(keys)
		}
		if len(keys) > 0 {
			data["keys"] = stringsAny(keys)
		}
		res := a.execFlow(ctx, f, flows.Trigger{Data: data, Accountability: callerAccountability(c), Depth: flowDepth(ctx)})
		if res.Failed != nil {
			return nil, flowError(res.Failed)
		}
		if f.Opt("return") == "$last" && payload != nil {
			if m, ok := res.Last.(map[string]any); ok {
				payload = m
			}
		}
	}
	return payload, nil
}

func stringsAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func flowError(err error) error {
	var fe *flows.Error
	if errors.As(err, &fe) {
		status := fe.Status
		if status < 400 || status > 599 {
			status = 400
		}
		return &Error{Status: status, Code: fe.Code, Message: fe.Message}
	}
	var api *Error
	if errors.As(err, &api) {
		return api
	}
	return &Error{Status: 500, Code: "flow_failed", Message: "A flow failed: " + err.Error()}
}

// enqueueActions queues non-blocking event flows for a write, inside its
// transaction, so they run once and only if the write commits.
func (a *App) enqueueActions(ctx context.Context, tx pgx.Tx, collection, action, key string, values map[string]any, act actor) error {
	event := eventName(collection, action)
	list, err := a.eventFlows(ctx, tx, "action", event, collection)
	if err != nil || len(list) == 0 {
		return err
	}
	data := map[string]any{"event": event, "collection": collection}
	switch action {
	case "create":
		data["key"], data["payload"] = key, flows.Normalize(values)
	case "update":
		data["keys"], data["payload"] = []any{key}, flows.Normalize(values)
	default:
		data["keys"], data["payload"] = []any{key}, []any{key}
	}
	t := flows.Trigger{Data: data, Depth: act.flowDepth}
	if act.user != "" || act.ip != "" {
		t.Accountability = &flows.Accountability{User: act.user, IP: act.ip}
	}
	raw, _ := json.Marshal(t)
	for _, f := range list {
		if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_flow_jobs (flow, trigger) VALUES ($1, $2)`, f.ID, raw); err != nil {
			return err
		}
	}
	return nil
}

// execFlow runs a flow and records the run (FLW-4): with accountability
// "all" the trigger and every step, redacted; with "activity" the run
// without data; with none, nothing.
func (a *App) execFlow(ctx context.Context, f *flows.Flow, t flows.Trigger) *flows.Result {
	ctx = context.WithValue(ctx, flowDepthKey{}, t.Depth+1)
	mode := ""
	if f.Accountability != nil {
		mode = *f.Accountability
	}
	var runID int64
	if mode != "" {
		var trigger any
		if mode == "all" {
			trigger = flows.Redact(flows.Normalize(t.Data))
		}
		user := ""
		if t.Accountability != nil {
			user = t.Accountability.User
		}
		raw, _ := json.Marshal(trigger)
		if err := a.DB.QueryRow(ctx, `INSERT INTO public.tsuzuri_flow_runs (flow, status, trigger, "user") VALUES ($1, 'running', $2, nullif($3, '')::uuid) RETURNING id`,
			f.ID, raw, user).Scan(&runID); err != nil {
			a.flowLogf("flow %s: record run: %v", f.ID, err)
		}
	}
	res := a.flowsState().engine.Run(ctx, f, t)
	status, errText := "success", ""
	if res.Failed != nil {
		status, errText = "failed", res.Failed.Error()
		a.flowLogf("flow %s failed: %v", f.ID, res.Failed)
	}
	if runID != 0 {
		steps := []flows.Step{}
		if mode == "all" {
			steps = flows.RedactSteps(res.Steps)
		}
		raw, _ := json.Marshal(steps)
		// The request may be gone (a cancelled filter); the log still lands.
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := a.DB.Exec(wctx, `UPDATE public.tsuzuri_flow_runs SET status = $2, steps = $3, error = nullif($4, ''), finished_at = now() WHERE id = $1`,
			runID, status, raw, errText); err != nil {
			a.flowLogf("flow %s: record run: %v", f.ID, err)
		}
	}
	return res
}

// flowReturn picks what a webhook, manual or operation trigger answers
// with: $last (default), $all or a path into the data chain.
func flowReturn(f *flows.Flow, res *flows.Result) any {
	switch ret := f.Opt("return"); ret {
	case "", "$last":
		return res.Last
	case "$all":
		return res.Data
	default:
		return flows.Get(res.Data, ret)
	}
}

// ---------------------------------------------------------------- runner

// StartFlows runs queued jobs and schedules until ctx ends. Several API
// instances may run it: jobs are claimed with SKIP LOCKED and schedules
// with a compare-and-set on next_run, so each runs once.
func (a *App) StartFlows(ctx context.Context) {
	st := a.flowsState()
	if a.Events != nil {
		off := a.Events.Subscribe(func(e events.Event) {
			if e.Collection == "tsuzuri_flows" || e.Collection == "tsuzuri_operations" {
				a.invalidateFlows()
			}
			select {
			case st.wake <- struct{}{}:
			default:
			}
		})
		go func() { <-ctx.Done(); off() }()
	}
	workers := a.Flows.Workers
	if workers <= 0 {
		workers = 4
	}
	sem := make(chan struct{}, workers)
	go func() {
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		var lastPrune time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-st.wake:
			}
			a.runSchedules(ctx)
			for {
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				job, ok := a.claimJob(ctx)
				if !ok {
					<-sem
					break
				}
				go func() {
					defer func() { <-sem }()
					a.runJob(ctx, job)
				}()
			}
			if time.Since(lastPrune) > time.Hour {
				lastPrune = time.Now()
				a.pruneFlowRuns(ctx)
			}
		}
	}()
}

type flowJob struct {
	id      int64
	flow    string
	trigger flows.Trigger
}

func (a *App) claimJob(ctx context.Context) (flowJob, bool) {
	var j flowJob
	var raw []byte
	err := a.DB.QueryRow(ctx, `UPDATE public.tsuzuri_flow_jobs SET locked_until = now() + interval '15 minutes', attempts = attempts + 1
		WHERE id = (SELECT id FROM public.tsuzuri_flow_jobs WHERE run_after <= now() AND (locked_until IS NULL OR locked_until < now()) AND attempts < 2
			ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id, flow, trigger`).Scan(&j.id, &j.flow, &raw)
	if err != nil {
		return j, false
	}
	_ = json.Unmarshal(raw, &j.trigger)
	return j, true
}

func (a *App) runJob(ctx context.Context, j flowJob) {
	defer func() {
		if r := recover(); r != nil {
			a.flowLogf("flow %s: job panicked: %v", j.flow, r)
		}
		_, _ = a.DB.Exec(context.WithoutCancel(ctx), `DELETE FROM public.tsuzuri_flow_jobs WHERE id = $1`, j.id)
	}()
	f := a.flowByID(ctx, j.flow)
	if f == nil || f.Status != "active" {
		return
	}
	a.execFlow(ctx, f, j.trigger)
}

func (a *App) runSchedules(ctx context.Context) {
	rows, err := a.DB.Query(ctx, `SELECT id, coalesce(options->>'cron', ''), next_run, coalesce(next_run_cron, '')
		FROM public.tsuzuri_flows WHERE status = 'active' AND trigger = 'schedule'`)
	if err != nil {
		return
	}
	type sched struct {
		id, cron, prevCron string
		next               *time.Time
	}
	var list []sched
	for rows.Next() {
		var s sched
		if rows.Scan(&s.id, &s.cron, &s.next, &s.prevCron) == nil {
			list = append(list, s)
		}
	}
	rows.Close()
	now := time.Now()
	for _, s := range list {
		next, err := flows.NextRun(s.cron, now)
		if err != nil {
			continue
		}
		if s.next == nil || s.prevCron != s.cron {
			// New or changed schedule: set the first due time.
			_, _ = a.DB.Exec(ctx, `UPDATE public.tsuzuri_flows SET next_run = $2, next_run_cron = $3 WHERE id = $1`, s.id, next, s.cron)
			continue
		}
		if s.next.After(now) {
			continue
		}
		tag, err := a.DB.Exec(ctx, `UPDATE public.tsuzuri_flows SET next_run = $2 WHERE id = $1 AND next_run = $3`, s.id, next, *s.next)
		if err != nil || tag.RowsAffected() != 1 {
			continue // another instance took this tick
		}
		raw, _ := json.Marshal(flows.Trigger{Data: map[string]any{"path": nil, "timestamp": now.UTC().Format(time.RFC3339)}})
		_, _ = a.DB.Exec(ctx, `INSERT INTO public.tsuzuri_flow_jobs (flow, trigger) VALUES ($1, $2)`, s.id, raw)
		select {
		case a.flowsState().wake <- struct{}{}:
		default:
		}
	}
}

func (a *App) pruneFlowRuns(ctx context.Context) {
	_, _ = a.DB.Exec(ctx, `DELETE FROM public.tsuzuri_flow_runs WHERE started_at < now() - make_interval(days => (SELECT flow_run_retention_days FROM public.tsuzuri_settings LIMIT 1))`)
	_, _ = a.DB.Exec(ctx, `DELETE FROM public.tsuzuri_flow_jobs WHERE attempts >= 2 AND locked_until < now()`)
}

// ---------------------------------------------------------------- host

type flowHost struct{ a *App }

// caller builds the permissions an operation runs with.
func (h flowHost) caller(ctx context.Context, p flows.Perm) (*Caller, error) {
	var acc *access.Accountability
	var err error
	ip := netip.Addr{}
	if p.Trigger != nil && p.Trigger.IP != "" {
		ip, _ = netip.ParseAddr(p.Trigger.IP)
	}
	user := ""
	switch p.Mode {
	case "$full":
		acc = &access.Accountability{Admin: true, App: true}
	case "$public":
		acc, err = access.Public(ctx, h.a.DB, ip)
	case "$trigger", "":
		if p.Trigger == nil || p.Trigger.User == "" {
			acc, err = access.Public(ctx, h.a.DB, ip)
		} else {
			user = p.Trigger.User
			acc, err = access.ForUser(ctx, h.a.DB, user, ip)
		}
	default:
		acc, err = access.ForRole(ctx, h.a.DB, p.Mode, ip)
	}
	if err != nil {
		return nil, &flows.Error{Status: 403, Code: "forbidden", Message: "The operation's permissions couldn't be loaded: " + err.Error()}
	}
	set, err := access.Load(ctx, h.a.DB, acc)
	if err != nil {
		return nil, err
	}
	c := &Caller{Perms: set, Writer: set, Set: set, IP: ip}
	if user != "" {
		c.Principal = &auth.Principal{User: user}
	}
	return c, nil
}

// writeCtx marks writes made by a flow: origin "flow" in activity, one
// level deeper, and whether they start other flows.
func (h flowHost) writeCtx(ctx context.Context, c *Caller, p flows.Perm) context.Context {
	act := actor{user: c.User(), origin: "flow", flowDepth: p.Depth + 1, noFlowEvents: !p.EmitEvents}
	if c.IP.IsValid() {
		act.ip = c.IP.String()
	}
	return context.WithValue(ctx, actorKey{}, act)
}

func (h flowHost) ReadItems(ctx context.Context, p flows.Perm, collection string, keys []string, q map[string]any) (any, error) {
	c, err := h.caller(ctx, p)
	if err != nil {
		return nil, err
	}
	e, err := h.a.Engine(ctx)
	if err != nil {
		return nil, err
	}
	parsed, err := query.Parse(queryValues(q), query.DefaultLimits)
	if err != nil {
		return nil, err
	}
	out := []any{}
	if len(keys) > 0 {
		for _, k := range keys {
			res, err := e.One(ctx, h.a.DB, collection, k, parsed, c.Perms)
			if err != nil {
				return nil, err
			}
			var v any
			_ = json.Unmarshal(res.Data, &v)
			out = append(out, v)
		}
		return out, nil
	}
	res, err := e.List(ctx, h.a.DB, collection, parsed, c.Perms)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(res.Data, &out)
	return out, nil
}

func (h flowHost) CreateItems(ctx context.Context, p flows.Perm, collection string, payloads []map[string]any) ([]string, error) {
	c, err := h.caller(ctx, p)
	if err != nil {
		return nil, err
	}
	ctx = h.writeCtx(ctx, c, p)
	if p.EmitEvents {
		for i := range payloads {
			if payloads[i], err = h.a.runFilters(ctx, c, collection, "create", nil, payloads[i]); err != nil {
				return nil, err
			}
		}
	}
	var keys []string
	err = pgx.BeginFunc(ctx, h.a.DB, func(tx pgx.Tx) error {
		for _, pl := range payloads {
			k, err := h.a.Items.Create(ctx, tx, c.Writer, c.User(), collection, pl, nil)
			if err != nil {
				return err
			}
			keys = append(keys, k)
		}
		return nil
	})
	return keys, err
}

// keysFor resolves the target keys: the given ones, or every row the
// query matches with the operation's permissions.
func (h flowHost) keysFor(ctx context.Context, c *Caller, collection string, keys []string, q map[string]any) ([]string, error) {
	if len(keys) > 0 {
		return keys, nil
	}
	if len(q) == 0 {
		return nil, &flows.Error{Status: 400, Code: "invalid_payload", Message: "Give keys or a query."}
	}
	e, err := h.a.Engine(ctx)
	if err != nil {
		return nil, err
	}
	col := e.Model.Collections[collection]
	if col == nil {
		return nil, &flows.Error{Status: 404, Code: "not_found", Message: "Collection " + collection + " doesn't exist."}
	}
	v := queryValues(q)
	v.Set("fields", col.PrimaryKey)
	if v.Get("limit") == "" {
		v.Set("limit", "-1")
	}
	parsed, err := query.Parse(v, query.DefaultLimits)
	if err != nil {
		return nil, err
	}
	res, err := e.List(ctx, h.a.DB, collection, parsed, c.Perms)
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	_ = json.Unmarshal(res.Data, &rows)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if k, ok := keyText(r[col.PrimaryKey]); ok {
			out = append(out, k)
		}
	}
	return out, nil
}

func (h flowHost) UpdateItems(ctx context.Context, p flows.Perm, collection string, keys []string, q map[string]any, payload map[string]any) ([]string, error) {
	c, err := h.caller(ctx, p)
	if err != nil {
		return nil, err
	}
	ctx = h.writeCtx(ctx, c, p)
	if keys, err = h.keysFor(ctx, c, collection, keys, q); err != nil {
		return nil, err
	}
	if p.EmitEvents {
		if payload, err = h.a.runFilters(ctx, c, collection, "update", keys, payload); err != nil {
			return nil, err
		}
	}
	err = pgx.BeginFunc(ctx, h.a.DB, func(tx pgx.Tx) error {
		for _, k := range keys {
			if err := h.a.Items.Update(ctx, tx, c.Writer, c.User(), collection, k, payload, "", nil); err != nil {
				return err
			}
		}
		return nil
	})
	return keys, err
}

func (h flowHost) DeleteItems(ctx context.Context, p flows.Perm, collection string, keys []string, q map[string]any) ([]string, error) {
	c, err := h.caller(ctx, p)
	if err != nil {
		return nil, err
	}
	ctx = h.writeCtx(ctx, c, p)
	if keys, err = h.keysFor(ctx, c, collection, keys, q); err != nil {
		return nil, err
	}
	if p.EmitEvents {
		if _, err = h.a.runFilters(ctx, c, collection, "delete", keys, nil); err != nil {
			return nil, err
		}
	}
	err = pgx.BeginFunc(ctx, h.a.DB, func(tx pgx.Tx) error {
		for _, k := range keys {
			if err := h.a.Items.Delete(ctx, tx, c.Writer, collection, k, nil); err != nil {
				return err
			}
		}
		return nil
	})
	return keys, err
}

func (h flowHost) SendMail(ctx context.Context, to, subject, text, html string) error {
	if h.a.Mail == nil {
		return &flows.Error{Status: 503, Code: "mail_unavailable", Message: "Email isn't configured."}
	}
	return h.a.Mail.Send(ctx, mail.Message{To: to, Subject: subject, Text: text, HTML: html})
}

func (h flowHost) Notify(ctx context.Context, sender string, recipients []string, subject, message, collection, item string) error {
	if len(recipients) == 0 || subject == "" {
		return &flows.Error{Status: 400, Code: "invalid_payload", Message: "Send Notification needs recipients and a subject."}
	}
	for _, r := range recipients {
		if err := h.a.notify(ctx, h.a.DB, r, sender, subject, message, collection, item); err != nil {
			return &flows.Error{Status: 400, Code: "invalid_payload", Message: fmt.Sprintf("Couldn't notify %s.", r)}
		}
	}
	return nil
}

func (h flowHost) RunFlow(ctx context.Context, id string, t flows.Trigger) (any, error) {
	f := h.a.flowByID(ctx, id)
	if f == nil || f.Status != "active" || f.Trigger != "operation" {
		return nil, &flows.Error{Status: 404, Code: "not_found", Message: "The flow to trigger doesn't exist, isn't active or doesn't start from another flow."}
	}
	res := h.a.execFlow(ctx, f, t)
	if res.Failed != nil {
		return nil, res.Failed
	}
	return flowReturn(f, res), nil
}

func (h flowHost) HTTP() *http.Client {
	return h.a.outboundClient(h.a.Flows.RequestAllowPrivate)
}

// ---------------------------------------------------------------- routes

// flowRoutes: webhook and manual triggers (FLW-2).
func (a *App) flowRoutes() {
	path := BasePath + "/flows/trigger/{id}"
	h := func(w http.ResponseWriter, r *http.Request) { a.triggerFlow(w, r) }
	fuego.GetStd(a.server.F, path, h, fuego.OptionHide())
	fuego.PostStd(a.server.F, path, h, fuego.OptionHide())
}

func (a *App) triggerFlow(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Context().Value(callerKey{}).(*Caller) // webhooks may be anonymous
	if c != nil && c.Principal != nil && c.Principal.Via == "session" && !a.sameOrigin(r) {
		// A cross-site request riding on the studio cookie: never act as
		// that user (CSRF). Webhooks run anonymously; manual runs refuse.
		c = nil
	}
	f := a.flowByID(r.Context(), r.PathValue("id"))
	notFound := &Error{Status: 404, Code: "not_found", Message: "This flow doesn't exist or can't be triggered this way."}
	if f == nil || f.Status != "active" || (f.Trigger != "webhook" && f.Trigger != "manual") {
		fail(w, r, notFound)
		return
	}
	var body any
	if r.Method == http.MethodPost && r.ContentLength != 0 {
		if err := readJSON(r, &body); err != nil {
			fail(w, r, err)
			return
		}
	}
	headers := map[string]any{}
	for k := range r.Header {
		switch strings.ToLower(k) {
		case "authorization", "cookie", "x-csrf-token":
			continue
		}
		headers[strings.ToLower(k)] = r.Header.Get(k)
	}
	queryArgs := map[string]any{}
	for k := range r.URL.Query() {
		if k != "access_token" {
			queryArgs[k] = r.URL.Query().Get(k)
		}
	}
	data := map[string]any{"path": "/flows/trigger/" + f.ID, "method": r.Method, "query": queryArgs, "headers": headers, "body": flows.Normalize(body)}
	switch f.Trigger {
	case "webhook":
		method := strings.ToUpper(f.Opt("method"))
		if method == "" {
			method = http.MethodGet
		}
		if r.Method != method {
			fail(w, r, notFound)
			return
		}
	case "manual":
		if r.Method != http.MethodPost || c == nil || c.Principal == nil || c.Set == nil || !c.Set.App() {
			fail(w, r, &Error{Status: 403, Code: "forbidden", Message: "Sign in to the studio to run this flow."})
			return
		}
		b, _ := body.(map[string]any)
		collection, _ := b["collection"].(string)
		if !slices.Contains(stringList(f.Options["collections"]), collection) {
			fail(w, r, BadRequest("invalid_payload", "This flow doesn't run on that collection.", nil))
			return
		}
		if _, ok := c.Perms.ReadRules(collection); !ok && !c.Perms.Admin() {
			fail(w, r, &Error{Status: 403, Code: "forbidden", Message: "You can't read that collection."})
			return
		}
	}
	t := flows.Trigger{Data: data, Accountability: callerAccountability(c)}
	if async, _ := f.Options["async"].(bool); async {
		raw, _ := json.Marshal(t)
		if _, err := a.DB.Exec(r.Context(), `INSERT INTO public.tsuzuri_flow_jobs (flow, trigger) VALUES ($1, $2)`, f.ID, raw); err != nil {
			fail(w, r, err)
			return
		}
		select {
		case a.flowsState().wake <- struct{}{}:
		default:
		}
		WriteOK(w, r, http.StatusOK, nil)
		return
	}
	res := a.execFlow(r.Context(), f, t)
	if res.Failed != nil {
		fail(w, r, flowError(res.Failed))
		return
	}
	WriteOK(w, r, http.StatusOK, flowReturn(f, res))
}
