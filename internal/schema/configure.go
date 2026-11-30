package schema

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Adoption is what Configure did for one table.
type Adoption struct {
	Collection string         `json:"collection"`
	Fields     []AdoptedField `json:"fields"`
	Relations  []string       `json:"relations,omitempty"`
	Notes      []string       `json:"notes,omitempty"`
}

// AdoptedField describes one column's field.
type AdoptedField struct {
	Field       string `json:"field"`
	Type        string `json:"type"`
	Interface   string `json:"interface,omitempty"`
	Unsupported string `json:"unsupported,omitempty"` // reason; the field is read-only
}

// keyTypes are the primary key types a collection can use.
var keyTypes = []string{"uuid", "integer", "bigInteger", "string"}

// Configure turns existing public tables into collections without changing
// them (MOD-4): metadata only, derived from the catalog. Foreign keys become
// relations when their target is a collection (or is configured in the same
// call, or is a tsuzuri_ system table). It refuses tables it can't support,
// with the reason, and never runs DDL. The caller commits tx.
func Configure(ctx context.Context, tx pgx.Tx, tables []string, opts Options) ([]Adoption, Plan, error) {
	if len(tables) == 0 {
		return nil, Plan{}, fmt.Errorf("no tables given")
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE public.tsuzuri_collections IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return nil, Plan{}, err
	}
	cur, drift, err := Read(ctx, tx)
	if err != nil {
		return nil, Plan{}, err
	}
	if len(drift) > 0 {
		return nil, Plan{}, fmt.Errorf("resolve schema drift before configuring tables: %+v", drift)
	}
	cat, err := loadCatalog(ctx, tx)
	if err != nil {
		return nil, Plan{}, err
	}
	configured := map[string]bool{}
	for _, c := range cur.Collections {
		configured[c.Collection] = true
	}
	batch := map[string]bool{}
	var problems []string
	for _, t := range tables {
		switch cols, ok := cat.tables[t]; {
		case batch[t]:
			problems = append(problems, t+": listed twice")
		case reserved(t):
			problems = append(problems, t+": reserved system table")
		case !ok:
			problems = append(problems, t+": no such table in public")
		case configured[t]:
			problems = append(problems, t+": already a collection")
		case !collectionName.MatchString(t):
			problems = append(problems, t+": name isn't a valid collection name")
		default:
			if why := keyProblem(cols); why != "" {
				problems = append(problems, t+": "+why)
			}
		}
		batch[t] = true
	}
	if len(problems) > 0 {
		return nil, Plan{}, fmt.Errorf("can't configure: %s", strings.Join(problems, "; "))
	}

	want := *cur
	want.Collections = slices.Clone(cur.Collections)
	want.Fields = slices.Clone(cur.Fields)
	want.Relations = slices.Clone(cur.Relations)
	var report []Adoption
	sorted := slices.Clone(tables)
	sort.Strings(sorted)
	for _, t := range sorted {
		a := Adoption{Collection: t}
		want.Collections = append(want.Collections, Collection{
			Collection: t,
			Meta:       &CollectionMeta{Collection: t, ArchiveAppFilter: true, Collapse: "open", Accountability: ptr("all")},
			Schema:     &CollectionSchema{Name: t},
		})
		for i, col := range cat.tables[t] {
			typ := typeFromCatalog(col.DataType, nil)
			isRelation := col.FKName != nil && (configured[*col.FKTable] || batch[*col.FKTable] || strings.HasPrefix(*col.FKTable, "tsuzuri_"))
			m := &FieldMeta{Collection: t, Field: col.Name, Sort: ptr(i + 1), Width: ptr("full"), Searchable: true,
				Required: !col.Nullable && col.Default == nil && !col.PrimaryKey && !col.Generated && !col.Identity}
			af := AdoptedField{Field: col.Name, Type: typ}
			switch {
			case typ == "unknown":
				m.Readonly = true
				af.Unsupported = fmt.Sprintf("PostgreSQL type %s isn't supported; the field is read-only", col.DataType)
			case col.Generated:
				m.Readonly = true
				af.Interface = interfaceFor(typ)
			case isRelation:
				m.Special = []string{"m2o"}
				af.Interface = "select-dropdown-m2o"
			default:
				af.Interface = interfaceFor(typ)
			}
			if col.PrimaryKey {
				m.Readonly = col.Identity || (col.Default != nil && strings.HasPrefix(*col.Default, "nextval("))
			}
			if af.Interface != "" {
				m.Interface = ptr(af.Interface)
			}
			want.Fields = append(want.Fields, Field{Collection: t, Field: col.Name, Type: typ, Meta: m, Schema: col.schema()})
			a.Fields = append(a.Fields, af)
			if isRelation {
				target := *col.FKTable
				want.Relations = append(want.Relations, Relation{Collection: t, Field: col.Name, RelatedCollection: &target,
					Meta:   &RelationMeta{ManyCollection: t, ManyField: col.Name, OneCollection: &target, OneDeselectAction: "nullify"},
					Schema: relationSchema(col)})
				a.Relations = append(a.Relations, col.Name+" → "+target)
			} else if col.FKName != nil {
				a.Notes = append(a.Notes, fmt.Sprintf("%s references %s, which isn't a collection; configure it too to get a relation", col.Name, *col.FKTable))
			}
		}
		report = append(report, a)
	}
	if opts.Origin == "" {
		opts.Origin = "cli"
	}
	plan, err := Apply(ctx, tx, &want, Options{Origin: opts.Origin, Adopt: true})
	if err != nil {
		return report, plan, err
	}
	for _, s := range plan.Steps {
		if len(s.SQL) > 0 {
			return report, plan, fmt.Errorf("configure would change table %s (%s); refusing", s.Collection, s.Kind)
		}
	}
	return report, plan, nil
}

func keyProblem(cols []*column) string {
	var pks []*column
	for _, c := range cols {
		if c.PrimaryKey {
			pks = append(pks, c)
		}
	}
	if len(pks) != 1 {
		return "needs a single-column primary key"
	}
	if t := typeFromCatalog(pks[0].DataType, nil); !slices.Contains(keyTypes, t) {
		return fmt.Sprintf("primary key type %s isn't supported (use uuid, integer, bigint or varchar)", pks[0].DataType)
	}
	return ""
}

func interfaceFor(typ string) string {
	switch typ {
	case "string", "integer", "bigInteger", "float", "decimal", "uuid":
		return "input"
	case "text":
		return "input-multiline"
	case "boolean":
		return "boolean"
	case "date", "time", "dateTime", "timestamp":
		return "datetime"
	case "json":
		return "input-code"
	case "geometry":
		return "map"
	}
	return ""
}

func ptr[T any](v T) *T { return &v }
