// Command stress builds a synthetic workload on a running Tsuzuri through
// its public API and measures it under staged load: list and complex
// relational filters, search, deep fields, aggregates, GraphQL, writes, and
// asset transforms (with the CDN's cache status when one sits in front).
//
// It needs an administrator's personal access token in TSUZURI_TOKEN (or a
// file named by -token-file). Everything it creates is prefixed stress_ and
// uploads go to a "stress" folder.
//
//	go run ./test/stress -url https://cms.example.com setup
//	go run ./test/stress -url https://cms.example.com -images ~/Pictures/test upload
//	go run ./test/stress -url https://cms.example.com -items 50000 seed
//	go run ./test/stress -url https://cms.example.com -stages 10,25,50,100 -stage 2m -report stress.md run
//	go run ./test/stress -url https://cms.example.com cleanup
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	base      = flag.String("url", "http://127.0.0.1:8080", "Tsuzuri base URL")
	tokenFile = flag.String("token-file", "", "file holding the admin token (default: $TSUZURI_TOKEN)")
	images    = flag.String("images", "", "upload: directory of images")
	itemCount = flag.Int("items", 50_000, "seed: articles to have")
	stagesArg = flag.String("stages", "10,25,50,100", "run: concurrent users per stage")
	stageLen  = flag.Duration("stage", 2*time.Minute, "run: duration of each stage")
	think     = flag.Duration("think", time.Second, "run: mean pause between one user's requests (uniform ±50%)")
	maxErr    = flag.Float64("max-errors", 0.05, "run: stop after a stage whose error rate is above this")
	maxP95    = flag.Duration("max-p95", 3*time.Second, "run: stop after a stage whose overall p95 is above this")
	report    = flag.String("report", "", "run: also write the Markdown report here")
	anonAsset = flag.Bool("anon-assets", false, "run: request /assets without the token, as public visitors do (the files must be public); measures the CDN")
	freshSize = flag.Bool("random-sizes", false, "run: transform to a random width (100-2000 px) so most requests render a new image instead of hitting a cache")
	only      = flag.String("scenarios", "", "run: comma-separated words; keep only scenarios whose name contains one of them (e.g. asset or filter,search)")
)

var (
	token  string
	client = &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{
		MaxIdleConns: 512, MaxIdleConnsPerHost: 512, IdleConnTimeout: 90 * time.Second, ForceAttemptHTTP2: true,
	}}
)

