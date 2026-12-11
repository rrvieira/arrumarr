// Package store keeps Arrumarr's own state in SQLite: the settings, the
// owner's decisions, the queue of deletions, the actions taken, how far
// Plex's history was handled, the last members of the household obtained,
// and the last notification. Times are stored in UTC.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/settings"

	_ "modernc.org/sqlite" // Registers the "sqlite" database/sql driver.
)

// migrations bring the schema up to date: migration i takes a database from
// version i, as recorded in its user_version, to version i+1. Once released,
// a migration must never change: add another one instead.
var migrations = [][]string{
	{
		// A single row: the JSON settings.Settings.
		`CREATE TABLE settings (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	value      TEXT NOT NULL,
	updated_at TIMESTAMP NOT NULL
)`,
		// Named JSON values: the cursor of the history, the members of the
		// household and the last notification.
		`CREATE TABLE state (
	name       TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	updated_at TIMESTAMP NOT NULL
)`,
		// The movies, seasons and series kept forever, by library.Key.
		`CREATE TABLE kept (
	key     TEXT PRIMARY KEY,
	title   TEXT NOT NULL,
	kept_at TIMESTAMP NOT NULL
)`,
		// When items were last postponed, kept once the postponement is
		// over, to tell that they were.
		`CREATE TABLE postponed (
	key          TEXT PRIMARY KEY,
	title        TEXT NOT NULL,
	postponed_at TIMESTAMP NOT NULL
)`,
		// The queue of deletions, and how each ended. kind and status hold
		// the strings of library.Kind and library.DeletionStatus.
		`CREATE TABLE deletions (
	id          INTEGER PRIMARY KEY,
	key         TEXT NOT NULL,
	kind        TEXT NOT NULL,
	title       TEXT NOT NULL,
	size        INTEGER NOT NULL,
	status      TEXT NOT NULL,
	error       TEXT NOT NULL DEFAULT '',
	queued_at   TIMESTAMP NOT NULL,
	started_at  TIMESTAMP,
	finished_at TIMESTAMP
)`,
		`CREATE INDEX deletions_status ON deletions (status, id)`,
		`CREATE INDEX deletions_key ON deletions (key, id)`,
		// What Arrumarr did: kind holds the strings of library.ActionKind.
		`CREATE TABLE actions (
	id     INTEGER PRIMARY KEY,
	kind   TEXT NOT NULL,
	key    TEXT NOT NULL,
	title  TEXT NOT NULL,
	member TEXT NOT NULL DEFAULT '',
	size   INTEGER NOT NULL DEFAULT 0,
	at     TIMESTAMP NOT NULL
)`,
		`CREATE INDEX actions_kind ON actions (kind, id)`,
	},
	{
		// Only 1.3 used it, to remove a season's series from Sonarr once
		// nothing of it was left; unused since, but kept, since migrations
		// never change once released.
		`ALTER TABLE deletions ADD COLUMN remove_series INTEGER NOT NULL DEFAULT 0`,
	},
	{
		// The queue runs by position, then ID: a deletion that failed for a
		// passing reason goes to the end, requeues counting the times.
		`ALTER TABLE deletions ADD COLUMN position INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE deletions ADD COLUMN requeues INTEGER NOT NULL DEFAULT 0`,
		`DROP INDEX deletions_status`,
		`CREATE INDEX deletions_status ON deletions (status, position, id)`,
	},
	{
		// 1 once an attempt started changing Radarr or Sonarr.
		`ALTER TABLE deletions ADD COLUMN begun INTEGER NOT NULL DEFAULT 0`,
	},
}

// The names of the values of the state table.
const (
	stateCursor       = "cursor"
	stateMembers      = "members"
	stateNotification = "notification"
	stateClientID     = "plexClientId"
	stateLowSpace     = "lowSpaceWarned"
)

// maxFinished bounds how many finished deletions Deletions looks at.
const maxFinished = 200

// Store is Arrumarr's SQLite database.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens, creating it if needed, the SQLite database at path.
func Open(ctx context.Context, path string) (*Store, error) {
	// The settings hold credentials: a new database is made readable by its
	// owner only, and SQLite gives its -wal and -shm files the same mode.
	// If this fails, opening the database below reports why.
	if f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		_ = f.Close() // Nothing was written.
	}

	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("store: opening %s: %w", path, err)
	}
	// SQLite allows one writer at a time; a single connection avoids
	// SQLITE_BUSY errors altogether.
	db.SetMaxOpenConns(1)

	if err := migrate(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("store: initializing %s: %w", path, err), db.Close())
	}
	return &Store{db: db, now: time.Now}, nil
}

