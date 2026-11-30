// Command seed fills a fresh reference CMS instance (test/parity/compose.yaml)
// that already has the Harbor Commons schema with the synthetic reference
// dataset: folders, files, languages, content for every collection, the six
// access policies and their permissions, and one user per identity used by
// the golden corpus.
//
// Everything is deterministic: UUID primary keys are derived from stable
// names and the random source is seeded, so the reference CMS and Tsuzuri can be
// loaded with identical rows and compared field by field.
//
// Credentials here are local test values for a disposable instance only.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"

	"tsuzuri/test/parity/paritykit"
)

// Identities are shared with the recorder and runner.
var Identities = paritykit.Identities

const adminPassword = "parity-admin-password"

var (
	base   = flag.String("url", "http://127.0.0.1:18055", "reference CMS base URL")
	access = flag.String("access", "test/parity/fixture/access.json", "access fixture")
	scale  = flag.Int("scale", 1, "multiply content row counts (100 approximates the load dataset)")
	token  string
	rng    = rand.New(rand.NewPCG(42, 2026))
)

// id derives the shared deterministic UUIDs.
var id = paritykit.ID

func main() {
	flag.Parse()
	log.SetFlags(0)
	token = login()
	seedAccess()
	files := seedFiles()
	seedLanguages()
	seedClubs(files)
	seedCommunity(files)
	seedVenues()
	seedShop(files)
	seedEvents(files)
	log.Println("seed complete")
}

// ---------------------------------------------------------------- HTTP

func call(method, path string, body any, out any) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, *base+path, r)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 300 {
		log.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
	}
	if out != nil && len(raw) > 0 {
		var env struct{ Data json.RawMessage }
		if err := json.Unmarshal(raw, &env); err != nil {
			log.Fatalf("%s %s: decode: %v", method, path, err)
		}
		_ = json.Unmarshal(env.Data, out)
	}
}

func create(collection string, rows []map[string]any) {
	for i := 0; i < len(rows); i += 200 {
		call("POST", "/items/"+collection, rows[i:min(i+200, len(rows))], nil)
	}
	log.Printf("%-45s %5d rows", collection, len(rows))
}

func login() string {
	var out struct {
		AccessToken string `json:"access_token"`
	}
	call("POST", "/auth/login", map[string]any{"email": Identities["admin"].Email, "password": adminPassword}, &out)
	if out.AccessToken == "" {
		log.Fatal("login returned no token")
	}
	return out.AccessToken
}

// ---------------------------------------------------------------- access

type accessFixture struct {
	Folders []struct {
		ID, Name string
		Parent   *string
	} `json:"folders"`
	Roles []struct {
		Name, Icon  string
		Description *string
	} `json:"roles"`
	Policies []struct {
		Name        string
		Public      bool
		Icon        string
		Description *string
		AdminAccess bool `json:"admin_access"`
		AppAccess   bool `json:"app_access"`
		EnforceTFA  bool `json:"enforce_tfa"`
		IPAccess    any  `json:"ip_access"`
		Roles       []string
	} `json:"policies"`
	Permissions []struct {
		Policy, Collection string
		Actions, Fields    []string
		Permissions        any
		Validation         any
		Presets            any
	} `json:"permissions"`
}

func readAccess() accessFixture {
	raw, err := os.ReadFile(*access)
	if err != nil {
		log.Fatal(err)
	}
	var a accessFixture
	if err := json.Unmarshal(raw, &a); err != nil {
		log.Fatal(err)
	}
	return a
}

