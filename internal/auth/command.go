package auth

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const usage = "usage: tsuzuri auth bootstrap EMAIL | auth set-password EMAIL | auth unlock EMAIL | auth enable-local | auth disable-local | auth provider list | auth provider set FILE | auth provider enable|disable|remove KEY (passwords and client secrets are read from standard input)"

// Command runs the break-glass operator commands with the owner credential.
// They work with the API stopped.
func Command(ctx context.Context, pool *pgxpool.Pool, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	s := &Service{DB: pool}
	if key := os.Getenv("TSUZURI_SECRET_KEY"); key != "" {
		box, err := NewBox(key)
		if err != nil {
			return err
		}
		s.Box = box
	}
	readPassword := func() (string, error) {
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	switch {
	case args[0] == "bootstrap" && len(args) == 2:
		pw, err := readPassword()
		if err != nil {
			return err
		}
		id, err := s.Bootstrap(ctx, args[1], pw)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "created administrator %s (%s)\n", NormalizeEmail(args[1]), id)
	case args[0] == "set-password" && len(args) == 2:
		pw, err := readPassword()
		if err != nil {
			return err
		}
		if err := s.SetPassword(ctx, args[1], pw); err != nil {
			return err
		}
		fmt.Fprintln(out, "password updated")
	case args[0] == "unlock" && len(args) == 2:
		if err := s.Unlock(ctx, args[1]); err != nil {
			return err
		}
		fmt.Fprintln(out, "user unlocked")
	case args[0] == "enable-local" && len(args) == 1:
		if err := s.EnableLocal(ctx); err != nil {
			return err
		}
		fmt.Fprintln(out, "email and password sign-in enabled")
	case args[0] == "disable-local" && len(args) == 1:
		if err := s.SetLocalEnabled(ctx, false); err != nil {
			return err
		}
		fmt.Fprintln(out, "email and password sign-in disabled")
	case args[0] == "provider" && len(args) == 2 && args[1] == "list":
		list, err := s.ListProviders(ctx)
		if err != nil {
			return err
		}
		for _, p := range list {
			state := "disabled"
			if p.Enabled {
				state = "enabled"
			}
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", p.Key, state, p.Label, p.IssuerURL)
		}
	case args[0] == "provider" && len(args) == 3 && args[1] == "set":
		raw, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		var p Provider
		if err := json.Unmarshal(raw, &p); err != nil {
			return fmt.Errorf("%s: %w", args[2], err)
		}
		if p.Key == "" || p.Label == "" || p.IssuerURL == "" || p.ClientID == "" {
			return errors.New("provider needs key, label, issuer_url and client_id")
		}
		if p.ClientSecret == "" { // keep secrets out of files: one line of stdin, empty keeps the stored one
			if p.ClientSecret, err = readPassword(); err != nil {
				return err
			}
		}
		if p.ClientSecret != "" && s.Box == nil {
			return errors.New("TSUZURI_SECRET_KEY is required to store a client secret")
		}
		if err := s.SaveProvider(ctx, p); err != nil {
			return err
		}
		fmt.Fprintf(out, "provider %s saved\n", p.Key)
	case args[0] == "provider" && len(args) == 3 && (args[1] == "enable" || args[1] == "disable"):
		if err := s.SetProviderEnabled(ctx, args[2], args[1] == "enable"); err != nil {
			return err
		}
		fmt.Fprintf(out, "provider %s %sd\n", args[2], args[1])
	case args[0] == "provider" && len(args) == 3 && args[1] == "remove":
		if err := s.RemoveProvider(ctx, args[2]); err != nil {
			return err
		}
		fmt.Fprintf(out, "provider %s removed\n", args[2])
	default:
		return errors.New(usage)
	}
	return nil
}
