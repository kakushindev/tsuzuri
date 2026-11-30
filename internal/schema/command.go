package schema

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const usage = "usage: tsuzuri schema snapshot | schema diff FILE | schema apply FILE [--force] [--dry-run] | schema unconfigured | schema configure TABLE..."

// IsSnapshotFile reports whether path holds a schema snapshot (as opposed to
// a v1 enrollment document), so `schema apply` can route between them while
// v1 enrollment still exists.
func IsSnapshotFile(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) != nil {
		return false
	}
	if d, ok := probe["data"]; ok {
		_ = json.Unmarshal(d, &probe)
	}
	_, c := probe["collections"]
	_, f := probe["fields"]
	_, v := probe["version"]
	return c && f && v
}

// Command runs the operator schema commands with the owner credential.
func Command(ctx context.Context, pool *pgxpool.Pool, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	switch args[0] {
	case "snapshot":
		if len(args) != 1 {
			return errors.New(usage)
		}
		s, drift, err := Read(ctx, pool)
		if err != nil {
			return err
		}
		reportDrift(errOut, drift)
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(s)
	case "configure":
		if len(args) < 2 {
			return errors.New(usage)
		}
		var report []Adoption
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var err error
			report, _, err = Configure(ctx, tx, args[1:], Options{Origin: "cli"})
			return err
		})
		if err != nil {
			return err
		}
		for _, a := range report {
			fmt.Fprintf(out, "configured %s (%d fields)\n", a.Collection, len(a.Fields))
			for _, f := range a.Fields {
				if f.Unsupported != "" {
					fmt.Fprintf(out, "  ! %s: %s\n", f.Field, f.Unsupported)
				}
			}
			for _, r := range a.Relations {
				fmt.Fprintf(out, "  relation %s\n", r)
			}
			for _, n := range a.Notes {
				fmt.Fprintf(out, "  note: %s\n", n)
			}
		}
		return nil
	case "unconfigured":
		names, err := Unconfigured(ctx, pool)
		if err != nil {
			return err
		}
		for _, n := range names {
			fmt.Fprintln(out, n)
		}
		return nil
	case "diff", "apply":
		if len(args) < 2 {
			return errors.New(usage)
		}
		force, dry := false, args[0] == "diff"
		for _, a := range args[2:] {
			switch a {
			case "--force":
				force = true
			case "--dry-run":
				dry = true
			default:
				return errors.New(usage)
			}
		}
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		want, err := Parse(raw)
		if err != nil {
			return err
		}
		var plan Plan
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var err error
			plan, err = Apply(ctx, tx, want, Options{Force: force || dry, Origin: "cli"})
			if err == nil && dry {
				return errDryRun
			}
			return err
		})
		if errors.Is(err, errDryRun) {
			err = nil
		}
		printPlan(out, plan, dry)
		return err
	}
	return errors.New(usage)
}

var errDryRun = errors.New("dry run")

func printPlan(out io.Writer, p Plan, dry bool) {
	var b bytes.Buffer
	verb := "applied"
	if dry {
		verb = "planned (not applied)"
	}
	ddl, meta := 0, 0
	for _, s := range p.Steps {
		if len(s.SQL) > 0 {
			ddl++
		} else {
			meta++
		}
		mark := " "
		if s.Destructive {
			mark = "!"
		}
		target := s.Collection
		if s.Field != "" {
			target += "." + s.Field
		}
		fmt.Fprintf(&b, "%s %-22s %s %s\n", mark, s.Kind, target, s.Detail)
		for _, stmt := range s.SQL {
			fmt.Fprintf(&b, "      %s;\n", stmt)
		}
	}
	fmt.Fprintf(&b, "%d schema steps, %d metadata steps %s. Steps marked ! can lose data and need --force.\n", ddl, meta, verb)
	_, _ = out.Write(b.Bytes())
}

func reportDrift(w io.Writer, drift []Drift) {
	for _, d := range drift {
		target := d.Collection
		if d.Field != "" {
			target += "." + d.Field
		}
		fmt.Fprintf(w, "drift: %s: %s\n", target, d.Problem)
	}
}

// Managed reports whether the connected role may change the schema: it needs
// CREATE on public (PRD §5 "managed" mode). In "locked" mode the runtime role
// has DML only and schema changes go through this CLI with the owner role.
func Managed(ctx context.Context, db DB) (bool, error) {
	var ok bool
	err := db.QueryRow(ctx, `SELECT has_schema_privilege(current_user, 'public', 'CREATE')
		AND has_table_privilege(current_user, 'public.tsuzuri_fields', 'INSERT')`).Scan(&ok)
	return ok, err
}