func seedAccess() {
	a := readAccess()
	for _, f := range a.Folders {
		call("POST", "/folders", map[string]any{"id": f.ID, "name": f.Name, "parent": f.Parent}, nil)
	}
	roleID := map[string]string{}
	var existing []struct{ ID, Name string }
	call("GET", "/roles?fields=id,name&limit=-1", nil, &existing)
	for _, r := range existing {
		roleID[r.Name] = r.ID
	}
	for _, r := range a.Roles {
		if _, ok := roleID[r.Name]; ok {
			continue // Administrator exists after bootstrap
		}
		roleID[r.Name] = id("role", r.Name)
		call("POST", "/roles", map[string]any{"id": roleID[r.Name], "name": r.Name, "icon": r.Icon, "description": r.Description}, nil)
	}
	policyID := map[string]string{}
	var pols []struct{ ID, Name string }
	call("GET", "/policies?fields=id,name&limit=-1", nil, &pols)
	for _, p := range pols {
		policyID[p.Name] = p.ID
	}
	for _, p := range a.Policies {
		if _, ok := policyID[p.Name]; ok {
			continue // Administrator and Public exist after bootstrap
		}
		policyID[p.Name] = id("policy", p.Name)
		call("POST", "/policies", map[string]any{
			"id": policyID[p.Name], "name": p.Name, "icon": p.Icon, "description": p.Description,
			"admin_access": p.AdminAccess, "app_access": p.AppAccess, "enforce_tfa": p.EnforceTFA, "ip_access": p.IPAccess,
		}, nil)
		for _, role := range p.Roles {
			call("POST", "/access", map[string]any{"role": roleID[role], "policy": policyID[p.Name]}, nil)
		}
	}
	var rows []map[string]any
	for _, p := range a.Permissions {
		for _, act := range p.Actions {
			rows = append(rows, map[string]any{
				"policy": policyID[p.Policy], "collection": p.Collection, "action": act, "fields": p.Fields,
				"permissions": p.Permissions, "validation": p.Validation, "presets": p.Presets,
			})
		}
	}
	call("POST", "/permissions", rows, nil)
	log.Printf("%-45s %5d rows", "permissions", len(rows))

	for name, u := range Identities {
		if name == "admin" {
			var me []struct{ ID string }
			call("GET", "/users?filter[email][_eq]="+u.Email+"&fields=id", nil, &me)
			call("PATCH", "/users/"+me[0].ID, map[string]any{"token": u.Token}, nil)
			continue
		}
		uid := id("user", name)
		user := map[string]any{"id": uid, "email": u.Email, "first_name": strings.ToUpper(name[:1]) + name[1:], "last_name": "Parity", "token": u.Token, "status": "active"}
		if u.Role != "" {
			user["role"] = roleID[u.Role]
			user["password"] = adminPassword
		}
		call("POST", "/users", user, nil)
		if u.Policy != "" {
			call("POST", "/access", map[string]any{"user": uid, "policy": policyID[u.Policy]}, nil)
		}
	}
	log.Printf("%-45s %5d", "users", len(Identities))
}

// ---------------------------------------------------------------- files

// seedFiles uploads small generated PNGs into each folder and returns their
// IDs by folder name.
func seedFiles() map[string][]string {
	a := readAccess()
	out := map[string][]string{}
	for _, f := range a.Folders {
		n := 6
		if f.Name == "Shop" || f.Name == "Events" {
			n = 2
		}
		for i := 0; i < n; i++ {
			fid := id("file", f.Name, i)
			upload(fid, f.ID, fmt.Sprintf("%s-%02d.png", strings.ReplaceAll(strings.ToLower(f.Name), " ", "-"), i), i)
			out[f.Name] = append(out[f.Name], fid)
		}
	}
	// Files outside any folder (not readable by Public).
	for i := 0; i < 4; i++ {
		fid := id("file", "root", i)
		upload(fid, "", fmt.Sprintf("photo-wall-%02d.png", i), 10+i)
		out["root"] = append(out["root"], fid)
	}
	log.Printf("%-45s %5d", "files", countAll(out))
	return out
}

func countAll(m map[string][]string) int {
	n := 0
	for _, v := range m {
		n += len(v)
	}
	return n
}

func upload(fid, folder, name string, shade int) {
	img := image.NewNRGBA(image.Rect(0, 0, 64+shade*8, 48+shade*4))
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			img.Set(x, y, color.NRGBA{uint8(x * 4), uint8(y * 5), uint8(shade * 20), 255})
		}
	}
	var pb bytes.Buffer
	_ = png.Encode(&pb, img)
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("id", fid)
	if folder != "" {
		_ = w.WriteField("folder", folder)
	}
	_ = w.WriteField("title", strings.TrimSuffix(name, ".png"))
	part, _ := w.CreateFormFile("file", name)
	_, _ = part.Write(pb.Bytes())
	_ = w.Close()
	req, _ := http.NewRequest("POST", *base+"/files", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		raw, _ := io.ReadAll(res.Body)
		log.Fatalf("upload %s: %d %s", name, res.StatusCode, raw)
	}
}

// ---------------------------------------------------------------- content

var langs = []string{"en-US", "id-ID"}

func seedLanguages() {
	call("POST", "/items/languages", []map[string]any{
		{"code": "en-US", "name": "English", "direction": "ltr"},
		{"code": "id-ID", "name": "Bahasa Indonesia", "direction": "ltr"},
	}, nil)
}

func pick[T any](xs []T) T { return xs[rng.IntN(len(xs))] }