func main() {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: stress [flags] setup|upload|seed|run|cleanup")
		flag.PrintDefaults()
	}
	flag.Parse()
	log.SetFlags(log.Ltime)
	token = os.Getenv("TSUZURI_TOKEN")
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
		if err != nil {
			log.Fatal(err)
		}
		token = strings.TrimSpace(string(b))
	}
	if token == "" {
		log.Fatal("set TSUZURI_TOKEN or -token-file")
	}
	*base = strings.TrimRight(*base, "/")
	switch flag.Arg(0) {
	case "setup":
		setup()
	case "upload":
		upload()
	case "seed":
		seed()
	case "run":
		run()
	case "cleanup":
		cleanup()
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// ---------------------------------------------------------------- HTTP

type apiError struct {
	status int
	body   string
}

func (e *apiError) Error() string { return fmt.Sprintf("%d %s", e.status, e.body) }

func call(method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, *base+"/api/v1"+path, r)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 300 {
		return &apiError{res.StatusCode, truncate(string(raw), 300)}
	}
	if out != nil {
		var env struct{ Data json.RawMessage }
		if err := json.Unmarshal(raw, &env); err != nil {
			return err
		}
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

func must(err error, what string) {
	if err != nil {
		log.Fatalf("%s: %v", what, err)
	}
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func exists(path string) bool {
	err := call("GET", path, nil, nil)
	var ae *apiError
	if errors.As(err, &ae) && (ae.status == 403 || ae.status == 404) {
		return false
	}
	must(err, "GET "+path)
	return true
}

// ---------------------------------------------------------------- schema

type obj = map[string]any

func field(name, typ string, meta, schema obj) obj {
	if meta == nil {
		meta = obj{}
	}
	f := obj{"field": name, "type": typ, "meta": meta}
	if schema != nil {
		f["schema"] = schema
	}
	return f
}

func intPK() obj {
	return field("id", "integer", obj{"hidden": true}, obj{"is_primary_key": true, "has_auto_increment": true})
}

func indexed(name, typ, iface string) obj {
	return field(name, typ, obj{"interface": iface}, obj{"is_indexed": true})
}

func m2oField(name, typ string) obj {
	return field(name, typ, obj{"interface": "select-dropdown-m2o", "special": []string{"m2o"}}, obj{})
}

func setup() {
	if folderID() == "" {
		must(call("POST", "/folders", obj{"name": "stress"}, nil), "create folder")
		log.Print("folder stress created")
	}
	collections := []obj{
		{"collection": "stress", "meta": obj{"icon": "speed", "note": "Synthetic stress-test data"}, "schema": nil},
		{"collection": "stress_categories", "meta": obj{"group": "stress", "display_template": "{{name}}"}, "schema": obj{}, "fields": []obj{
			intPK(), field("name", "string", obj{"interface": "input", "required": true}, obj{"is_nullable": false}),
			field("slug", "string", obj{"interface": "input"}, obj{"is_unique": true}), m2oField("parent", "integer"),
		}},
		{"collection": "stress_authors", "meta": obj{"group": "stress", "display_template": "{{name}}"}, "schema": obj{}, "fields": []obj{
			field("id", "uuid", obj{"hidden": true, "special": []string{"uuid"}}, obj{"is_primary_key": true}),
			field("name", "string", obj{"interface": "input"}, obj{}), field("email", "string", obj{"interface": "input"}, obj{}),
			indexed("country", "string", "input"), field("verified", "boolean", obj{"interface": "boolean"}, obj{"default_value": false}),
			field("joined", "dateTime", obj{"interface": "datetime"}, obj{}),
		}},
		{"collection": "stress_tags", "meta": obj{"group": "stress", "display_template": "{{name}}"}, "schema": obj{}, "fields": []obj{
			intPK(), field("name", "string", obj{"interface": "input"}, obj{"is_unique": true}),
		}},
		{"collection": "stress_articles", "meta": obj{"group": "stress", "display_template": "{{title}}"}, "schema": obj{}, "fields": []obj{
			intPK(), indexed("status", "string", "select-dropdown"),
			field("title", "string", obj{"interface": "input"}, obj{}), field("body", "text", obj{"interface": "input-multiline"}, obj{}),
			field("views", "integer", obj{"interface": "input"}, obj{}), field("rating", "float", obj{"interface": "input"}, obj{}),
			field("price", "decimal", obj{"interface": "input"}, obj{"numeric_precision": 10, "numeric_scale": 2}),
			indexed("published_at", "dateTime", "datetime"),
			field("metadata", "json", obj{"interface": "input-code", "special": []string{"cast-json"}}, obj{}),
			m2oField("author", "uuid"), m2oField("category", "integer"),
			field("cover", "uuid", obj{"interface": "file-image", "special": []string{"file"}}, obj{}),
			field("tags", "alias", obj{"interface": "list-m2m", "special": []string{"m2m"}}, nil),
		}},
		{"collection": "stress_articles_tags", "meta": obj{"group": "stress", "hidden": true}, "schema": obj{}, "fields": []obj{
			intPK(), field("stress_articles_id", "integer", obj{"hidden": true}, obj{}), field("stress_tags_id", "integer", obj{"hidden": true}, obj{}),
		}},
	}
	for _, c := range collections {
		if name := c["collection"].(string); !exists("/collections/" + name) {
			must(call("POST", "/collections", c, nil), "create "+name)
		}
	}
	relations := []obj{
		{"collection": "stress_categories", "field": "parent", "related_collection": "stress_categories", "schema": obj{"on_delete": "SET NULL"}},
		{"collection": "stress_articles", "field": "author", "related_collection": "stress_authors", "schema": obj{"on_delete": "SET NULL"}},
		{"collection": "stress_articles", "field": "category", "related_collection": "stress_categories", "schema": obj{"on_delete": "SET NULL"}},
		{"collection": "stress_articles", "field": "cover", "related_collection": "tsuzuri_files", "schema": obj{"on_delete": "SET NULL"}},
		{"collection": "stress_articles_tags", "field": "stress_articles_id", "related_collection": "stress_articles",
			"meta": obj{"one_field": "tags", "junction_field": "stress_tags_id"}, "schema": obj{"on_delete": "CASCADE"}},
		{"collection": "stress_articles_tags", "field": "stress_tags_id", "related_collection": "stress_tags",
			"meta": obj{"junction_field": "stress_articles_id"}, "schema": obj{"on_delete": "CASCADE"}},
	}
	for _, r := range relations {
		key := r["collection"].(string) + "/" + r["field"].(string)
		if !exists("/relations/" + key) {
			must(call("POST", "/relations", r, nil), "relation "+key)
		}
	}
	log.Printf("schema: %d collections, %d relations", len(collections), len(relations))
}

func folderID() string {
	var out []struct{ ID string }
	must(call("GET", "/folders?filter[name][_eq]=stress&limit=1&fields=id", nil, &out), "find folder")
	if len(out) == 0 {
		return ""
	}
	return out[0].ID
}

// ---------------------------------------------------------------- upload

func upload() {
	if *images == "" {
		log.Fatal("-images is required")
	}
	folder := folderID()
	if folder == "" {
		must(call("POST", "/folders", obj{"name": "stress"}, nil), "create folder")
		folder = folderID()
	}
	entries, err := os.ReadDir(*images)
	must(err, "read images")
	var done, failed int
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(*images, e.Name())
		b, err := os.ReadFile(path)
		must(err, "read "+path)
		var form bytes.Buffer
		mw := multipart.NewWriter(&form)
		_ = mw.WriteField("folder", folder)
		fw, _ := mw.CreateFormFile("file", e.Name())
		_, _ = fw.Write(b)
		_ = mw.Close()
		req, _ := http.NewRequest("POST", *base+"/api/v1/files?fields=id", &form)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		start := time.Now()
		res, err := client.Do(req)
		if err != nil {
			log.Printf("upload %s: %v", e.Name(), err)
			failed++
			continue
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode >= 300 {
			log.Printf("upload %s: %d %s", e.Name(), res.StatusCode, truncate(string(raw), 200))
			failed++
			continue
		}
		done++
		log.Printf("uploaded %s (%d KB) in %s", e.Name(), len(b)/1024, time.Since(start).Round(time.Millisecond))
	}
	log.Printf("upload: %d uploaded, %d failed", done, failed)
}

// fileIDs lists the images in the stress folder (raster only: transforms
// don't apply to SVG).
func fileIDs() []string {
	folder := folderID()
	if folder == "" {
		return nil
	}
	var out []struct {
		ID   string
		Type string
	}
	must(call("GET", "/files?limit=-1&fields=id,type&filter[folder][_eq]="+folder, nil, &out), "list files")
	var ids []string
	for _, f := range out {
		if strings.HasPrefix(f.Type, "image/") && f.Type != "image/svg+xml" {
			ids = append(ids, f.ID)
		}
	}
	return ids
}

// ---------------------------------------------------------------- seed

var (
	words = strings.Fields(`harbor market river lantern garden library festival station bridge museum workshop
		archive season council market studio gallery coastal mountain valley island railway ferry
		bakery orchard theatre stadium clinic school campus village district avenue plaza tower
		summer winter autumn spring morning evening weekly annual local regional national guide report
		review update notice launch opening closing results schedule budget election transit weather`)
	countries = []string{"ID", "SG", "MY", "JP", "KR", "AU", "NZ", "US", "GB", "DE", "FR", "NL", "IN", "TH", "VN", "PH"}
	statuses  = []string{"published", "published", "published", "published", "published", "published", "draft", "draft", "draft", "archived"}
)

func sentence(r *rand.Rand, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = words[r.IntN(len(words))]
	}
	return strings.Join(w, " ")
}

func count(coll string) int {
	var out []struct {
		Count json.Number `json:"count"`
	}
	must(call("GET", "/items/"+coll+"?aggregate[count]=*", nil, &out), "count "+coll)
	if len(out) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(out[0].Count.String())
	return n
}

func ids[T any](coll string) []T {
	var out []struct{ ID T }
	must(call("GET", "/items/"+coll+"?limit=-1&fields=id", nil, &out), "ids "+coll)
	v := make([]T, len(out))
	for i, o := range out {
		v[i] = o.ID
	}
	return v
}

func createBatches(coll string, rows []obj, workers int) {
	const size = 250
	jobs := make(chan []obj)
	var wg sync.WaitGroup
	var done atomic.Int64
	start := time.Now()
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for batch := range jobs {
				var err error
				for attempt := range 4 {
					if err = call("POST", "/items/"+coll+"?fields=id", batch, nil); err == nil {
						break
					}
					time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
				}
				must(err, "create "+coll)
				if n := done.Add(int64(len(batch))); n%5000 < size {
					log.Printf("%s: %d/%d (%.0f rows/s)", coll, n, len(rows), float64(n)/time.Since(start).Seconds())
				}
			}
		}()
	}
	for i := 0; i < len(rows); i += size {
		jobs <- rows[i:min(i+size, len(rows))]
	}
	close(jobs)
	wg.Wait()
}

