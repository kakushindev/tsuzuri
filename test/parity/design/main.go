// Command design builds the synthetic reference schema, Harbor Commons, on a
// fresh reference CMS instance (test/parity/compose.yaml) through its REST
// API, the way an administrator would in the app. reset.sh then exports it
// with its schema snapshot command into fixture/schema.snapshot.json.
//
// Harbor Commons is a fictional community hub: a public site with news, a
// help centre, contact desks and a club directory; venue operations; a
// merchandise shop; and an events programme with photo entries and polls.
// It exists to exercise every feature the parity corpus checks: translations,
// many-to-one, one-to-many shown as an inline table, many-to-many through a
// junction, files pinned to folders, user and date specials, presentation
// fields, an archive field, a manual sort field, JSON tags, date-only and
// timezone-less date-times, integer, UUID and string primary keys, and a
// mixed-case column name.
//
// Credentials here are local test values for a disposable instance only.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net/http"

	"tsuzuri/test/parity/paritykit"
)

var base = flag.String("url", "http://127.0.0.1:18055", "reference CMS base URL")

var token string

func main() {
	flag.Parse()
	log.SetFlags(0)
	token = login()
	for _, c := range schema() {
		call("POST", "/collections", c, nil)
	}
	for _, r := range relations {
		call("POST", "/relations", r, nil)
	}
	log.Printf("schema: %d collections, %d relations", len(schema()), len(relations))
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
		_ = json.Unmarshal(raw, &env)
		_ = json.Unmarshal(env.Data, out)
	}
}

func login() string {
	var out struct {
		AccessToken string `json:"access_token"`
	}
	call("POST", "/auth/login", map[string]any{"email": paritykit.Identities["admin"].Email, "password": "parity-admin-password"}, &out)
	if out.AccessToken == "" {
		log.Fatal("login returned no token")
	}
	return out.AccessToken
}

// ---------------------------------------------------------------- builders

type obj = map[string]any

// Folder IDs for file fields pinned to an upload folder. The seeder creates
// the folders with the same IDs (fixture/access.json).
func folder(name string) string { return paritykit.ID("folder", name) }

var relations []obj

// collection is a table-backed collection; fields get their sort order from
// their position.
func collection(name, group string, sort int, meta obj, fields ...obj) obj {
	m := obj{"group": nilIfEmpty(group), "icon": nil, "accountability": "all"}
	if sort > 0 {
		m["sort"] = sort
	}
	for k, v := range meta {
		m[k] = v
	}
	for i, f := range fields {
		fm := f["meta"].(obj)
		fm["sort"] = i + 1
	}
	return obj{"collection": name, "meta": m, "schema": obj{}, "fields": fields}
}

