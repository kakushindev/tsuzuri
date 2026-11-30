package api

// Response cache (PRD API-7). Off by default. When on, successful GET
// reads of items, system collections and GraphQL are kept in memory or
// Redis, keyed by the request and the caller's effective access (user,
// policies after IP checks, token limits) and the schema version, so a
// cached answer is only ever served to a caller who would get the same one.
// Every committed write purges the cache (auto-purge), as does any write
// through this instance. Authenticated responses stay "private, no-store";
// anonymous ones can get per-route Cache-Control headers.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"tsuzuri/internal/events"
)

// CacheConfig mirrors the reference CMS's CACHE_* settings.
type CacheConfig struct {
	Enabled      bool
	TTL          time.Duration
	AutoPurge    bool
	Namespace    string
	StatusHeader string // e.g. X-Cache-Status; empty: none
	MaxSize      int    // bytes per entry
	SkipAllowed  bool   // honour Cache-Control: no-store on requests
	MaxEntries   int    // memory store
	Redis        *redis.Client
	// Control maps path prefixes (after /api/v1, e.g. /items/articles) to
	// a Cache-Control value for anonymous successful GETs.
	Control map[string]string
}

type cacheStore interface {
	get(ctx context.Context, key string) ([]byte, bool)
	set(ctx context.Context, key string, value []byte, ttl time.Duration)
	purge(ctx context.Context)
}

// ---------------------------------------------------------------- memory

type memoryEntry struct {
	value   []byte
	expires time.Time
}

type memoryStore struct {
	mu      sync.Mutex
	entries map[string]memoryEntry
	max     int
}

func (m *memoryStore) get(_ context.Context, key string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[key]
	if !ok || time.Now().After(e.expires) {
		delete(m.entries, key)
		return nil, false
	}
	return e.value, true
}

func (m *memoryStore) set(_ context.Context, key string, value []byte, ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) >= m.max {
		now := time.Now()
		for k, e := range m.entries { // drop expired, then anything, to make room
			if now.After(e.expires) {
				delete(m.entries, k)
			}
		}
		for k := range m.entries {
			if len(m.entries) < m.max {
				break
			}
			delete(m.entries, k)
		}
	}
	m.entries[key] = memoryEntry{value, time.Now().Add(ttl)}
}

func (m *memoryStore) purge(context.Context) {
	m.mu.Lock()
	m.entries = map[string]memoryEntry{}
	m.mu.Unlock()
}

// ---------------------------------------------------------------- redis

// redisStore namespaces keys by a generation counter; purging increments
// it, so every instance sharing the Redis sees the purge at once and old
// entries expire on their own.
type redisStore struct {
	c  *redis.Client
	ns string
}

func (s redisStore) gen(ctx context.Context) string {
	g, err := s.c.Get(ctx, s.ns+":gen").Result()
	if err != nil {
		return "0"
	}
	return g
}

func (s redisStore) get(ctx context.Context, key string) ([]byte, bool) {
	b, err := s.c.Get(ctx, s.ns+":"+s.gen(ctx)+":"+key).Bytes()
	return b, err == nil
}

func (s redisStore) set(ctx context.Context, key string, value []byte, ttl time.Duration) {
	_ = s.c.Set(ctx, s.ns+":"+s.gen(ctx)+":"+key, value, ttl).Err()
}

func (s redisStore) purge(ctx context.Context) {
	_ = s.c.Incr(ctx, s.ns+":gen").Err()
}

// ---------------------------------------------------------------- middleware

type responseCache struct {
	cfg   CacheConfig
	store cacheStore
}

func (a *App) cache() *responseCache {
	a.cacheOnce.Do(func() {
		cfg := a.Cache
		if cfg.TTL <= 0 {
			cfg.TTL = 5 * time.Minute
		}
		if cfg.Namespace == "" {
			cfg.Namespace = "tsuzuri-cache"
		}
		if cfg.MaxSize <= 0 {
			cfg.MaxSize = 5 << 20
		}
		if cfg.MaxEntries <= 0 {
			cfg.MaxEntries = 10000
		}
		rc := &responseCache{cfg: cfg}
		if cfg.Redis != nil {
			rc.store = redisStore{c: cfg.Redis, ns: cfg.Namespace}
		} else {
			rc.store = &memoryStore{entries: map[string]memoryEntry{}, max: cfg.MaxEntries}
		}
		a.cacheState = rc
		if cfg.Enabled && cfg.AutoPurge && a.Events != nil {
			// Committed writes on any instance (pg_notify) purge the cache.
			a.Events.Subscribe(func(events.Event) { rc.store.purge(context.Background()) })
		}
	})
	return a.cacheState
}

// PurgeCache empties the response cache (after schema changes, settings,
// or an operator's request).
func (a *App) PurgeCache(ctx context.Context) {
	if a.Cache.Enabled {
		a.cache().store.purge(ctx)
	}
}

func cacheablePath(p string) bool {
	rest, ok := strings.CutPrefix(p, BasePath+"/")
	if !ok {
		return false
	}
	first, _, _ := strings.Cut(rest, "/")
	switch first {
	case "items", "graphql":
		return true
	case "auth", "server", "utils", "flows", "settings", "schema", "openapi.json", "collections", "fields", "relations", "presets":
		return false
	}
	for _, endpoint := range systemReadEndpoints() {
		if first == endpoint {
			return true
		}
	}
	return false
}

var systemReadEndpoints = sync.OnceValue(func() []string {
	return []string{"users", "roles", "policies", "permissions", "access", "files", "folders", "translations", "activity", "revisions", "comments", "shares", "notifications", "operations"}
})

