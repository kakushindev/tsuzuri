package identity

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/database"
)

const commandUsage = "usage: account bootstrap EMAIL (password: first line of stdin)"

// Command is the offline operator interface. `account bootstrap EMAIL` creates the first
// admin; it refuses once any admin account exists, so it cannot be used to escalate.
func Command(ctx context.Context, pool *pgxpool.Pool, args []string, stdin io.Reader, out io.Writer) error {
	if len(args) != 2 || args[0] != "bootstrap" {
		return errors.New(commandUsage)
	}
	email := normalizeEmail(args[1])
	password, err := readPassword(stdin)
	if err != nil {
		return err
	}
	if err := validateAccount(email, RoleAdmin, password); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return err
	}
	var a Account
	err = pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		lock, args, buildErr := adminLockQuery()
		if buildErr != nil {
			return buildErr
		}
		if _, err := tx.Exec(ctx, lock, args...); err != nil {
			return err
		}
		var exists bool
		admins := database.Dialect.From(database.CMS(database.Accounts)).Select(goqu.L("1")).
			Where(goqu.C("role").Eq(RoleAdmin))
		query, args, buildErr := database.Dialect.Select(goqu.L("EXISTS ?", admins)).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, query, args...).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return errors.New("an admin account already exists; bootstrap refused")
		}
		var err error
		if a, err = insertAccount(ctx, tx, email, RoleAdmin, hash); err != nil {
			if errors.Is(err, ErrConflict) {
				return errors.New("an account with this email already exists")
			}
			return err
		}
		return audit(ctx, tx, "bootstrap", nil, a.ID, nil, map[string]any{"role": RoleAdmin})
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(a)
}

// readPassword takes the first stdin line (without its line ending), bounded in size.
func readPassword(stdin io.Reader) (string, error) {
	r := bufio.NewReaderSize(io.LimitReader(stdin, maxPassword+2), maxPassword+2)
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password from stdin: %w", err)
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	return line, nil
}
