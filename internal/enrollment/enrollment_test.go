package enrollment

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validConfig = `{"name":"articles","schema":"reference","table":"articles","label":"Articles","fields":[{"name":"id","label":"ID"}]}`

func TestConfigurationDeniesByDefault(t *testing.T) {
	c, err := decodeConfig([]byte(validConfig))
	if err != nil || c.Name != "articles" || c.Fields[0].Name != "id" || c.Schema != "reference" {
		t.Fatalf("unexpected configuration: %+v, %v", c, err)
	}
	for _, input := range []string{
		validConfig + `{}`,
		// Visibility belongs to policies; legacy flags are unknown properties.
		strings.Replace(validConfig, `"fields":`, `"publicRead":true,"fields":`, 1),
		strings.Replace(validConfig, `"label":"ID"`, `"label":"ID","publicRead":true`, 1),
		strings.Replace(validConfig, `"name":"articles"`, `"name":"articles","name":"other"`, 1),
		strings.Replace(validConfig, `"label":"Articles"`, `"Label":"Articles"`, 1),
		strings.Replace(validConfig, `"label":"Articles"`, `"label":null`, 1),
		strings.Replace(validConfig, `"label":"ID"`, `"label":"ID","table":"other"`, 1),
		strings.Replace(validConfig, `"label":"ID"`, `"label":"ID","widget":false`, 1),
		strings.Replace(validConfig, `"name":"id"`, `"name":"secret","name":"id"`, 1),
		strings.Replace(validConfig, `"fields":[`, `"fields":[{"name":"id","label":"ID"},`, 1),
		strings.Replace(validConfig, `"reference"`, `"pg_temp_3"`, 1),
		strings.Replace(validConfig, `"reference"`, `"cms"`, 1),
		strings.Replace(validConfig, `"reference"`, `"information_schema"`, 1),
		strings.Replace(validConfig, `"schema":"reference","table":"articles"`, `"schema":"public","table":"tsuzuri_goose_version"`, 1),
	} {
		if _, err := decodeConfig([]byte(input)); err == nil {
			t.Errorf("accepted invalid config: %s", input)
		}
	}
}

func TestConfigBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.json")
	if err := os.WriteFile(path, []byte(validConfig+strings.Repeat(" ", maxFile)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Fatal("accepted oversized file")
	}
}

func TestScalarMappings(t *testing.T) {
	for _, tt := range []struct{ ns, sql, typ, widget string }{
		{"pg_catalog", "int8", "bigint-string", "text"},
		{"pg_catalog", "numeric", "decimal-string", "text"},
		{"pg_catalog", "int4", "integer", "number"},
		{"pg_catalog", "bool", "boolean", "checkbox"},
		{"pg_catalog", "jsonb", "json", "json"},
		{"pg_catalog", "_int4", "", ""},
		{"reference", "numeric", "", ""},
	} {
		typ, widget := scalar(tt.ns, tt.sql)
		if typ != tt.typ || widget != tt.widget {
			t.Errorf("%s.%s: got %s/%s; want %s/%s", tt.ns, tt.sql, typ, widget, tt.typ, tt.widget)
		}
	}
}

// Migration 004 must reproduce the exact pre-policy document so stored
// fingerprints can be verified before recomputation.
func TestLegacyDocumentRoundTrip(t *testing.T) {
	stored := `{"schema":"reference","table":"articles","name":"articles","label":"Articles","publicRead":true,` +
		`"fields":[{"name":"id","label":"ID","publicRead":true},{"name":"body","label":"Body","widget":"textarea","publicRead":false}],` +
		`"junctions":[{"schema":"reference","table":"article_tags","name":"tags","label":"Tags","sourceColumn":"article_id","targetColumn":"tag_id","publicRead":true}]}`
	var l legacyConfig
	if err := json.Unmarshal([]byte(stored), &l); err != nil {
		t.Fatal(err)
	}
	c, public := l.current()
	if err := c.validate(); err != nil || strings.Join(public, ",") != "id,tags" {
		t.Fatalf("legacy conversion: %v %v", public, err)
	}
	data, err := json.Marshal(c)
	if err != nil || strings.Contains(string(data), "publicRead") {
		t.Fatalf("flags survived: %s %v", data, err)
	}
	if _, err := decodeConfig(data); err != nil {
		t.Fatalf("converted document rejected: %v", err)
	}
	back := legacyOf(&c, &PublicRead{Collection: "articles", Fields: public})
	again, err := json.Marshal(&back)
	if err != nil || string(again) != stored {
		t.Fatalf("legacy encoding changed:\n%s\n%s", again, stored)
	}
	private := legacyOf(&c, nil)
	if private.PublicRead || private.Fields[0].PublicRead || private.Junctions[0].PublicRead {
		t.Fatalf("restore without grant exposed data: %+v", private)
	}
}