func words(n int) string {
	vocab := strings.Fields("harbor garden craft workshop neighbors music river market studio lantern bicycle library kitchen theater festival volunteer orchard print archive weekend")
	out := make([]string, n)
	for i := range out {
		out[i] = pick(vocab)
	}
	s := strings.Join(out, " ")
	return strings.ToUpper(s[:1]) + s[1:]
}

func slug(s string, i int) string {
	return strings.ToLower(strings.ReplaceAll(strings.Fields(s)[0]+" "+strings.Fields(s)[len(strings.Fields(s))-1], " ", "-")) + fmt.Sprintf("-%d", i)
}

func translations(fk, parent string, mk func(lang string) map[string]any) []map[string]any {
	var rows []map[string]any
	for _, l := range langs {
		r := mk(l)
		r[fk] = parent
		r["languages_code"] = l
		rows = append(rows, r)
	}
	return rows
}

func seedClubs(files map[string][]string) {
	categories := []string{"Arts", "Sports", "Science", "Service", "Culture", "Outdoors"}
	var rows, tr []map[string]any
	for _, c := range categories {
		cid := id("clubcat", c)
		rows = append(rows, map[string]any{"id": cid, "name": c})
		tr = append(tr, translations("club_categories_id", cid, func(l string) map[string]any {
			return map[string]any{"name": c + map[string]string{"en-US": "", "id-ID": " (ID)"}[l]}
		})...)
	}
	create("club_categories", rows)
	create("club_categories_translations", tr)

	districts := []string{"North Quay", "East Market", "Old Town", "Riverside", "Hillcrest", "Westgate", "Harborside", "Lakeview", "Southbank", "Mill Lane", "Station Row", "Parkside"}
	rows = nil
	for i, d := range districts {
		rows = append(rows, map[string]any{"id": i + 1, "name": d})
	}
	create("districts", rows)

	tags := []string{"Robotics", "Volunteering", "Photography", "Running", "Chess", "Gardening", "Cycling", "Choir", "Pottery", "Coding", "Film", "Debate", "Climbing", "Knitting", "Astronomy", "Theater", "Cooking", "Birdwatching"}
	rows, tr = nil, nil
	for _, t := range tags {
		tid := id("tag", t)
		rows = append(rows, map[string]any{"id": tid, "name": t})
		tr = append(tr, translations("club_tags_id", tid, func(l string) map[string]any {
			return map[string]any{"name": t + map[string]string{"en-US": "", "id-ID": " (ID)"}[l]}
		})...)
	}
	create("club_tags", rows)
	create("club_tags_translations", tr)

	var clubs, clubTr, links []map[string]any
	for i := 0; i < 200**scale; i++ {
		cid := id("club", i)
		name := fmt.Sprintf("%s %d", words(3), i)
		club := map[string]any{"id": cid, "name": name, "code": fmt.Sprintf("CLB%03d", i), "category": id("clubcat", pick(categories)), "about": "<p>" + words(25) + "</p>", "email_handle": fmt.Sprintf("club%03d", i)}
		if i%4 != 0 {
			club["district"] = rng.IntN(len(districts)) + 1
		}
		if i%3 != 0 {
			club["logo"] = pick(files["Club Logos"])
		}
		if i%11 == 0 {
			club["email_handle"] = ""
		}
		clubs = append(clubs, club)
		clubTr = append(clubTr, translations("clubs_id", cid, func(l string) map[string]any {
			return map[string]any{"summary": "<p>[" + l + "] " + words(20) + "</p>"}
		})...)
		for _, k := range rng.Perm(len(tags))[:1+rng.IntN(3)] {
			links = append(links, map[string]any{"id": id("taglink", i, k), "club": cid, "tag": id("tag", tags[k])})
		}
	}
	create("clubs", clubs)
	create("clubs_translations", clubTr)
	create("club_tag_links", links)
}