func seed() {
	r := rand.New(rand.NewPCG(1, 2))
	if count("stress_categories") == 0 {
		var rows []obj
		for i := 1; i <= 10; i++ {
			rows = append(rows, obj{"name": "Section " + strconv.Itoa(i), "slug": "section-" + strconv.Itoa(i)})
		}
		createBatches("stress_categories", rows, 1)
		parents := ids[int]("stress_categories")
		rows = nil
		for i := 1; i <= 50; i++ {
			rows = append(rows, obj{"name": "Topic " + strconv.Itoa(i), "slug": "topic-" + strconv.Itoa(i), "parent": parents[i%len(parents)]})
		}
		createBatches("stress_categories", rows, 1)
	}
	if count("stress_tags") == 0 {
		var rows []obj
		for i := 1; i <= 200; i++ {
			rows = append(rows, obj{"name": fmt.Sprintf("%s-%d", words[i%len(words)], i)})
		}
		createBatches("stress_tags", rows, 1)
	}
	if count("stress_authors") == 0 {
		var rows []obj
		for i := 1; i <= 2000; i++ {
			rows = append(rows, obj{"name": "Author " + strconv.Itoa(i), "email": fmt.Sprintf("author%d@example.com", i),
				"country": countries[r.IntN(len(countries))], "verified": r.IntN(3) == 0,
				"joined": time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(r.IntN(2500*24)) * time.Hour).Format(time.RFC3339)})
		}
		createBatches("stress_authors", rows, 2)
	}
	categories, tags, authors, files := ids[int]("stress_categories"), ids[int]("stress_tags"), ids[string]("stress_authors"), fileIDs()
	have := count("stress_articles")
	if have >= *itemCount {
		log.Printf("stress_articles has %d rows; nothing to add", have)
		return
	}
	rows := make([]obj, 0, *itemCount-have)
	for i := have; i < *itemCount; i++ {
		row := obj{
			"status": statuses[r.IntN(len(statuses))], "title": sentence(r, 4+r.IntN(5)), "body": sentence(r, 60+r.IntN(120)),
			"views": r.IntN(100_000), "rating": float64(r.IntN(50))/10 + 0.1, "price": fmt.Sprintf("%d.%02d", r.IntN(500), r.IntN(100)),
			"published_at": time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(r.IntN(2000*24*60)) * time.Minute).Format(time.RFC3339),
			"metadata":     obj{"source": words[r.IntN(len(words))], "reading_minutes": 1 + r.IntN(20), "featured": r.IntN(10) == 0},
			"author":       authors[r.IntN(len(authors))], "category": categories[r.IntN(len(categories))],
		}
		if len(files) > 0 && r.IntN(3) > 0 {
			row["cover"] = files[r.IntN(len(files))]
		}
		var links []obj
		for _, t := range r.Perm(len(tags))[:1+r.IntN(4)] {
			links = append(links, obj{"stress_tags_id": tags[t]})
		}
		row["tags"] = links
		rows = append(rows, row)
	}
	createBatches("stress_articles", rows, 4)
	log.Printf("seed: stress_articles has %d rows", count("stress_articles"))
}

