//go:build integration

package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tsuzuri/internal/api"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/testpg"
	"tsuzuri/test/parity/paritykit"
)

type bearerRT struct{ tok string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func mcpSession(t *testing.T, base, tok string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	s, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: base + "/api/v1/mcp",
		HTTPClient: &http.Client{Transport: bearerRT{tok}}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := ""
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	return text, res.IsError
}

func toolNames(t *testing.T, s *mcp.ClientSession) []string {
	t.Helper()
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tool := range res.Tools {
		out = append(out, tool.Name)
	}
	return out
}

func rawStatus(t *testing.T, method, u, tok string) (int, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, u, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode, res.Header
}

// TestMCP covers MCP-1..5: authentication and the mcp scope, the tools
// with their switches, writes with origin mcp, resources, prompts, the
// audit log, rate limits and OAuth for clients.
func TestMCP(t *testing.T) {
	ctx := context.Background()
	pool := testpg.DB(t)
	srv, svc := server(t, pool, func(a *api.App) { a.MCP = api.MCPConfig{RatePerMinute: 30} })
	adminID, _ := svc.Bootstrap(ctx, "admin@example.com", "correct horse battery staple")
	_, tok, _ := svc.CreateToken(ctx, adminID, auth.TokenRequest{Name: "admin", Surfaces: allSurfaces})
	c := client{t, srv.URL, tok}
	c.ok("POST", "/collections", map[string]any{"collection": "notes", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "title", "type": "string"},
	}})
	c.ok("POST", "/items/notes", map[string]any{"title": "First"})
	_, mcpTok, _ := svc.CreateToken(ctx, adminID, auth.TokenRequest{Name: "mcp", Surfaces: []string{"mcp"}})
	_, readTok, _ := svc.CreateToken(ctx, adminID, auth.TokenRequest{Name: "mcp read", Surfaces: []string{"mcp"}, ReadOnly: true})
	_, apiTok, _ := svc.CreateToken(ctx, adminID, auth.TokenRequest{Name: "no mcp", Surfaces: []string{"api"}})
	endpoint := srv.URL + "/api/v1/mcp"

	if s, _ := rawStatus(t, "POST", endpoint, mcpTok); s != 404 {
		t.Errorf("MCP off: %d", s)
	}
	c.ok("PATCH", "/settings", map[string]any{"mcp_enabled": true})
	if s, h := rawStatus(t, "POST", endpoint, ""); s != 401 || !strings.Contains(h.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Errorf("no token: %d %q", s, h.Get("WWW-Authenticate"))
	}
	if s, _ := rawStatus(t, "POST", endpoint, apiTok); s != 403 {
		t.Errorf("token without the mcp scope: %d", s)
	}

	s := mcpSession(t, srv.URL, mcpTok)
	names := strings.Join(toolNames(t, s), ",")
	for _, want := range []string{"describe_schema", "read_items", "create_items", "update_items", "upload_file", "read_file", "list_flows", "trigger_flow", "read_revisions"} {
		if !strings.Contains(names, want) {
			t.Errorf("tool %s missing: %s", want, names)
		}
	}
	if strings.Contains(names, "delete_items") || strings.Contains(names, "manage_schema") {
		t.Errorf("switched-off tools listed: %s", names)
	}
	if r := strings.Join(toolNames(t, mcpSession(t, srv.URL, readTok)), ","); strings.Contains(r, "create_items") || strings.Contains(r, "update_items") {
		t.Errorf("read-only token gets write tools: %s", r)
	}

	t.Run("reads match REST", func(t *testing.T) {
		out, isErr := callTool(t, s, "read_items", map[string]any{"collection": "notes", "query": map[string]any{"fields": "id,title", "sort": "id"}})
		if isErr || out != string(c.ok("GET", "/items/notes?fields=id,title&sort=id", nil)) {
			t.Errorf("read_items: %s", out)
		}
		// Users hold personal data: not shared with AI unless the project allows it (AI-6).
		if out, isErr := callTool(t, s, "read_items", map[string]any{"collection": "users", "id": "me"}); !isErr || !strings.Contains(out, "doesn't share") {
			t.Errorf("users shared by default: %s", out)
		}
		c.ok("PATCH", "/settings", map[string]any{"ai_blocked_collections": []string{}})
		out, _ = callTool(t, s, "read_items", map[string]any{"collection": "users", "id": "me", "query": map[string]any{"fields": "email"}})
		if !strings.Contains(out, "admin@example.com") {
			t.Errorf("users/me: %s", out)
		}
		out, _ = callTool(t, s, "describe_schema", map[string]any{"collections": []string{"notes"}})
		if !strings.Contains(out, `"collection": "notes"`) || !strings.Contains(out, `"field": "title"`) {
			t.Errorf("describe_schema: %s", out)
		}
		res, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "tsuzuri://schema"})
		if err != nil || !strings.Contains(res.Contents[0].Text, "notes") {
			t.Errorf("schema resource: %v", err)
		}
		if _, isErr := callTool(t, s, "read_items", map[string]any{"collection": "nope"}); !isErr {
			t.Error("unknown collection is not an error")
		}
	})

	t.Run("writes carry origin mcp", func(t *testing.T) {
		out, isErr := callTool(t, s, "create_items", map[string]any{"collection": "notes", "data": map[string]any{"title": "From MCP"}})
		if isErr || !strings.Contains(out, "From MCP") {
			t.Fatalf("create: %s", out)
		}
		out, isErr = callTool(t, s, "update_items", map[string]any{"collection": "notes", "id": "1", "data": map[string]any{"title": "Edited by MCP"}})
		if isErr || !strings.Contains(out, "Edited by MCP") {
			t.Errorf("update: %s", out)
		}
		var acts []struct{ Origin *string }
		_ = json.Unmarshal(c.ok("GET", `/activity?filter={"collection":{"_eq":"notes"}}&sort=-id&limit=2`, nil), &acts)
		if len(acts) != 2 || acts[0].Origin == nil || *acts[0].Origin != "mcp" {
			t.Errorf("activity origin: %+v", acts)
		}
		// A read-only token has no write tools at all.
		if res, err := mcpSession(t, srv.URL, readTok).CallTool(ctx, &mcp.CallToolParams{Name: "create_items",
			Arguments: map[string]any{"collection": "notes", "data": map[string]any{"title": "x"}}}); err == nil && !res.IsError {
			t.Error("read-only token wrote")
		}
		out, _ = callTool(t, s, "upload_file", map[string]any{"content_base64": base64.StdEncoding.EncodeToString([]byte("hello mcp")), "filename": "hello.txt", "title": "Hello"})
		var f struct{ ID string }
		_ = json.Unmarshal([]byte(out), &f)
		if f.ID == "" {
			t.Fatalf("upload: %s", out)
		}
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"id": f.ID}})
		if err != nil || len(res.Content) != 2 || res.Content[1].(*mcp.TextContent).Text != "hello mcp" {
			t.Errorf("read_file: %v %+v", err, res)
		}
	})

	t.Run("switches", func(t *testing.T) {
		c.ok("PATCH", "/settings", map[string]any{"mcp_allow_deletes": true, "mcp_allow_schema": true})
		s2 := mcpSession(t, srv.URL, mcpTok)
		names := strings.Join(toolNames(t, s2), ",")
		if !strings.Contains(names, "delete_items") || !strings.Contains(names, "manage_schema") {
			t.Fatalf("switched-on tools missing: %s", names)
		}
		if _, isErr := callTool(t, s2, "delete_items", map[string]any{"collection": "notes", "ids": []string{"2"}}); isErr {
			t.Error("delete failed")
		}
		out, isErr := callTool(t, s2, "manage_schema", map[string]any{"method": "POST", "path": "/fields/notes", "body": map[string]any{"field": "body", "type": "text"}})
		if isErr || !strings.Contains(out, "body") {
			t.Errorf("manage_schema: %s", out)
		}
		if out, isErr := callTool(t, s2, "manage_schema", map[string]any{"method": "GET", "path": "/users"}); !isErr {
			t.Errorf("manage_schema outside its paths: %s", out)
		}
		if r := strings.Join(toolNames(t, mcpSession(t, srv.URL, readTok)), ","); strings.Contains(r, "delete_items") {
			t.Errorf("read-only token gets deletes: %s", r)
		}
	})

	t.Run("prompts", func(t *testing.T) {
		c.ok("POST", "/collections", map[string]any{"collection": "ai_prompts", "schema": map[string]any{}, "fields": []any{
			map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
			map[string]any{"field": "name", "type": "string"}, map[string]any{"field": "description", "type": "string"},
			map[string]any{"field": "system_prompt", "type": "text"}, map[string]any{"field": "messages", "type": "json"},
		}})
		c.ok("POST", "/items/ai_prompts", map[string]any{"name": "summarize", "description": "Summarize a note", "system_prompt": "You write short summaries.",
			"messages": []any{map[string]any{"role": "user", "text": "Summarize note {{ id }}."}}})
		c.ok("PATCH", "/settings", map[string]any{"mcp_prompts_collection": "ai_prompts", "mcp_system_prompt": "Custom instructions."})
		s3 := mcpSession(t, srv.URL, mcpTok)
		if s3.InitializeResult().Instructions != "Custom instructions." {
			t.Errorf("instructions: %q", s3.InitializeResult().Instructions)
		}
		list, err := s3.ListPrompts(ctx, nil)
		if err != nil || len(list.Prompts) != 1 || list.Prompts[0].Name != "summarize" || list.Prompts[0].Arguments[0].Name != "id" {
			t.Fatalf("prompts: %v %+v", err, list)
		}
		got, err := s3.GetPrompt(ctx, &mcp.GetPromptParams{Name: "summarize", Arguments: map[string]string{"id": "7"}})
		if err != nil || got.Messages[1].Content.(*mcp.TextContent).Text != "Summarize note 7." {
			t.Errorf("get prompt: %v %+v", err, got)
		}
	})

	t.Run("audit and rate limit", func(t *testing.T) {
		var log []struct {
			Tool, Status string
			Collection   *string
		}
		_ = json.Unmarshal(c.ok("GET", `/mcp/log?limit=-1`, nil), &log)
		if len(log) < 5 {
			t.Fatalf("audit log: %+v", log)
		}
		found := false
		for _, l := range log {
			if l.Tool == "create_items" && l.Collection != nil && *l.Collection == "notes" && l.Status == "ok" {
				found = true
			}
		}
		if !found {
			t.Errorf("create_items not logged: %+v", log)
		}
		_, limited, _ := svc.CreateToken(ctx, adminID, auth.TokenRequest{Name: "burst", Surfaces: []string{"mcp"}})
		s4 := mcpSession(t, srv.URL, limited)
		hit := false
		for i := 0; i < 40 && !hit; i++ {
			out, isErr := callTool(t, s4, "read_items", map[string]any{"collection": "notes", "query": map[string]any{"limit": 1}})
			hit = isErr && strings.Contains(out, "Rate limit")
		}
		if !hit {
			t.Error("rate limit never applied")
		}
	})

	t.Run("oauth", func(t *testing.T) {
		var meta map[string]any
		res, _ := http.Get(srv.URL + "/.well-known/oauth-authorization-server")
		_ = json.NewDecoder(res.Body).Decode(&meta)
		res.Body.Close()
		if meta["token_endpoint"] == nil || meta["registration_endpoint"] == nil {
			t.Fatalf("metadata: %v", meta)
		}
		res, _ = http.Post(srv.URL+"/api/v1/oauth/register", "application/json", strings.NewReader(`{"client_name":"Test client","redirect_uris":["http://localhost:9999/cb"]}`))
		var reg struct {
			ClientID string `json:"client_id"`
		}
		_ = json.NewDecoder(res.Body).Decode(&reg)
		res.Body.Close()
		if res.StatusCode != 201 || reg.ClientID == "" {
			t.Fatalf("register: %d", res.StatusCode)
		}
		if res, _ := http.Post(srv.URL+"/api/v1/oauth/register", "application/json", strings.NewReader(`{"redirect_uris":["javascript:alert(1)"]}`)); res.StatusCode != 400 {
			t.Errorf("bad redirect registered: %d", res.StatusCode)
		}
		verifier := "a-very-long-verifier-string-for-pkce-0123456789"
		sum := sha256.Sum256([]byte(verifier))
		challenge := base64.RawURLEncoding.EncodeToString(sum[:])
		q := url.Values{"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {"http://localhost:9999/cb"},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {"xyz"}}
		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, _ = noFollow.Get(srv.URL + "/api/v1/oauth/authorize?" + q.Encode())
		res.Body.Close()
		if res.StatusCode != 302 || !strings.HasPrefix(res.Header.Get("Location"), "/admin/oauth?") {
			t.Fatalf("authorize: %d %s", res.StatusCode, res.Header.Get("Location"))
		}
		if !strings.Contains(string(c.ok("GET", "/oauth/client?"+url.Values{"client_id": {reg.ClientID}, "redirect_uri": {"http://localhost:9999/cb"}}.Encode(), nil)), "Test client") {
			t.Error("client info")
		}
		var approved struct{ Redirect string }
		_ = json.Unmarshal(c.ok("POST", "/oauth/authorize", map[string]any{"client_id": reg.ClientID, "redirect_uri": "http://localhost:9999/cb",
			"state": "xyz", "code_challenge": challenge, "approve": true, "read_only": true}), &approved)
		cb, _ := url.Parse(approved.Redirect)
		code := cb.Query().Get("code")
		if code == "" || cb.Query().Get("state") != "xyz" {
			t.Fatalf("approve: %s", approved.Redirect)
		}
		exchange := func(verifier string) (int, map[string]any) {
			res, _ := http.PostForm(srv.URL+"/api/v1/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {code},
				"redirect_uri": {"http://localhost:9999/cb"}, "client_id": {reg.ClientID}, "code_verifier": {verifier}})
			var out map[string]any
			_ = json.NewDecoder(res.Body).Decode(&out)
			res.Body.Close()
			return res.StatusCode, out
		}
		status, out := exchange(verifier)
		at, _ := out["access_token"].(string)
		if status != 200 || !strings.HasPrefix(at, "tsz_") || out["scope"] != "mcp:read" {
			t.Fatalf("token: %d %v", status, out)
		}
		if status, _ := exchange(verifier); status != 400 {
			t.Errorf("code reused: %d", status)
		}
		// The grant works for MCP, read-only, and shows in the Tokens list.
		names := strings.Join(toolNames(t, mcpSession(t, srv.URL, at)), ",")
		if !strings.Contains(names, "read_items") || strings.Contains(names, "create_items") {
			t.Errorf("oauth token tools: %s", names)
		}
		if !strings.Contains(string(c.ok("GET", "/users/me/tokens", nil)), "MCP · Test client") {
			t.Error("grant not in the tokens list")
		}
	})
}