func seedCommunity(files map[string][]string) {
	sections := []string{"announcements", "workshops", "open-day", "field-trips", "volunteering", "shop"}
	var rows, tr []map[string]any
	for i := 0; i < 65**scale; i++ {
		pid := id("post", i)
		row := map[string]any{"id": pid, "place": pick([]string{"Main Hall", "Harbor Garden", "Online"}), "cover": pick(files["News Images"])}
		if i%7 != 0 {
			row["section"] = pick(sections)
		}
		rows = append(rows, row)
		title := words(5)
		tr = append(tr, translations("news_posts_id", pid, func(l string) map[string]any {
			return map[string]any{"title": "[" + l + "] " + title, "slug": slug(title, i) + "-" + strings.ToLower(l[:2]), "summary": words(18), "body": "<p>" + words(60) + "</p>"}
		})...)
	}
	create("news_posts", rows)
	create("news_posts_translations", tr)

	rows, tr = nil, nil
	var topicIDs []string
	for i := 0; i < 5; i++ {
		tid := id("topic", i)
		topicIDs = append(topicIDs, tid)
		rows = append(rows, map[string]any{"id": tid, "name": fmt.Sprintf("Topic %d", i+1)})
		tr = append(tr, translations("help_topics_id", tid, func(l string) map[string]any {
			return map[string]any{"label": fmt.Sprintf("[%s] Topic %d", l, i+1)}
		})...)
	}
	create("help_topics", rows)
	create("help_topics_translations", tr)

	rows, tr = nil, nil
	for i := 0; i < 46**scale; i++ {
		aid := id("help", i)
		rows = append(rows, map[string]any{"id": aid, "topic": pick(topicIDs)})
		tr = append(tr, translations("help_articles_id", aid, func(l string) map[string]any {
			return map[string]any{"question": "[" + l + "] " + words(8) + "?", "answer": "<p>" + words(30) + "</p>"}
		})...)
	}
	create("help_articles", rows)
	create("help_articles_translations", tr)

	rows = nil
	for i, d := range []string{"Front Desk", "Library", "Makerspace", "Studio", "Garden", "Kitchen", "Gym", "Media Lab", "Archive", "Workshop", "Gallery"} {
		key := strings.ToLower(strings.ReplaceAll(d, " ", ""))
		row := map[string]any{"id": id("desk", d), "name": d + " desk", "desk": d, "chat_handle": "@" + key, "social": "@harbor" + key, "color": fmt.Sprintf("#%02X%02X%02X", 40+i*15, 80, 160-i*8)}
		if i%3 != 0 {
			row["phone_number"] = fmt.Sprintf("+1555000%04d", i)
		}
		rows = append(rows, row)
	}
	create("contact_desks", rows)
}

func seedVenues() {
	var buildings, contacts, rooms, tmpl []map[string]any
	for i := 0; i < 5; i++ {
		buildings = append(buildings, map[string]any{"id": id("building", i), "name": fmt.Sprintf("Building %c", 'A'+i)})
	}
	for i := 0; i < 10; i++ {
		contacts = append(contacts, map[string]any{"id": id("contact", i), "name": fmt.Sprintf("Contact %d", i), "role": pick([]string{"Venue lead", "Caretaker", "Coordinator"})})
	}
	for i := 0; i < 30**scale; i++ {
		rooms = append(rooms, map[string]any{"id": id("room", i), "code": fmt.Sprintf("R-%03d", i), "name": "Room " + words(2), "seats": 10 + rng.IntN(190), "building": id("building", rng.IntN(5)), "contact": id("contact", rng.IntN(10)), "address": fmt.Sprintf("Building %c, floor %d", 'A'+rng.IntN(4), 1+rng.IntN(4))})
	}
	for i, s := range []string{"event-reminder", "invitation-approval", "phone-verification", "room-booking", "ticket-update"} {
		tmpl = append(tmpl, map[string]any{"id": id("tmpl", s), "slug": s, "name": words(3), "body": "*[Harbor]* " + words(12) + " {{token}}", "channel": []string{"sms", "email"}[i%2]})
	}
	create("venue_buildings", buildings)
	create("venue_contacts", contacts)
	create("venue_rooms", rooms)
	create("message_templates", tmpl)
}