// migrate runs the migrations db has not run yet, each in a transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for ; version < len(migrations); version++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		// PRAGMA statements take no parameters.
		for _, stmt := range append(migrations[version], fmt.Sprintf(`PRAGMA user_version = %d`, version+1)) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return errors.Join(fmt.Errorf("migrating to version %d: %w", version+1, err), tx.Rollback())
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Settings returns the settings saved last. A field that the version of
// Arrumarr that saved them did not have yet takes its default. It reports
// false when no settings were ever saved.
func (s *Store) Settings(ctx context.Context) (settings.Settings, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE id = 1`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return settings.Settings{}, false, nil
	}
	if err != nil {
		return settings.Settings{}, false, fmt.Errorf("store: loading settings: %w", err)
	}
	st := settings.Defaults()
	if err := json.Unmarshal([]byte(value), &st); err != nil {
		return settings.Settings{}, false, fmt.Errorf("store: decoding settings: %w", err)
	}
	return st, true, nil
}

// SaveSettings saves st in place of the settings saved before.
func (s *Store) SaveSettings(ctx context.Context, st settings.Settings) error {
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("store: saving settings: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (id, value, updated_at) VALUES (1, ?, ?)
ON CONFLICT (id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		string(b), s.now().UTC(),
	); err != nil {
		return fmt.Errorf("store: saving settings: %w", err)
	}
	return nil
}

// Cursor returns how far the history was handled. It reports false before
// the first start.
func (s *Store) Cursor(ctx context.Context) (library.Cursor, bool, error) {
	var c library.Cursor
	found, err := s.state(ctx, s.db, stateCursor, &c)
	return c, found, err
}

// Advance saves c as how far the history was handled, and records actions,
// at once.
func (s *Store) Advance(ctx context.Context, c library.Cursor, actions []library.Action) error {
	c.At = c.At.UTC()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := s.saveState(ctx, tx, stateCursor, c); err != nil {
			return err
		}
		for _, a := range actions {
			if err := insertAction(ctx, tx, a); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: advancing the cursor: %w", err)
	}
	return nil
}

// PlexClientID returns how this Arrumarr identifies itself to Plex, which
// ties the tokens it signs in for to it: random, made on the first call and
// kept.
func (s *Store) PlexClientID(ctx context.Context) (string, error) {
	var id string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		found, err := s.state(ctx, tx, stateClientID, &id)
		if err != nil || found {
			return err
		}
		id = "arrumarr-" + rand.Text()
		return s.saveState(ctx, tx, stateClientID, id)
	})
	if err != nil {
		return "", fmt.Errorf("store: Plex client ID: %w", err)
	}
	return id, nil
}

// Members returns the members of the household obtained last. It reports
// false when none ever were.
func (s *Store) Members(ctx context.Context) ([]library.Member, bool, error) {
	var members []library.Member
	found, err := s.state(ctx, s.db, stateMembers, &members)
	return members, found, err
}

// SaveMembers saves the members of the household obtained last.
func (s *Store) SaveMembers(ctx context.Context, members []library.Member) error {
	return s.saveState(ctx, s.db, stateMembers, members)
}

// Notification returns when suggestions were last notified, and which. It
// reports false when none ever were.
func (s *Store) Notification(ctx context.Context) (library.Notification, bool, error) {
	var n library.Notification
	found, err := s.state(ctx, s.db, stateNotification, &n)
	return n, found, err
}

// SaveNotification saves the last notification.
func (s *Store) SaveNotification(ctx context.Context, n library.Notification) error {
	n.SentAt = n.SentAt.UTC()
	return s.saveState(ctx, s.db, stateNotification, n)
}

// LowSpaceWarned tells whether the owner was warned that free space is low,
// since it last was not.
func (s *Store) LowSpaceWarned(ctx context.Context) (bool, error) {
	var warned bool
	_, err := s.state(ctx, s.db, stateLowSpace, &warned)
	return warned, err
}

// SaveLowSpaceWarned saves whether the owner was warned that free space is
// low.
func (s *Store) SaveLowSpaceWarned(ctx context.Context, warned bool) error {
	return s.saveState(ctx, s.db, stateLowSpace, warned)
}

// Decisions returns what the owner decided: the keys kept, when items were
// postponed, and the keys queued for deletion or being deleted.
func (s *Store) Decisions(ctx context.Context) (library.Decisions, error) {
	d := library.Decisions{Kept: map[library.Key]bool{}, Postponed: map[library.Key]time.Time{}, Queued: map[library.Key]bool{}}
	kept, err := s.decisions(ctx, `SELECT key, title, kept_at FROM kept`)
	if err != nil {
		return library.Decisions{}, err
	}
	for _, k := range kept {
		d.Kept[k.Key] = true
	}
	postponed, err := s.decisions(ctx, `SELECT key, title, postponed_at FROM postponed`)
	if err != nil {
		return library.Decisions{}, err
	}
	for _, p := range postponed {
		d.Postponed[p.Key] = p.At
	}
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM deletions WHERE status IN (?, ?)`, library.StatusQueued, library.StatusDeleting)
	if err != nil {
		return library.Decisions{}, fmt.Errorf("store: reading the queue: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return library.Decisions{}, fmt.Errorf("store: reading the queue: %w", err)
		}
		d.Queued[library.Key(key)] = true
	}
	if err := rows.Err(); err != nil {
		return library.Decisions{}, fmt.Errorf("store: reading the queue: %w", err)
	}
	return d, nil
}