// ---------------------------------------------------------------- run

type scenario struct {
	name   string
	weight int
	do     func(r *rand.Rand) (*http.Request, error)
	asset  bool // sent without the token with -anon-assets
}

type world struct {
	maxID   int
	tags    []string
	files   []string
	authors []string
}

func get(path string, q url.Values) (*http.Request, error) {
	u := *base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return http.NewRequest("GET", u, nil)
}

func jsonReq(method, path string, body any) (*http.Request, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(method, *base+path, bytes.NewReader(b))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, err
}

func jsonParam(v any) string { b, _ := json.Marshal(v); return string(b) }

func randomDate(r *rand.Rand) string {
	return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, r.IntN(1900)).Format("2006-01-02")
}

func scenarios(w world) []scenario {
	const items = "/api/v1/items/stress_articles"
	list := []scenario{
		{name: "list: published, newest first", weight: 18, do: func(r *rand.Rand) (*http.Request, error) {
			return get(items, url.Values{"limit": {"25"}, "sort": {"-published_at"}, "filter[status][_eq]": {"published"},
				"fields": {"id,title,published_at,views"}})
		}},
		{name: "filter: nested and/or + m2o country + count", weight: 15, do: func(r *rand.Rand) (*http.Request, error) {
			f := obj{"_and": []obj{
				{"status": obj{"_in": []string{"published", "archived"}}},
				{"_or": []obj{{"views": obj{"_gte": 50_000 + r.IntN(40_000)}}, {"rating": obj{"_between": []float64{3.5, 5}}}}},
				{"published_at": obj{"_gte": randomDate(r)}},
				{"author": obj{"country": obj{"_eq": countries[r.IntN(len(countries))]}}},
			}}
			return get(items, url.Values{"filter": {jsonParam(f)}, "limit": {"25"}, "sort": {"-views"}, "meta": {"filter_count"},
				"fields": {"id,title,views,rating,author.name,author.country,category.name"}})
		}},
		{name: "filter: m2m tag (_some) + category parent", weight: 8, do: func(r *rand.Rand) (*http.Request, error) {
			f := obj{"_and": []obj{
				{"tags": obj{"_some": obj{"stress_tags_id": obj{"name": obj{"_eq": w.tags[r.IntN(len(w.tags))]}}}}},
				{"category": obj{"parent": obj{"name": obj{"_eq": "Section " + strconv.Itoa(1+r.IntN(10))}}}},
			}}
			return get(items, url.Values{"filter": {jsonParam(f)}, "limit": {"25"}, "fields": {"id,title,category.name,tags.stress_tags_id.name"}})
		}},
		{name: "filter: json field + contains", weight: 5, do: func(r *rand.Rand) (*http.Request, error) {
			f := obj{"_and": []obj{{"title": obj{"_icontains": words[r.IntN(len(words))]}}, {"price": obj{"_lt": 100 + r.IntN(300)}}}}
			return get(items, url.Values{"filter": {jsonParam(f)}, "limit": {"25"}, "fields": {"id,title,price,metadata"}})
		}},
		{name: "search", weight: 8, do: func(r *rand.Rand) (*http.Request, error) {
			return get(items, url.Values{"search": {words[r.IntN(len(words))]}, "limit": {"25"}, "fields": {"id,title"}})
		}},
		{name: "deep fields: m2o, m2m, file", weight: 10, do: func(r *rand.Rand) (*http.Request, error) {
			return get(items, url.Values{"limit": {"20"}, "offset": {strconv.Itoa(r.IntN(max(1, w.maxID-20)))},
				"fields": {"*,author.name,author.country,category.name,category.parent.name,tags.stress_tags_id.name,cover.id,cover.width,cover.height"},
				"deep":   {jsonParam(obj{"tags": obj{"_limit": 3}})}})
		}},
		{name: "aggregate: count/avg group by status", weight: 3, do: func(r *rand.Rand) (*http.Request, error) {
			return get(items, url.Values{"aggregate[count]": {"*"}, "aggregate[avg]": {"views"}, "groupBy[]": {"status"}})
		}},
		{name: "aggregate: sum group by category (filtered)", weight: 3, do: func(r *rand.Rand) (*http.Request, error) {
			return get(items, url.Values{"aggregate[sum]": {"views"}, "groupBy[]": {"category"}, "filter[published_at][_gte]": {randomDate(r)}})
		}},
		{name: "pagination: deep offset", weight: 4, do: func(r *rand.Rand) (*http.Request, error) {
			return get(items, url.Values{"limit": {"25"}, "sort": {"id"}, "offset": {strconv.Itoa(r.IntN(max(1, w.maxID-25)))}, "fields": {"id,title"}})
		}},
		{name: "item by id", weight: 12, do: func(r *rand.Rand) (*http.Request, error) {
			return get(items+"/"+strconv.Itoa(1+r.IntN(w.maxID)), url.Values{"fields": {"*,author.*,category.name,tags.stress_tags_id.name"}})
		}},
		{name: "graphql: filtered list with relations", weight: 6, do: func(r *rand.Rand) (*http.Request, error) {
			q := fmt.Sprintf(`{ stress_articles(filter: {status: {_eq: "published"}, views: {_gte: %d}}, sort: ["-published_at"], limit: 20) { id title views author { name country } category { name } } }`, r.IntN(90_000))
			return jsonReq("POST", "/api/v1/graphql", obj{"query": q})
		}},
		{name: "write: update views", weight: 4, do: func(r *rand.Rand) (*http.Request, error) {
			return jsonReq("PATCH", items+"/"+strconv.Itoa(1+r.IntN(w.maxID))+"?fields=id", obj{"views": r.IntN(100_000)})
		}},
		{name: "write: create article", weight: 1, do: func(r *rand.Rand) (*http.Request, error) {
			return jsonReq("POST", items+"?fields=id", obj{"status": "draft", "title": "stress " + sentence(r, 4), "body": sentence(r, 80),
				"views": 0, "author": w.authors[r.IntN(len(w.authors))], "tags": []obj{{"stress_tags_id": 1 + r.IntN(200)}}})
		}},
	}
	if len(w.files) > 0 {
		sizes := []string{"160", "320", "640", "1024"}
		formats := []string{"webp", "jpg", "avif"}
		width := func(r *rand.Rand, fixed string) string {
			if *freshSize {
				return strconv.Itoa(100 + r.IntN(1901))
			}
			return fixed
		}
		fixedName, avifName := "asset: transform (fixed set, cacheable)", "asset: transform (avif, crop)"
		if *freshSize {
			fixedName, avifName = "asset: transform (random width)", "asset: transform (avif, crop, random width)"
		}
		list = append(list,
			scenario{name: fixedName, weight: 12, asset: true, do: func(r *rand.Rand) (*http.Request, error) {
				return get("/assets/"+w.files[r.IntN(len(w.files))], url.Values{"width": {width(r, sizes[r.IntN(len(sizes))])},
					"format": {formats[r.IntN(2)]}, "quality": {"80"}})
			}},
			scenario{name: avifName, weight: 2, asset: true, do: func(r *rand.Rand) (*http.Request, error) {
				return get("/assets/"+w.files[r.IntN(len(w.files))], url.Values{"width": {width(r, "400")}, "height": {"300"}, "fit": {"cover"}, "format": {formats[2]}})
			}},
			scenario{name: "asset: original", weight: 3, asset: true, do: func(r *rand.Rand) (*http.Request, error) {
				return get("/assets/"+w.files[r.IntN(len(w.files))], nil)
			}},
		)
	}
	return list
}

