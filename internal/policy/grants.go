package policy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/doug-martin/goqu/v9"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/database"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
)

var (
	ErrNotFound  = errors.New("collection not found")
	ErrForbidden = errors.New("forbidden")
)

// Grant is the effective access of one principal to one collection. Read and
// Write contain only fields that are actually visible: relation fields whose
// target (or its primary key) is unreadable have been removed. Every read,
// count and total of this collection must apply Rows.
type Grant struct {
	Read, Write map[string]bool
	Rows        []Predicate
	Publish     bool
}

type resolved struct {
	model enrollment.Model
	grant Grant
}

// Grants is one principal's policy snapshot. It is built per request and
// never cached, so revocation takes effect on the next request.
type Grants struct {
	collections map[string]*resolved
	names       []string // byte order
}

// Load reads the principal's policies and resolves every collection they can
// read in one read-only snapshot. Drift or an inconsistent policy in any of
// them fails the whole load.
func Load(ctx context.Context, pool *pgxpool.Pool, p identity.Principal) (Grants, error) {
	var g Grants
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		g, err = LoadTx(ctx, tx, p)
		return err
	})
	if err != nil {
		return Grants{}, err
	}
	return g, nil
}

// LoadTx is Load inside the caller's REPEATABLE READ transaction, so the
// policy snapshot and subsequent content reads see the same data. It sets a
// catalog-only search_path for the rest of the transaction.
func LoadTx(ctx context.Context, tx pgx.Tx, p identity.Principal) (Grants, error) {
	role := p.PolicyRole()
	if !validRole(role) {
		return Grants{}, errors.New("principal has no valid policy role")
	}
	if _, err := tx.Exec(ctx, catalogPath); err != nil {
		return Grants{}, err
	}
	query, args, buildErr := database.Dialect.From(database.CMS(database.Policies)).
		Select("collection", "definition").Where(goqu.C("role").Eq(role)).
		Order(goqu.C("collection").Asc()).Limit(maxCollections + 1).Prepared(true).ToSQL()
	if buildErr != nil {
		return Grants{}, buildErr
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return Grants{}, err
	}
	defs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (definition, error) {
		var collection string
		var data []byte
		if err := row.Scan(&collection, &data); err != nil {
			return definition{}, err
		}
		def, err := decodeDefinition(data)
		if err == nil && (def.Role != role || def.Collection != collection) {
			err = errors.New("invalid stored policy")
		}
		return def, err
	})
	if err != nil {
		return Grants{}, err
	}
	if len(defs) > maxCollections {
		return Grants{}, errors.New("collection limit exceeded")
	}
	defs = scoped(defs, p.TokenCollections)
	names := make([]string, len(defs))
	for i := range defs {
		names[i] = defs[i].Collection
	}
	models, err := enrollment.Resolve(ctx, tx, names)
	if err != nil {
		return Grants{}, err
	}
	return build(models, defs, p.ReadOnly())
}

// scoped keeps only policies inside a token's collection scope. nil means
// unrestricted; any other value (even empty) is a scope.
func scoped(defs []definition, collections []string) []definition {
	if collections == nil {
		return defs
	}
	return slices.DeleteFunc(defs, func(d definition) bool { return !slices.Contains(collections, d.Collection) })
}

// build combines resolved models with their policies. defs and models must
// name the same collections.
func build(models []enrollment.Model, defs []definition, readOnly bool) (Grants, error) {
	g := Grants{collections: make(map[string]*resolved, len(models)), names: make([]string, 0, len(models))}
	byName := make(map[string]*definition, len(defs))
	for i := range defs {
		byName[defs[i].Collection] = &defs[i]
	}
	if len(byName) != len(models) {
		return Grants{}, errors.New("policies and enrollments disagree")
	}
	for _, m := range models {
		def := byName[m.Name]
		if def == nil {
			return Grants{}, errors.New("policies and enrollments disagree")
		}
		if err := def.check(&m); err != nil {
			return Grants{}, fmt.Errorf("%s policy for %q: %w", def.Role, m.Name, err)
		}
		r := &resolved{model: m, grant: Grant{Read: set(def.Read.Fields), Write: map[string]bool{}, Rows: def.Read.Rows}}
		if !readOnly {
			if def.Write != nil {
				r.grant.Write = set(def.Write.Fields)
			}
			r.grant.Publish = def.Publish
		}
		g.collections[m.Name] = r
		g.names = append(g.names, m.Name)
	}
	slices.Sort(g.names)
	g.restrictRelations()
	return g, nil
}