// cacheKey binds an entry to the request and to everything that decides
// the answer: the caller's user, effective policies (after IP checks),
// admin flag and token limits, and the schema version.
func (a *App) cacheKey(r *http.Request, c *Caller) string {
	h := sha256.New()
	q := r.URL.Query()
	keys := make([]string, 0, len(q))
	for k := range q {
		if k != "access_token" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	fmt.Fprintf(h, "%s\n%s\n", r.Method, r.URL.Path)
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%q\n", k, q[k])
	}
	a.mu.Lock()
	fmt.Fprintf(h, "schema=%d\n", a.version)
	a.mu.Unlock()
	if c.Principal != nil {
		p := c.Principal
		fmt.Fprintf(h, "user=%s via=%s\n", p.User, p.Via)
		if p.Via == "personal_token" {
			fmt.Fprintf(h, "token=%s ro=%v cols=%v\n", p.TokenID, p.ReadOnly, p.Collections)
		}
	}
	if c.Set != nil && c.Set.Acc != nil {
		pol := slices.Clone(c.Set.Acc.Policies)
		sort.Strings(pol)
		fmt.Fprintf(h, "admin=%v app=%v policies=%v roles=%v\n", c.Set.Acc.Admin, c.Set.Acc.App, pol, c.Set.Acc.Roles)
	}
	fmt.Fprintf(h, "lang=%s\n", r.Header.Get("Accept-Language"))
	return hex.EncodeToString(h.Sum(nil))
}

type cachedResponse struct {
	Status int               `json:"s"`
	Header map[string]string `json:"h"`
	Body   []byte            `json:"b"`
}

// recorder captures a response for the cache and applies per-route
// Cache-Control for anonymous reads.
type recorder struct {
	http.ResponseWriter
	status  int
	buf     bytes.Buffer
	keep    bool
	max     int
	control string
	wrote   bool
}

func (w *recorder) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.status = status
	if status == http.StatusOK && w.control != "" {
		w.Header().Set("Cache-Control", w.control)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *recorder) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.keep {
		if w.buf.Len()+len(b) > w.max {
			w.keep = false
			w.buf.Reset()
		} else {
			w.buf.Write(b)
		}
	}
	return w.ResponseWriter.Write(b)
}

func (w *recorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *recorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

const requestIDMark = "\x00rid\x00"

// cacheMiddleware wraps the API after the caller is resolved.
func (a *App) cacheMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _ := r.Context().Value(callerKey{}).(*Caller)
		if isWebSocket(r) {
			next.ServeHTTP(w, r) // long-lived; never cached or wrapped
			return
		}
		read := r.Method == http.MethodGet
		// Anonymous reads may get a configured Cache-Control.
		control := ""
		if read && (c == nil || c.Principal == nil) {
			control = a.cacheControlFor(r.URL.Path)
		}
		rc := a.cache()
		enabled := a.Cache.Enabled && read && c != nil && cacheablePath(r.URL.Path) &&
			!(rc.cfg.SkipAllowed && strings.Contains(r.Header.Get("Cache-Control"), "no-store"))
		if !read {
			rec := &recorder{ResponseWriter: w, control: ""}
			next.ServeHTTP(rec, r)
			// A write through this instance purges at once (events cover
			// other instances and writes made outside the API).
			if a.Cache.Enabled && rec.status < 400 && r.Method != http.MethodOptions && r.Method != http.MethodHead &&
				!strings.HasPrefix(r.URL.Path, BasePath+"/auth/") {
				rc.store.purge(r.Context())
			}
			return
		}
		if !enabled {
			next.ServeHTTP(&recorder{ResponseWriter: w, control: control}, r)
			return
		}
		key := a.cacheKey(r, c)
		if raw, ok := rc.store.get(r.Context(), key); ok {
			var cr cachedResponse
			if json.Unmarshal(raw, &cr) == nil {
				id := newRequestID()
				for k, v := range cr.Header {
					w.Header().Set(k, v)
				}
				w.Header().Set("X-Request-ID", id)
				if control != "" {
					w.Header().Set("Cache-Control", control)
				}
				if rc.cfg.StatusHeader != "" {
					w.Header().Set(rc.cfg.StatusHeader, "HIT")
				}
				w.WriteHeader(cr.Status)
				_, _ = w.Write(bytes.Replace(cr.Body, []byte(requestIDMark), []byte(id), 1))
				return
			}
		}
		if rc.cfg.StatusHeader != "" {
			w.Header().Set(rc.cfg.StatusHeader, "MISS")
		}
		rec := &recorder{ResponseWriter: w, keep: true, max: rc.cfg.MaxSize, control: control}
		next.ServeHTTP(rec, r)
		ct := w.Header().Get("Content-Type")
		if rec.status != http.StatusOK || !rec.keep || !strings.HasPrefix(ct, "application/json") || rec.buf.Len() == 0 {
			return
		}
		body := rec.buf.Bytes()
		if id := w.Header().Get("X-Request-ID"); id != "" {
			body = bytes.Replace(body, []byte(id), []byte(requestIDMark), 1)
		}
		cr := cachedResponse{Status: rec.status, Header: map[string]string{"Content-Type": ct, "Cache-Control": w.Header().Get("Cache-Control")}, Body: body}
		raw, _ := json.Marshal(cr)
		rc.store.set(r.Context(), key, raw, rc.cfg.TTL)
	})
}

// cacheControlFor finds the longest configured prefix for a path.
func (a *App) cacheControlFor(path string) string {
	rest := strings.TrimPrefix(path, BasePath)
	best, value := -1, ""
	for prefix, v := range a.Cache.Control {
		if (rest == prefix || strings.HasPrefix(rest, strings.TrimSuffix(prefix, "/")+"/")) && len(prefix) > best {
			best, value = len(prefix), v
		}
	}
	return value
}
