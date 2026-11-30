package auth

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const usage = "usage: tsuzuri auth bootstrap EMAIL | auth set-password EMAIL | auth unlock EMAIL | auth enable-local (passwords are read from standard input)"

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
	default:
		return errors.New(usage)
	}
	return nil
}