// Kept returns the items and series kept forever, those kept last first.
func (s *Store) Kept(ctx context.Context) ([]library.Decision, error) {
	return s.decisions(ctx, `SELECT key, title, kept_at FROM kept ORDER BY kept_at DESC, key`)
}

// Postponed returns when items were last postponed, those postponed last
// first.
func (s *Store) Postponed(ctx context.Context) ([]library.Decision, error) {
	return s.decisions(ctx, `SELECT key, title, postponed_at FROM postponed ORDER BY postponed_at DESC, key`)
}

// Keep keeps an item, or a series, forever.
func (s *Store) Keep(ctx context.Context, d library.Decision) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO kept (key, title, kept_at) VALUES (?, ?, ?) ON CONFLICT (key) DO NOTHING`,
		d.Key, d.Title, d.At.UTC()); err != nil {
		return fmt.Errorf("store: keeping %s: %w", d.Key, err)
	}
	return nil
}

// Unkeep undoes keeping the given key. It reports false when it wasn't kept.
func (s *Store) Unkeep(ctx context.Context, key library.Key) (bool, error) {
	return s.remove(ctx, `DELETE FROM kept WHERE key = ?`, key)
}

// Postpone postpones each item as of its time, and takes it out of the last
// notification: once it comes back, it is new again.
func (s *Store) Postpone(ctx context.Context, ds []library.Decision) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, d := range ds {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO postponed (key, title, postponed_at) VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE SET title = excluded.title, postponed_at = excluded.postponed_at`,
				d.Key, d.Title, d.At.UTC()); err != nil {
				return err
			}
		}
		var n library.Notification
		found, err := s.state(ctx, tx, stateNotification, &n)
		if err != nil || !found {
			return err
		}
		n.Keys = slices.DeleteFunc(n.Keys, func(k library.Key) bool {
			return slices.ContainsFunc(ds, func(d library.Decision) bool { return d.Key == k })
		})
		return s.saveState(ctx, tx, stateNotification, n)
	})
	if err != nil {
		return fmt.Errorf("store: postponing: %w", err)
	}
	return nil
}

// Unpostpone undoes postponing the given key. It reports false when it
// wasn't postponed.
func (s *Store) Unpostpone(ctx context.Context, key library.Key) (bool, error) {
	return s.remove(ctx, `DELETE FROM postponed WHERE key = ?`, key)
}

// Enqueue queues the deletions, in order, but those of items queued or
// being deleted already.
func (s *Store) Enqueue(ctx context.Context, ds []library.Deletion) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, d := range ds {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM deletions WHERE key = ? AND status IN (?, ?)`,
				d.Key, library.StatusQueued, library.StatusDeleting).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO deletions (key, kind, title, size, status, queued_at, position)
VALUES (?, ?, ?, ?, ?, ?, (SELECT coalesce(max(position), 0) + 1 FROM deletions))`,
				d.Key, d.Kind, d.Title, d.Size, library.StatusQueued, d.QueuedAt.UTC()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: queuing deletions: %w", err)
	}
	return nil
}