type sample struct {
	scenario string
	d        time.Duration
	status   int // 0: transport error
	cache    string
	detail   string // failures: server header and the start of the body
}

type stageResult struct {
	users   int
	elapsed time.Duration
	samples []sample
}

func run() {
	var stages []int
	for _, s := range strings.Split(*stagesArg, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < 1 {
			log.Fatalf("bad -stages %q", *stagesArg)
		}
		stages = append(stages, n)
	}
	var w world
	var last []struct{ ID int }
	must(call("GET", "/items/stress_articles?limit=1&sort=-id&fields=id", nil, &last), "max id")
	if len(last) == 0 {
		log.Fatal("run seed first")
	}
	w.maxID = last[0].ID
	var tags []struct{ Name string }
	must(call("GET", "/items/stress_tags?limit=-1&fields=name", nil, &tags), "tags")
	for _, t := range tags {
		w.tags = append(w.tags, t.Name)
	}
	w.authors = ids[string]("stress_authors")
	w.files = fileIDs()
	list := scenarios(w)
	if *only != "" {
		var kept []scenario
		for _, s := range list {
			for _, word := range strings.Split(*only, ",") {
				if word = strings.TrimSpace(word); word != "" && strings.Contains(s.name, word) {
					kept = append(kept, s)
					break
				}
			}
		}
		if len(kept) == 0 {
			log.Fatalf("-scenarios %q matches no scenario", *only)
		}
		list = kept
	}
	total := 0
	for _, s := range list {
		total += s.weight
	}
	log.Printf("run: %d articles, %d images, %d scenarios, stages %v × %s, think %s, anonymous assets %v, random sizes %v",
		w.maxID, len(w.files), len(list), stages, *stageLen, *think, *anonAsset, *freshSize)

	var results []stageResult
	for _, users := range stages {
		log.Printf("stage: %d users", users)
		res := stage(users, list, total)
		results = append(results, res)
		errRate, p95 := res.summary()
		log.Printf("stage %d users: %d requests, %.1f req/s, errors %.2f%%, p95 %s", users, len(res.samples),
			float64(len(res.samples))/res.elapsed.Seconds(), errRate*100, ms(p95))
		if errRate > *maxErr || p95 > *maxP95 {
			log.Printf("stopping: stage over the limits (errors > %.0f%% or p95 > %s)", *maxErr*100, *maxP95)
			break
		}
	}
	md := markdown(results, w)
	fmt.Println(md)
	if *report != "" {
		must(os.WriteFile(*report, []byte(md), 0o644), "write report")
	}
}