func set(fields []string) map[string]bool {
	s := make(map[string]bool, len(fields))
	for _, f := range fields {
		s[f] = true
	}
	return s
}

// Foreign keys are never exposed as scalar fallbacks. A relation (FK or
// junction) is visible only if its target collection is readable and the
// target's primary key is readable. A FK-valued primary key may itself refer
// to a hidden collection, so propagate denials through that chain first.
func (g *Grants) restrictRelations() {
	identities := make(map[string]string, len(g.collections)) // collection -> PK target ("" for scalar PK)
	for name, r := range g.collections {
		pk, ok := r.model.Field(r.model.PrimaryKey)
		if !ok || !r.grant.Read[pk.Name] {
			continue
		}
		if pk.Relation {
			if pk.TargetCollection == "" {
				continue
			}
			identities[name] = pk.TargetCollection
		} else {
			identities[name] = ""
		}
	}
	for changed := true; changed; {
		changed = false
		for name, dep := range identities {
			if _, ok := identities[dep]; dep != "" && !ok {
				delete(identities, name)
				changed = true
			}
		}
	}
	for _, r := range g.collections {
		for _, f := range r.model.Fields {
			if !f.Relation {
				continue
			}
			if _, ok := identities[f.TargetCollection]; f.TargetCollection == "" || !ok {
				delete(r.grant.Read, f.Name)
				delete(r.grant.Write, f.Name)
			}
		}
	}
}

// Collection returns a copy of the principal's grant for a readable collection.
func (g Grants) Collection(name string) (Grant, bool) {
	r := g.collections[name]
	if r == nil {
		return Grant{}, false
	}
	return Grant{Read: maps.Clone(r.grant.Read), Write: maps.Clone(r.grant.Write), Rows: slices.Clone(r.grant.Rows), Publish: r.grant.Publish}, true
}

// Model returns a copy of the resolved model of a readable collection. It
// includes unreadable fields; callers must consult the Grant.
func (g Grants) Model(name string) (enrollment.Model, bool) {
	r := g.collections[name]
	if r == nil {
		return enrollment.Model{}, false
	}
	m := r.model
	m.Fields = slices.Clone(m.Fields)
	return m, true
}

// Schema projects only what the principal may read, in configured field order.
func (g Grants) Schema() enrollment.Schema {
	s := enrollment.Schema{Collections: make([]enrollment.Collection, 0, len(g.names))}
	for _, name := range g.names {
		r := g.collections[name]
		c := enrollment.Collection{Name: r.model.Name, Label: r.model.Label, Editorial: r.model.Editorial, Publish: r.grant.Publish, Fields: make([]enrollment.Field, 0, len(r.grant.Read))}
		if r.grant.Read[r.model.PrimaryKey] {
			c.PrimaryKey = r.model.PrimaryKey
		}
		for _, mf := range r.model.Fields {
			if !r.grant.Read[mf.Name] {
				continue
			}
			f := mf.Field
			f.Writable = r.grant.Write[mf.Name]
			c.Fields = append(c.Fields, f)
		}
		s.Collections = append(s.Collections, c)
	}
	return s
}

// Query names every field a request touches. Sort entries may carry a
// leading "-" for descending order.
type Query struct {
	Collection                   string
	Fields, Filter, Sort, Expand []string
	Count                        bool
}

// Check authorizes a query shape. It does not apply row predicates: callers
// must always add Grant.Rows to item reads, counts and totals.
func (g Grants) Check(q Query) error {
	r := g.collections[q.Collection]
	if r == nil {
		return ErrNotFound
	}
	for _, list := range [][]string{q.Fields, q.Filter} {
		for _, f := range list {
			if !r.grant.Read[f] {
				return ErrForbidden
			}
		}
	}
	for _, f := range q.Sort {
		if !r.grant.Read[strings.TrimPrefix(f, "-")] {
			return ErrForbidden
		}
	}
	for _, name := range q.Expand {
		f, ok := r.model.Field(name)
		if !ok || !f.Relation || !r.grant.Read[name] {
			return ErrForbidden
		}
		t := g.collections[f.TargetCollection]
		if t == nil || !t.grant.Read[t.model.PrimaryKey] {
			return ErrForbidden
		}
	}
	return nil
}

// Mention pg_temp explicitly so temporary relations cannot shadow catalogs.
const catalogPath = `SET LOCAL search_path TO pg_catalog, pg_temp`