// group is a folder collection: metadata only, no table.
func group(name, parent string, sort int) obj {
	return obj{"collection": name, "meta": obj{"group": nilIfEmpty(parent), "sort": sort, "icon": "folder", "collapse": "open"}, "schema": nil}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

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

func uuidPK() obj {
	return field("id", "uuid", obj{"hidden": true, "readonly": true, "interface": "input", "special": []string{"uuid"}},
		obj{"is_primary_key": true, "length": 36, "has_auto_increment": false})
}

// intPK is an auto-increment integer key, the reference default for integer
// keys; seeded rows still set their IDs explicitly.
func intPK(hidden bool) obj {
	return field("id", "integer", obj{"hidden": hidden, "interface": "input"}, obj{"is_primary_key": true, "has_auto_increment": true})
}

func input(name string, required bool) obj {
	return field(name, "string", obj{"interface": "input", "required": required}, obj{})
}

func unique(name string) obj {
	return field(name, "string", obj{"interface": "input", "required": true}, obj{"is_unique": true, "is_nullable": false})
}

func integer(name string) obj { return field(name, "integer", obj{"interface": "input"}, obj{}) }

func multiline(name string) obj {
	return field(name, "text", obj{"interface": "input-multiline"}, obj{})
}

func html(name string) obj {
	return field(name, "text", obj{"interface": "input-rich-text-html", "options": obj{"toolbar": []string{"bold", "italic", "h2", "numlist", "bullist", "link"}}}, obj{})
}

func markdown(name string) obj {
	return field(name, "text", obj{"interface": "input-rich-text-md"}, obj{})
}

func boolean(name string, def bool) obj {
	return field(name, "boolean", obj{"interface": "boolean", "special": []string{"cast-boolean"}, "width": "half"}, obj{"default_value": def})
}

func timestamp(name string) obj {
	return field(name, "timestamp", obj{"interface": "datetime", "width": "half"}, obj{})
}

func dateTime(name string) obj {
	return field(name, "dateTime", obj{"interface": "datetime", "width": "half"}, obj{})
}

func tags(name string) obj {
	return field(name, "json", obj{"interface": "tags", "special": []string{"cast-json"}}, obj{})
}

func choices(name string, def any, values ...string) obj {
	var cs []obj
	for _, v := range values {
		cs = append(cs, obj{"text": v, "value": v})
	}
	return field(name, "string", obj{"interface": "select-dropdown", "options": obj{"choices": cs}, "width": "half"}, obj{"default_value": def})
}

func status(name string) obj {
	cs := []obj{{"text": "$t:published", "value": "published"}, {"text": "$t:draft", "value": "draft"}, {"text": "$t:archived", "value": "archived"}}
	return field(name, "string", obj{"interface": "select-dropdown", "display": "labels", "options": obj{"choices": cs}, "width": "full"},
		obj{"default_value": "draft", "is_nullable": false})
}

func divider(name, title string) obj {
	return field(name, "alias", obj{"interface": "presentation-divider", "special": []string{"alias", "no-data"}, "options": obj{"title": title}}, nil)
}

func dateCreated(name string) obj {
	return field(name, "timestamp", obj{"interface": "datetime", "special": []string{"date-created"}, "readonly": true, "hidden": true, "width": "half"}, obj{})
}

func dateUpdated(name string) obj {
	return field(name, "timestamp", obj{"interface": "datetime", "special": []string{"date-updated"}, "readonly": true, "hidden": true, "width": "half"}, obj{})
}

func userCreated(coll, name string, specials ...string) obj {
	relations = append(relations, obj{"collection": coll, "field": name, "related_collection": "directus_users", "schema": obj{}})
	return field(name, "uuid", obj{"interface": "select-dropdown-m2o", "special": append(specials, "user-created"), "readonly": true, "hidden": true,
		"options": obj{"template": "{{first_name}}"}, "width": "half"}, obj{})
}

func userUpdated(coll, name string) obj {
	relations = append(relations, obj{"collection": coll, "field": name, "related_collection": "directus_users", "schema": obj{}})
	return field(name, "uuid", obj{"interface": "select-dropdown-m2o", "special": []string{"user-updated"}, "readonly": true, "hidden": true, "width": "half"}, obj{})
}

func m2o(coll, name, typ, related, template string, onDelete string) obj {
	relations = append(relations, obj{"collection": coll, "field": name, "related_collection": related, "schema": obj{"on_delete": onDelete}})
	return field(name, typ, obj{"interface": "select-dropdown-m2o", "special": []string{"m2o"}, "options": obj{"template": template},
		"display": "related-values", "display_options": obj{"template": template}}, obj{})
}

func image(coll, name, folderName string, required bool) obj {
	relations = append(relations, obj{"collection": coll, "field": name, "related_collection": "directus_files", "schema": obj{"on_delete": "SET NULL"}})
	opts := obj{}
	if folderName != "" {
		opts["folder"] = folder(folderName)
	}
	return field(name, "uuid", obj{"interface": "file-image", "special": []string{"file"}, "options": opts, "required": required}, obj{})
}

// notNull makes the column NOT NULL. The reference CMS enforces that on API writes
// (meta.required only applies in the app).
func notNull(f obj) obj {
	f["schema"].(obj)["is_nullable"] = false
	f["meta"].(obj)["required"] = true
	return f
}

// o2m adds the alias on the one side; the many side's m2o relation carries
// one_field. layout "table" shows the related rows as an inline table.
func o2m(name string, fields []string, sortField, sortDir, template string) obj {
	opts := obj{"template": template, "enableLink": true}
	if fields != nil {
		opts["layout"] = "table"
		opts["fields"] = fields
		opts["sort"] = sortField
		opts["sortDirection"] = sortDir
	}
	return field(name, "alias", obj{"interface": "list-o2m", "special": []string{"o2m"}, "options": opts,
		"display": "related-values", "display_options": obj{"template": template}}, nil)
}

// oneField sets the alias on the many-to-one relation added for many.field.
func oneField(many, fieldName, alias string) {
	for _, r := range relations {
		if r["collection"] == many && r["field"] == fieldName {
			r["meta"] = obj{"one_field": alias}
			return
		}
	}
	log.Fatalf("no relation %s.%s", many, fieldName)
}

// translations adds the alias, the <coll>_translations collection and its
// two relations.
func translations(coll string, fields ...obj) (alias obj, table obj) {
	tr := coll + "_translations"
	fk := coll + "_id"
	all := append([]obj{intPK(true),
		field(fk, "uuid", obj{"hidden": true}, obj{}),
		field("languages_code", "string", obj{"hidden": true}, obj{}),
	}, fields...)
	table = collection(tr, "", 0, obj{"hidden": true}, all...)
	relations = append(relations,
		obj{"collection": tr, "field": fk, "related_collection": coll, "meta": obj{"one_field": "translations", "junction_field": "languages_code"}, "schema": obj{"on_delete": "SET NULL"}},
		obj{"collection": tr, "field": "languages_code", "related_collection": "languages", "meta": obj{"junction_field": fk}, "schema": obj{"on_delete": "SET NULL"}},
	)
	alias = field("translations", "alias", obj{"interface": "translations", "special": []string{"translations"},
		"options": obj{"defaultOpenSplitView": true, "languageField": "name"}}, nil)
	return alias, table
}

// m2m adds the alias, the junction collection and its two relations.
func m2m(coll, name, related, template, group string, sort int) (alias obj, junction obj) {
	j := coll + "_" + related
	a, b := coll+"_id", related+"_id"
	junction = collection(j, group, sort, obj{"hidden": true}, intPK(true),
		field(a, "uuid", obj{"hidden": true}, obj{}), field(b, "uuid", obj{"hidden": true}, obj{}))
	relations = append(relations,
		obj{"collection": j, "field": a, "related_collection": coll, "meta": obj{"one_field": name, "junction_field": b}, "schema": obj{"on_delete": "SET NULL"}},
		obj{"collection": j, "field": b, "related_collection": related, "meta": obj{"junction_field": a}, "schema": obj{"on_delete": "SET NULL"}},
	)
	alias = field(name, "alias", obj{"interface": "list-m2m", "special": []string{"m2m"}, "required": true,
		"display": "related-values", "display_options": obj{"template": "{{" + b + "." + template + "}}"}}, nil)
	return alias, junction
}

// ---------------------------------------------------------------- schema

var built []obj

// schema returns every collection in creation order (relations are added
// as a side effect the first time).
func schema() []obj {
	if built != nil {
		return built
	}
	langs := collection("languages", "", 4, obj{"icon": "translate"},
		field("code", "string", obj{"interface": "input"}, obj{"is_primary_key": true, "length": 16}),
		input("name", true),
		choices("direction", "ltr", "ltr", "rtl"))

	// Community site: news, help centre, contact desks, club directory.
	newsTr, newsTrTable := translations("news_posts", input("title", true), unique("slug"), multiline("summary"), html("body"))
	news := collection("news_posts", "Community_Site", 2, obj{"icon": "newspaper", "display_template": "{{translations.title}}"},
		uuidPK(), input("place", false), image("news_posts", "cover", "News Images", true),
		field("created_at", "timestamp", obj{"interface": "datetime", "special": []string{"date-created"}, "readonly": true, "hidden": true}, obj{}),
		userCreated("news_posts", "author", "m2o"),
		divider("divider-story", "Story"), newsTr, divider("divider-filing", "Filing"),
		choices("section", nil, "announcements", "workshops", "open-day", "field-trips", "volunteering", "shop"))
	desks := collection("contact_desks", "Community_Site", 1, obj{"icon": "support_agent"},
		uuidPK(), input("name", true), input("desk", true), input("chat_handle", false), input("phone_number", false), input("social", false),
		field("color", "string", obj{"interface": "select-color", "width": "half"}, obj{}))

	topicTr, topicTrTable := translations("help_topics", input("label", true))
	topics := collection("help_topics", "Help_Center", 2, obj{"icon": "category"}, uuidPK(), input("name", true), topicTr)
	articleTr, articleTrTable := translations("help_articles", input("question", true), html("answer"))
	articles := collection("help_articles", "Help_Center", 1, obj{"icon": "help"}, uuidPK(), articleTr,
		m2o("help_articles", "topic", "uuid", "help_topics", "{{name}}", "SET NULL"))

	catTr, catTrTable := translations("club_categories", input("name", true))
	clubCats := collection("club_categories", "Club_Directory", 5, nil, uuidPK(), input("name", true), catTr)
	districts := collection("districts", "Club_Directory", 2, obj{"icon": "map"}, intPK(false), input("name", true))
	tagTr, tagTrTable := translations("club_tags", input("name", true))
	clubTags := collection("club_tags", "Club_Directory", 3, obj{"icon": "sell"}, uuidPK(), input("name", true), tagTr)
	clubTr, clubTrTable := translations("clubs", html("summary"))
	clubs := collection("clubs", "Club_Directory", 1, obj{"icon": "groups", "display_template": "{{name}}"},
		uuidPK(), input("name", true),
		notNull(m2o("clubs", "category", "uuid", "club_categories", "{{name}}", "RESTRICT")),
		m2o("clubs", "district", "integer", "districts", "{{name}}", "SET NULL"),
		o2m("tags", nil, "", "", "{{tag.name}}"),
		html("about"), image("clubs", "logo", "Club Logos", false), input("code", true), input("email_handle", false), clubTr)
	tagLinks := collection("club_tag_links", "Club_Directory", 4, nil, uuidPK(),
		m2o("club_tag_links", "tag", "uuid", "club_tags", "{{name}}", "CASCADE"),
		m2o("club_tag_links", "club", "uuid", "clubs", "{{name}}", "CASCADE"))
	oneField("club_tag_links", "club", "tags")

	// Operations: message templates and venues.
	templates := collection("message_templates", "Operations", 1, obj{"icon": "sms"},
		uuidPK(), unique("slug"), input("name", true), multiline("body"), divider("divider-delivery", "Delivery"), divider("divider-notes", "Notes"),
		choices("channel", "sms", "sms", "email"))
	buildings := collection("venue_buildings", "Venues", 3, nil, uuidPK(), input("name", true))
	contacts := collection("venue_contacts", "Venues", 2, nil, uuidPK(), input("role", false), input("name", true))
	rooms := collection("venue_rooms", "Venues", 1, obj{"icon": "meeting_room", "display_template": "{{code}} {{name}}"},
		uuidPK(), unique("code"), input("name", true), integer("seats"),
		m2o("venue_rooms", "building", "uuid", "venue_buildings", "{{name}}", "SET NULL"),
		m2o("venue_rooms", "contact", "uuid", "venue_contacts", "{{name}}", "SET NULL"),
		input("address", false))

	// Shop.
	shopCats := collection("shop_categories", "Shop", 1, obj{"icon": "category"},
		uuidPK(), userCreated("shop_categories", "user_created"), dateCreated("date_created"),
		input("title", true), image("shop_categories", "icon", "Categories", false), divider("divider-listing", "Listing"),
		choices("channel", nil, "online", "pop-up", "front-desk", "wholesale"))
	catAlias, junction := m2m("shop_products", "categories", "shop_categories", "title", "Shop", 8)
	products := collection("shop_products", "Shop", 3, obj{"icon": "inventory_2", "display_template": "{{name}}"},
		uuidPK(), userCreated("shop_products", "user_created"), dateCreated("date_created"),
		input("name", true), unique("slug"), markdown("description"), catAlias, image("shop_products", "image", "Products", true),
		o2m("variants", []string{"title", "price", "stock"}, "price", "-", "{{title}}"),
		timestamp("available_until"), timestamp("available_from"),
		choices("channel", nil, "online", "pop-up", "front-desk", "wholesale"))
	variants := collection("shop_variants", "Shop", 2, obj{"display_template": "{{title}}"},
		uuidPK(), userCreated("shop_variants", "user_created"), dateCreated("date_created"), divider("divider-pricing", "Pricing"),
		input("title", true), integer("stock"), m2o("shop_variants", "product", "uuid", "shop_products", "{{name}}", "SET NULL"),
		integer("price"), image("shop_variants", "image", "Products", false))
	oneField("shop_variants", "product", "variants")
	bundles := collection("shop_bundles", "Shop", 5, obj{"display_template": "{{name}}"},
		uuidPK(), userCreated("shop_bundles", "user_created"), dateCreated("date_created"),
		input("name", true), markdown("description"), image("shop_bundles", "image", "Products", false), unique("slug"),
		integer("price"), integer("list_price"), timestamp("available_from"), timestamp("available_until"),
		o2m("items", nil, "", "", "{{quantity}} × {{variant.title}}"),
		choices("channel", nil, "online", "pop-up", "front-desk", "wholesale"))
	bundleItems := collection("shop_bundle_items", "Shop", 4, nil,
		uuidPK(), userCreated("shop_bundle_items", "user_created"), dateCreated("date_created"),
		m2o("shop_bundle_items", "bundle", "uuid", "shop_bundles", "{{name}}", "CASCADE"),
		m2o("shop_bundle_items", "variant", "uuid", "shop_variants", "{{title}}", "SET NULL"),
		integer("quantity"))
	oneField("shop_bundle_items", "bundle", "items")
	coupons := collection("shop_coupons", "Shop", 6, obj{"icon": "confirmation_number", "display_template": "{{code}}"},
		uuidPK(), userCreated("shop_coupons", "user_created"), dateCreated("date_created"),
		unique("code"), choices("kind", "percentage", "percentage", "flat"),
		field("amount", "string", obj{"interface": "input", "required": true, "validation": obj{"_and": []obj{{"amount": obj{"_regex": "^[0-9]+(\\.[0-9]+)?$"}}}},
			"validation_message": "Use a number"}, obj{}),
		integer("uses_left"), input("cap", false), boolean("visible", true))
	referrals := collection("shop_referrals", "Shop", 7, nil,
		uuidPK(), userCreated("shop_referrals", "user_created"), dateCreated("date_created"),
		unique("code"), input("referrer", false), integer("MaxUses"))

	// Events: sessions with archive and manual sort, photo entries, polls.
	sessions := collection("event_sessions", "", 0, obj{"icon": "event", "archive_field": "status", "archive_value": "archived", "unarchive_value": "draft", "sort_field": "sort"},
		intPK(false), status("status"), field("sort", "integer", obj{"interface": "input", "hidden": true}, obj{}),
		userCreated("event_sessions", "user_created"), dateCreated("date_created"), userUpdated("event_sessions", "user_updated"), dateUpdated("date_updated"),
		choices("day", nil, "day_1", "day_2"), choices("stage", nil, "main", "garden", "loft"),
		input("title", true), dateTime("starts_at"), dateTime("ends_at"), input("handle", false), tags("roles"), multiline("description"),
		image("event_sessions", "photo", "Sessions", false))
	photos := collection("photo_entries", "", 0, obj{"icon": "photo_camera"},
		uuidPK(), choices("status", "pending", "pending", "approved", "rejected"), dateCreated("date_created"), dateUpdated("date_updated"),
		input("title", true), multiline("caption"), image("photo_entries", "photo", "", true))
	pollGroups := collection("poll_groups", "", 0, nil, intPK(false), input("name", true))
	pollOptions := collection("poll_options", "", 0, nil, intPK(false), input("name", true),
		m2o("poll_options", "group", "integer", "poll_groups", "{{name}}", "SET NULL"))
	pollVotes := collection("poll_votes", "", 0, nil, intPK(true), input("option_name", true), dateCreated("date_created"))

	built = []obj{
		langs,
		group("Community_Site", "", 1), group("Operations", "", 2), group("Shop", "", 3),
		group("Help_Center", "Community_Site", 3), group("Club_Directory", "Community_Site", 4), group("Venues", "Operations", 2),
		desks, news, newsTrTable,
		topics, topicTrTable, articles, articleTrTable,
		districts, clubCats, catTrTable, clubTags, tagTrTable, clubs, clubTrTable, tagLinks,
		templates, buildings, contacts, rooms,
		shopCats, products, variants, junction, bundles, bundleItems, coupons, referrals,
		sessions, photos, pollGroups, pollOptions, pollVotes,
	}
	return built
}