func stage(users int, list []scenario, total int) stageResult {
	ctx, cancel := context.WithTimeout(context.Background(), *stageLen)
	defer cancel()
	var mu sync.Mutex
	var samples []sample
	var wg sync.WaitGroup
	start := time.Now()
	for u := range users {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewPCG(uint64(u), uint64(time.Now().UnixNano())))
			// Spread the users' first requests over one think period.
			if *think > 0 {
				time.Sleep(time.Duration(r.Int64N(int64(*think))))
			}
			for ctx.Err() == nil {
				pick := r.IntN(total)
				var s scenario
				for _, s = range list {
					if pick < s.weight {
						break
					}
					pick -= s.weight
				}
				req, err := s.do(r)
				if err != nil {
					log.Fatalf("%s: %v", s.name, err)
				}
				if !(s.asset && *anonAsset) {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				t0 := time.Now()
				res, err := client.Do(req.WithContext(context.Background()))
				smp := sample{scenario: s.name}
				if err == nil {
					if res.StatusCode >= 400 {
						b, _ := io.ReadAll(io.LimitReader(res.Body, 400))
						smp.detail = "server=" + res.Header.Get("Server") + " " + strings.Join(strings.Fields(string(b)), " ")
					}
					_, _ = io.Copy(io.Discard, res.Body)
					res.Body.Close()
					smp.status = res.StatusCode
					smp.cache = res.Header.Get("Cf-Cache-Status")
				} else {
					smp.detail = err.Error()
				}
				smp.d = time.Since(t0)
				if ctx.Err() == nil {
					mu.Lock()
					samples = append(samples, smp)
					mu.Unlock()
				}
				if *think > 0 {
					pause := time.Duration(float64(*think) * (0.5 + r.Float64()))
					select {
					case <-ctx.Done():
					case <-time.After(pause):
					}
				}
			}
		}()
	}
	wg.Wait()
	return stageResult{users: users, elapsed: min(time.Since(start), *stageLen), samples: samples}
}