// Unqueue removes the deletion with the given ID while it is queued, and
// returns it. It reports false when there is no such deletion, and returns
// it unchanged when it isn't queued.
func (s *Store) Unqueue(ctx context.Context, id int64) (library.Deletion, bool, error) {
	var (
		d     library.Deletion
		found bool
	)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		d, err = scanDeletion(tx.QueryRowContext(ctx, `SELECT `+deletionColumns+` FROM deletions WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if d.Status != library.StatusQueued {
			return nil
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM deletions WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return library.Deletion{}, false, fmt.Errorf("store: removing deletion %d: %w", id, err)
	}
	return d, found, nil
}

// NextQueued returns the deletion queued first. It reports false when none
// is.
func (s *Store) NextQueued(ctx context.Context) (library.Deletion, bool, error) {
	d, err := scanDeletion(s.db.QueryRowContext(ctx,
		`SELECT `+deletionColumns+` FROM deletions WHERE status = ? ORDER BY position, id LIMIT 1`, library.StatusQueued))
	if errors.Is(err, sql.ErrNoRows) {
		return library.Deletion{}, false, nil
	}
	if err != nil {
		return library.Deletion{}, false, fmt.Errorf("store: next deletion: %w", err)
	}
	return d, true, nil
}

// StartDeletion marks the queued deletion with the given ID as under way.
// It reports false when it isn't queued anymore.
func (s *Store) StartDeletion(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE deletions SET status = ?, started_at = ? WHERE id = ? AND status = ?`,
		library.StatusDeleting, s.now().UTC(), id, library.StatusQueued)
	if err != nil {
		return false, fmt.Errorf("store: starting deletion %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// FinishDeletion records how the deletion d ended, as d says, and the
// actions it took, at once.
func (s *Store) FinishDeletion(ctx context.Context, d library.Deletion, actions []library.Action) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE deletions SET status = ?, error = ?, size = ?, finished_at = ? WHERE id = ?`,
			d.Status, d.Error, d.Size, d.FinishedAt.UTC(), d.ID); err != nil {
			return err
		}
		for _, a := range actions {
			if err := insertAction(ctx, tx, a); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: finishing deletion %d: %w", d.ID, err)
	}
	return nil
}

// Begin records that the deletion with the given ID starts changing Radarr
// or Sonarr.
func (s *Store) Begin(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE deletions SET begun = 1 WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: beginning deletion %d: %w", id, err)
	}
	return nil
}

// Requeue queues the deletion with the given ID again, at the end of the
// queue, with problem telling why, and counts it.
func (s *Store) Requeue(ctx context.Context, id int64, problem string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE deletions SET status = ?, started_at = NULL, error = ?, requeues = requeues + 1,
position = (SELECT coalesce(max(position), 0) + 1 FROM deletions) WHERE id = ?`,
		library.StatusQueued, problem, id); err != nil {
		return fmt.Errorf("store: queuing deletion %d again: %w", id, err)
	}
	return nil
}

// RequeueDeleting queues again the deletions left under way when Arrumarr
// stopped, and returns how many.
func (s *Store) RequeueDeleting(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE deletions SET status = ?, started_at = NULL WHERE status = ?`,
		library.StatusQueued, library.StatusDeleting)
	if err != nil {
		return 0, fmt.Errorf("store: requeuing deletions: %w", err)
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// Deletions returns the deletions queued or under way, and those finished
// since the given time, in the order they were queued.
func (s *Store) Deletions(ctx context.Context, since time.Time) ([]library.Deletion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deletionColumns+` FROM deletions
WHERE status IN (?, ?) OR id IN (SELECT id FROM deletions WHERE status NOT IN (?, ?) ORDER BY id DESC LIMIT ?)
ORDER BY position, id`,
		library.StatusQueued, library.StatusDeleting, library.StatusQueued, library.StatusDeleting, maxFinished)
	if err != nil {
		return nil, fmt.Errorf("store: listing deletions: %w", err)
	}
	defer rows.Close()
	ds := []library.Deletion{}
	for rows.Next() {
		d, err := scanDeletion(rows)
		if err != nil {
			return nil, fmt.Errorf("store: listing deletions: %w", err)
		}
		if d.Status.Active() || !d.FinishedAt.Before(since) {
			ds = append(ds, d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: listing deletions: %w", err)
	}
	return ds, nil
}

// Failures returns the last deletion of each item, when it failed.
func (s *Store) Failures(ctx context.Context) (map[library.Key]library.Deletion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deletionColumns+` FROM deletions d
WHERE status = ? AND id = (SELECT max(id) FROM deletions WHERE key = d.key)`, library.StatusFailed)
	if err != nil {
		return nil, fmt.Errorf("store: listing failed deletions: %w", err)
	}
	defer rows.Close()
	failures := map[library.Key]library.Deletion{}
	for rows.Next() {
		d, err := scanDeletion(rows)
		if err != nil {
			return nil, fmt.Errorf("store: listing failed deletions: %w", err)
		}
		failures[d.Key] = d
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: listing failed deletions: %w", err)
	}
	return failures, nil
}

// ActionFilter selects actions to list.
type ActionFilter struct {
	// Before lists the actions older than the one with that ID, unless 0.
	Before int64
	// Limit bounds how many actions are listed.
	Limit int
	// Kind lists only the actions of that kind, unless empty.
	Kind library.ActionKind
}

// Actions returns the actions f selects, newest first. It reports whether
// there are more after them.
func (s *Store) Actions(ctx context.Context, f ActionFilter) ([]library.Action, bool, error) {
	query := `SELECT id, kind, key, title, member, size, at FROM actions WHERE (? = 0 OR id < ?) AND (? = '' OR kind = ?)
ORDER BY id DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, f.Before, f.Before, f.Kind, f.Kind, f.Limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("store: listing actions: %w", err)
	}
	defer rows.Close()
	actions := []library.Action{}
	for rows.Next() {
		var (
			a         library.Action
			kind, key string
		)
		if err := rows.Scan(&a.ID, &kind, &key, &a.Title, &a.Member, &a.Size, &a.At); err != nil {
			return nil, false, fmt.Errorf("store: listing actions: %w", err)
		}
		a.Kind, a.Key = library.ActionKind(kind), library.Key(key)
		actions = append(actions, a)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("store: listing actions: %w", err)
	}
	more := len(actions) > f.Limit
	return actions[:min(len(actions), f.Limit)], more, nil
}

// Freed returns what the deletions freed in all.
func (s *Store) Freed(ctx context.Context) (int64, error) {
	var freed int64
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(sum(size), 0) FROM actions WHERE kind = ?`, library.Deleted).Scan(&freed); err != nil {
		return 0, fmt.Errorf("store: summing what was freed: %w", err)
	}
	return freed, nil
}

func insertAction(ctx context.Context, tx *sql.Tx, a library.Action) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO actions (kind, key, title, member, size, at) VALUES (?, ?, ?, ?, ?, ?)`,
		a.Kind, a.Key, a.Title, a.Member, a.Size, a.At.UTC())
	return err
}