func seedShop(files map[string][]string) {
	channels := []string{"online", "pop-up", "front-desk", "wholesale"}
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	var cats, prods, variants, junction, bundles, bitems, coupons, refs []map[string]any
	for i, c := range []string{"T-Shirt", "Lanyard", "Totebag", "Sticker", "Hoodie", "Tumbler"} {
		cats = append(cats, map[string]any{"id": id("shopcat", c), "title": c, "icon": pick(files["Categories"]), "channel": channels[i%4]})
	}
	var variantIDs []string
	for i := 0; i < 30**scale; i++ {
		pid := id("product", i)
		name := words(2)
		row := map[string]any{"id": pid, "name": name, "slug": slug(name, i), "description": "## " + name + "\n\n" + words(30), "image": pick(files["Products"]), "available_from": start.AddDate(0, 0, i%40).Format(time.RFC3339), "channel": channels[i%4]}
		if i%5 == 0 {
			row["available_until"] = start.AddDate(0, 2, i%20).Format(time.RFC3339)
		}
		prods = append(prods, row)
		for v := 0; v < 1+rng.IntN(4); v++ {
			vid := id("variant", i, v)
			variantIDs = append(variantIDs, vid)
			variants = append(variants, map[string]any{"id": vid, "title": fmt.Sprintf("%s %s", name, []string{"S", "M", "L", "XL"}[v]), "stock": []int{-1, 0, 5, 50}[rng.IntN(4)], "product": pid, "price": 1000 + 500*rng.IntN(20), "image": pick(files["Products"])})
		}
		for _, k := range rng.Perm(6)[:1+rng.IntN(2)] {
			junction = append(junction, map[string]any{"shop_products_id": pid, "shop_categories_id": cats[k]["id"]})
		}
	}
	for i := 0; i < 5; i++ {
		bid := id("bundle", i)
		name := "Bundle " + words(2)
		bundles = append(bundles, map[string]any{"id": bid, "name": name, "slug": slug(name, i), "description": words(20), "image": pick(files["Products"]), "price": 5000 + i*1000, "list_price": 8000 + i*1000, "available_from": start.Format(time.RFC3339), "channel": channels[i%4]})
		for k := 0; k < 2+i%2; k++ {
			bitems = append(bitems, map[string]any{"id": id("bundleitem", i, k), "bundle": bid, "variant": pick(variantIDs), "quantity": 1 + k})
		}
	}
	for i := 0; i < 20; i++ {
		c := map[string]any{"id": id("coupon", i), "code": fmt.Sprintf("PARITY%02d", i), "kind": []string{"percentage", "flat"}[i%2], "uses_left": []int{-1, 10, 100}[i%3], "visible": i%3 == 0}
		if i%2 == 0 {
			c["amount"], c["cap"] = fmt.Sprintf("%d.5", 5+i), "2500"
		} else {
			c["amount"] = fmt.Sprintf("%d00", 5+i)
		}
		coupons = append(coupons, c)
	}
	for i := 0; i < 15; i++ {
		refs = append(refs, map[string]any{"id": id("referral", i), "code": fmt.Sprintf("REF%03d", i), "referrer": words(2), "MaxUses": []int{-1, 5, 20}[i%3]})
	}
	create("shop_categories", cats)
	create("shop_products", prods)
	create("shop_variants", variants)
	create("shop_products_shop_categories", junction)
	create("shop_bundles", bundles)
	create("shop_bundle_items", bitems)
	create("shop_coupons", coupons)
	create("shop_referrals", refs)
}

func seedEvents(files map[string][]string) {
	day0 := time.Date(2026, 9, 5, 9, 0, 0, 0, time.UTC)
	var sessions, groups, options, votes, photos []map[string]any
	for i := 0; i < 40; i++ {
		s := day0.Add(time.Duration(i%10)*45*time.Minute).AddDate(0, 0, i/20)
		row := map[string]any{"id": i + 1, "status": []string{"published", "published", "draft", "archived"}[i%4], "sort": i + 1, "day": []string{"day_1", "day_2"}[i/20], "stage": []string{"main", "garden", "loft"}[i%3], "title": words(2), "starts_at": s.Format("2006-01-02T15:04:05"), "ends_at": s.Add(40 * time.Minute).Format("2006-01-02T15:04:05"), "roles": []string{"performer", "host"}[:1+i%2], "description": words(15)}
		if i%2 == 0 {
			row["handle"] = fmt.Sprintf("@performer%02d", i)
			row["photo"] = pick(files["Sessions"])
		}
		sessions = append(sessions, row)
	}
	for i, g := range []string{"Best Performance", "Favourite Stall", "Best Costume"} {
		groups = append(groups, map[string]any{"id": i + 1, "name": g})
	}
	for i := 0; i < 12; i++ {
		options = append(options, map[string]any{"id": i + 1, "name": fmt.Sprintf("Option %02d", i+1), "group": 1 + i%3})
	}
	for i := 0; i < 100**scale; i++ {
		votes = append(votes, map[string]any{"option_name": fmt.Sprintf("Option %02d", 1+rng.IntN(12))})
	}
	for i := 0; i < 60; i++ {
		photos = append(photos, map[string]any{"id": id("photo", i), "status": []string{"pending", "approved", "approved", "rejected"}[i%4], "title": words(2), "caption": words(10), "photo": pick(files["root"])})
	}
	create("event_sessions", sessions)
	create("poll_groups", groups)
	create("poll_options", options)
	create("poll_votes", votes)
	create("photo_entries", photos)
}
