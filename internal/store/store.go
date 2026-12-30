package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrBadInput = errors.New("bad input")
)

type Store struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// kampala is where QC works; ids carry the local year. Uganda keeps EAT
// (UTC+3) all year with no daylight saving, so a fixed zone avoids depending
// on tzdata being present in the container.
var kampala = time.FixedZone("EAT", 3*60*60)

// businessIDYear is the two-digit year an id allocated at t carries: the
// Kampala calendar year, so a record saved at 01:00 on 1 January local time is
// numbered in the new year even though UTC is still in the old one.
func businessIDYear(t time.Time) string {
	return t.In(kampala).Format("06")
}

// dbtx is what both the pool and a transaction offer.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

/*
allocBusinessIDs hands out the next n numbers of a PREFIX-YY-NNNN series.

It must run inside the transaction that inserts the rows: it takes a
transaction-scoped advisory lock on the series (prefix + year), so a second
save of the same series waits until the first has committed and then sees its
row when it reads MAX. Without the lock two saves at the same moment read the
same MAX and both claim the same number.

Only ids that follow the pattern exactly count towards MAX, so a hand-typed
id such as SMP-26-OLD in the table cannot break the cast.
*/
func allocBusinessIDs(ctx context.Context, tx pgx.Tx, table, prefix string, at time.Time, n int) ([]string, error) {
	return allocNumbers(ctx, tx, table, "business_id", prefix, at, n)
}

// allocNumbers is allocBusinessIDs for a table that keeps its number in another
// column. table and column are constants, never request input.
func allocNumbers(ctx context.Context, tx pgx.Tx, table, column, prefix string, at time.Time, n int) ([]string, error) {
	if n < 1 {
		return nil, nil
	}
	yy := businessIDYear(at)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "qc:"+prefix+yy); err != nil {
		return nil, fmt.Errorf("lock id series: %w", err)
	}
	head := prefix + "-" + yy + "-"
	q := fmt.Sprintf(`
		SELECT COALESCE(MAX(CAST(substr(%[2]s, $2) AS BIGINT)), 0)
		FROM %[1]s
		WHERE %[2]s ~ $1`, table, column)
	var last int64
	if err := tx.QueryRow(ctx, q, "^"+regexp.QuoteMeta(head)+"[0-9]{1,18}$", len(head)+1).Scan(&last); err != nil {
		return nil, fmt.Errorf("next id: %w", err)
	}
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("%s%04d", head, last+int64(i)+1)
	}
	return ids, nil
}

func allocBusinessID(ctx context.Context, tx pgx.Tx, table, prefix string, at time.Time) (string, error) {
	ids, err := allocBusinessIDs(ctx, tx, table, prefix, at, 1)
	if err != nil {
		return "", err
	}
	return ids[0], nil
}

/*
saveWithBusinessID runs one save that may need a new id.

When the caller already has an id (the client sent one, or the row is being
edited) the save runs on the pool exactly as before. Otherwise a transaction
is opened, the next id of the series is allocated under the series lock, and
the save runs on that transaction, which commits only if the save succeeds.

save is told whether the id is fresh. A fresh id must only ever create a row:
statements that upsert should guard their DO UPDATE with WHERE NOT fresh so
that a clash returns no row instead of overwriting someone else's record. That
no-row result, or a unique violation, comes back as ErrConflict.
*/
func (s *Store) saveWithBusinessID(ctx context.Context, id, table, prefix string,
	save func(q dbtx, id string, fresh bool) error) (string, error) {
	if id = strings.TrimSpace(id); id != "" {
		return id, save(s.pool, id, false)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if id, err = allocBusinessID(ctx, tx, table, prefix, time.Now()); err != nil {
		return "", err
	}
	if err := save(tx, id, true); err != nil {
		return "", freshIDError(id, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", freshIDError(id, err)
	}
	return id, nil
}

// freshIDError turns "the new number was already taken" into ErrConflict.
func freshIDError(id string, err error) error {
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		strings.HasPrefix(pgErr.Detail, "Key (business_id)=")) {
		return fmt.Errorf("%w: number %s was taken by another save, please save again", ErrConflict, id)
	}
	return err
}

// notFoundIfNoRows keeps the old answer for an upsert that returned no row.
func notFoundIfNoRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