func failed(s sample) bool { return s.status == 0 || s.status >= 400 }

func (r stageResult) summary() (errRate float64, p95 time.Duration) {
	if len(r.samples) == 0 {
		return 1, 0
	}
	var ds []time.Duration
	bad := 0
	for _, s := range r.samples {
		ds = append(ds, s.d)
		if failed(s) {
			bad++
		}
	}
	return float64(bad) / float64(len(r.samples)), pct(ds, 0.95)
}

func pct(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds[min(len(ds)-1, int(float64(len(ds))*p))]
}

func ms(d time.Duration) string {
	if d >= 10*time.Second {
		return fmt.Sprintf("%.1f s", d.Seconds())
	}
	return fmt.Sprintf("%.0f ms", float64(d.Microseconds())/1000)
}

func markdown(results []stageResult, w world) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Stress test: %s\n\n", *base)
	fmt.Fprintf(&b, "%s. %d articles, %d images. Each user pauses %s ±50%% between requests; stages last %s. Anonymous assets: %v; random transform sizes: %v.\n\n",
		time.Now().UTC().Format("2006-01-02 15:04 UTC"), w.maxID, len(w.files), *think, *stageLen, *anonAsset, *freshSize)
	b.WriteString("| Users | Requests | Req/s | Errors | p50 | p95 | p99 |\n|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, r := range results {
		var ds []time.Duration
		bad := 0
		for _, s := range r.samples {
			ds = append(ds, s.d)
			if failed(s) {
				bad++
			}
		}
		fmt.Fprintf(&b, "| %d | %d | %.1f | %.2f%% | %s | %s | %s |\n", r.users, len(r.samples), float64(len(r.samples))/r.elapsed.Seconds(),
			100*float64(bad)/float64(max(1, len(r.samples))), ms(pct(ds, .5)), ms(pct(ds, .95)), ms(pct(ds, .99)))
	}
	for _, r := range results {
		fmt.Fprintf(&b, "\n## %d users\n\n| Scenario | Requests | Errors | p50 | p95 | p99 | Max | Statuses | CDN cache |\n|---|---:|---:|---:|---:|---:|---:|---|---|\n", r.users)
		by := map[string][]sample{}
		var names []string
		for _, s := range r.samples {
			if by[s.scenario] == nil {
				names = append(names, s.scenario)
			}
			by[s.scenario] = append(by[s.scenario], s)
		}
		sort.Strings(names)
		for _, n := range names {
			ss := by[n]
			var ds []time.Duration
			bad := 0
			statuses, caches := map[string]int{}, map[string]int{}
			for _, s := range ss {
				ds = append(ds, s.d)
				if failed(s) {
					bad++
				}
				st := strconv.Itoa(s.status)
				if s.status == 0 {
					st = "conn"
				}
				statuses[st]++
				if s.cache != "" {
					caches[s.cache]++
				}
			}
			fmt.Fprintf(&b, "| %s | %d | %d | %s | %s | %s | %s | %s | %s |\n", n, len(ss), bad,
				ms(pct(ds, .5)), ms(pct(ds, .95)), ms(pct(ds, .99)), ms(pct(ds, 1)), counts(statuses), counts(caches))
		}
	}
	b.WriteString("\n## Failure samples\n\nThe first response of each scenario and status, per stage.\n\n")
	for _, r := range results {
		seen := map[string]bool{}
		for _, s := range r.samples {
			key := s.scenario + strconv.Itoa(s.status)
			if !failed(s) || seen[key] {
				continue
			}
			seen[key] = true
			fmt.Fprintf(&b, "- %d users, %s, %d after %s: `%s`\n", r.users, s.scenario, s.status, ms(s.d), truncate(s.detail, 300))
		}
	}
	return b.String()
}

func counts(m map[string]int) string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s×%d", k, m[k]))
	}
	return strings.Join(parts, " ")
}

// ---------------------------------------------------------------- cleanup

// cleanup removes what setup, upload and seed created: the stress_
// collections (tables and data), the files in the stress folder, and the
// folder.
func cleanup() {
	for _, c := range []string{"stress_articles_tags", "stress_articles", "stress_tags", "stress_authors", "stress_categories", "stress"} {
		if exists("/collections/" + c) {
			must(call("DELETE", "/collections/"+c, nil, nil), "delete collection "+c)
			log.Printf("deleted collection %s", c)
		}
	}
	folder := folderID()
	if folder == "" {
		return
	}
	var files []struct{ ID string }
	must(call("GET", "/files?limit=-1&fields=id&filter[folder][_eq]="+folder, nil, &files), "list files")
	for _, f := range files {
		must(call("DELETE", "/files/"+f.ID, nil, nil), "delete file "+f.ID)
	}
	log.Printf("deleted %d files", len(files))
	must(call("DELETE", "/folders/"+folder, nil, nil), "delete folder")
	log.Print("deleted folder stress")
}