// TestMCPParity is the step 14 MCP gate: every REST read in the golden
// corpus, sent through MCP with the same token, returns the same rows and
// fields (or fails the same way).
func TestMCPParity(t *testing.T) {
	ctx := context.Background()
	pool := reference(t)
	srv, svc := server(t, pool)
	var users map[string]string
	raw, _ := os.ReadFile(fixture + "users.json")
	_ = json.Unmarshal(raw, &users)
	tokens := map[string]string{}
	for name, id := range paritykit.Identities {
		_, secret, err := svc.CreateToken(ctx, users[id.Email], auth.TokenRequest{Name: "mcp parity", Surfaces: []string{"api", "mcp"}})
		if err != nil {
			t.Fatal(err)
		}
		tokens[name] = secret
	}
	admin := client{t, srv.URL, tokens["admin"]}
	// Parity covers every collection, including those kept from AI by default.
	admin.ok("PATCH", "/settings", map[string]any{"mcp_enabled": true, "ai_blocked_collections": []string{}})
	reqs, err := paritykit.LoadCorpus("../../test/parity/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	resolve := paritykit.SlugResolver(srv.URL + "/api/v1")
	sessions := map[string]*mcp.ClientSession{}
	compared := 0
	for _, r := range reqs {
		if r.Group == "write" || r.Method != "" && r.Method != "GET" || r.As == "anon" || r.As == "invalid" || strings.HasPrefix(r.Path, "/graphql") {
			continue
		}
		u, err := r.URL(srv.URL+"/api/v1", resolve)
		if err != nil {
			t.Fatal(err)
		}
		parsed, _ := url.Parse(u)
		path := strings.TrimPrefix(parsed.Path, "/api/v1/")
		parts := strings.SplitN(path, "/", 3)
		args := map[string]any{}
		switch parts[0] {
		case "items":
			args["collection"] = parts[1]
			if len(parts) > 2 {
				args["id"] = parts[2]
			}
		default:
			args["collection"] = parts[0]
			if len(parts) > 1 {
				args["id"] = strings.Join(parts[1:], "/")
			}
		}
		query := map[string]any{}
		for k, v := range parsed.Query() {
			query[k] = v[0]
		}
		args["query"] = query
		status, restData, _ := (client{t, srv.URL, tokens[r.As]}).do("GET", strings.TrimPrefix(u, srv.URL+"/api/v1"), nil)
		s := sessions[r.As]
		if s == nil {
			s = mcpSession(t, srv.URL, tokens[r.As])
			sessions[r.As] = s
		}
		out, isErr := callTool(t, s, "read_items", args)
		compared++
		if status >= 400 {
			if !isErr {
				t.Errorf("%s: REST %d, MCP succeeded", r.Key, status)
			}
			continue
		}
		if isErr {
			t.Errorf("%s: MCP failed: %s", r.Key, out)
			continue
		}
		var a, b any
		_ = json.Unmarshal(restData, &a)
		_ = json.Unmarshal([]byte(out), &b)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s: MCP differs from REST", r.Key)
		}
	}
	t.Logf("%d REST reads compared through MCP", compared)
	// A token without the mcp scope is refused.
	_, apiOnly, _ := svc.CreateToken(ctx, users[paritykit.Identities["newsroom"].Email], auth.TokenRequest{Name: "api only", Surfaces: []string{"api"}})
	if s, _ := rawStatus(t, "POST", srv.URL+"/api/v1/mcp", apiOnly); s != 403 {
		t.Errorf("token without mcp: %d", s)
	}
}