func TestRuntimeGrantPlan(t *testing.T) {
	articles := config{source: source{"ref", `art"s`}, Name: "articles", Editorial: true,
		Junctions: []junction{{source: source{"ref", "article_tags"}, SourceColumn: "article_id", TargetColumn: "tag_id"}}}
	tags := config{source: source{"ref", "tags"}, Name: "tags",
		Junctions: []junction{{source: source{"ref", "article_tags"}, SourceColumn: "tag_id", TargetColumn: "article_id"}}}
	old := config{source: source{"gone", "articles_v1"}, Name: "articles"}
	// Reapply articles from another source: the old one is revoked (with its
	// schema's USAGE), tags' own table is never touched.
	a := plan("tsuzuri_runtime", append(old.tables(), articles.tables()...),
		map[source][]string{articles.source: {"id", "title"}}, []config{tags, articles})
	got := strings.Join(a.statements(), "\n")
	want := strings.Join([]string{
		`REVOKE SELECT, INSERT, UPDATE ON TABLE "gone"."articles_v1" FROM "tsuzuri_runtime"`,
		`REVOKE SELECT, INSERT, UPDATE ON TABLE "ref"."art""s" FROM "tsuzuri_runtime"`,
		`GRANT SELECT ("id", "title") ON TABLE "ref"."art""s" TO "tsuzuri_runtime"`,
		`GRANT INSERT ("id", "title"), UPDATE ("id", "title") ON TABLE "ref"."art""s" TO "tsuzuri_runtime"`,
		`REVOKE SELECT, INSERT, UPDATE ON TABLE "ref"."article_tags" FROM "tsuzuri_runtime"`,
		`GRANT SELECT ("tag_id", "article_id") ON TABLE "ref"."article_tags" TO "tsuzuri_runtime"`,
		`REVOKE USAGE ON SCHEMA "gone" FROM "tsuzuri_runtime"`,
		`GRANT USAGE ON SCHEMA "ref" TO "tsuzuri_runtime"`,
	}, "\n")
	if got != want {
		t.Fatalf("grant plan:\n%s\nwant:\n%s", got, want)
	}
	// Removing articles keeps the junction shared with tags.
	a = plan("tsuzuri_runtime", articles.tables(), nil, []config{tags})
	got = strings.Join(a.statements(), "\n")
	if !strings.Contains(got, `REVOKE SELECT, INSERT, UPDATE ON TABLE "ref"."art""s"`) || strings.Contains(got, `GRANT SELECT ("id"`) ||
		!strings.Contains(got, `GRANT SELECT ("tag_id", "article_id") ON TABLE "ref"."article_tags"`) || strings.Contains(got, `"ref"."tags"`) ||
		!strings.Contains(got, `GRANT USAGE ON SCHEMA "ref"`) {
		t.Fatalf("remove plan:\n%s", got)
	}
	for _, s := range a.statements() {
		if strings.HasPrefix(s, "GRANT INSERT") || strings.HasPrefix(s, "GRANT UPDATE") || strings.Contains(s, "DELETE") || strings.Contains(s, "ALL TABLES") {
			t.Fatalf("over-broad privilege: %s", s)
		}
	}
}