func (s *Store) decisions(ctx context.Context, query string) ([]library.Decision, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("store: reading decisions: %w", err)
	}
	defer rows.Close()
	ds := []library.Decision{}
	for rows.Next() {
		var (
			d   library.Decision
			key string
		)
		if err := rows.Scan(&key, &d.Title, &d.At); err != nil {
			return nil, fmt.Errorf("store: reading decisions: %w", err)
		}
		d.Key = library.Key(key)
		ds = append(ds, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: reading decisions: %w", err)
	}
	return ds, nil
}

func (s *Store) remove(ctx context.Context, stmt string, key library.Key) (bool, error) {
	res, err := s.db.ExecContext(ctx, stmt, key)
	if err != nil {
		return false, fmt.Errorf("store: undoing a decision about %s: %w", key, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// state decodes the state value with the given name into v. It reports
// false when there is none.
func (s *Store) state(ctx context.Context, q querier, name string, v any) (bool, error) {
	var value string
	err := q.QueryRowContext(ctx, `SELECT value FROM state WHERE name = ?`, name).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: loading %s: %w", name, err)
	}
	if err := json.Unmarshal([]byte(value), v); err != nil {
		return false, fmt.Errorf("store: decoding %s: %w", name, err)
	}
	return true, nil
}

// saveState saves v as the state value with the given name.
func (s *Store) saveState(ctx context.Context, q querier, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("store: saving %s: %w", name, err)
	}
	if _, err := q.ExecContext(ctx,
		`INSERT INTO state (name, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT (name) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		name, string(b), s.now().UTC()); err != nil {
		return fmt.Errorf("store: saving %s: %w", name, err)
	}
	return nil
}

const deletionColumns = `id, key, kind, title, size, status, requeues, begun, error, queued_at, started_at, finished_at`

// scanDeletion reads the deletionColumns of a row.
func scanDeletion(row interface{ Scan(...any) error }) (library.Deletion, error) {
	var (
		d                 library.Deletion
		key, kind, status string
		started, finished sql.NullTime
	)
	if err := row.Scan(&d.ID, &key, &kind, &d.Title, &d.Size, &status, &d.Requeues, &d.Begun, &d.Error, &d.QueuedAt, &started, &finished); err != nil {
		return library.Deletion{}, err
	}
	d.Key, d.Kind, d.Status = library.Key(key), library.Kind(kind), library.DeletionStatus(status)
	d.StartedAt, d.FinishedAt = started.Time, finished.Time
	return d, nil
}

// inTx runs f in a transaction, which is committed when f succeeds.
func (s *Store) inTx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
