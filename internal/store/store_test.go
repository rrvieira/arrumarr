package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
)

var at = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "arrumarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func deletion(key library.Key) library.Deletion {
	return library.Deletion{Key: key, Kind: key.Kind(), Title: string(key), Size: 1e9, QueuedAt: at}
}

func TestReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arrumarr.db")
	ctx := context.Background()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Advance(ctx, library.Cursor{HistoryID: 1186, At: at}, nil); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(ctx, path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if c, found, err := s.Cursor(ctx); err != nil || !found || c.HistoryID != 1186 || !c.At.Equal(at) {
		t.Errorf("cursor = %+v, %v, %v", c, found, err)
	}
}

func TestQueue(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a, b := library.MovieKey(1), library.SeasonKey(2, 1)
	if err := s.Enqueue(ctx, []library.Deletion{deletion(a), deletion(b)}, nil); err != nil {
		t.Fatal(err)
	}
	// Queued already.
	if err := s.Enqueue(ctx, []library.Deletion{deletion(a)}, nil); err != nil {
		t.Fatal(err)
	}
	d, found, _ := s.NextQueued(ctx)
	if !found || d.Key != a || d.Kind != library.Movie {
		t.Fatalf("next = %+v", d)
	}
	if started, _ := s.StartDeletion(ctx, d.ID); !started {
		t.Fatal("not started")
	}
	if started, _ := s.StartDeletion(ctx, d.ID); started {
		t.Error("started twice")
	}
	dec, _ := s.Decisions(ctx)
	if !reflect.DeepEqual(dec.Queued, map[library.Key]bool{a: true, b: true}) {
		t.Errorf("queued = %v", dec.Queued)
	}
	if n, _ := s.RequeueDeleting(ctx); n != 1 {
		t.Errorf("requeued %d, want 1", n)
	}

	d.Status, d.Error, d.FinishedAt = library.StatusFailed, "boom", at
	if err := s.FinishDeletion(ctx, d, nil); err != nil {
		t.Fatal(err)
	}
	failures, _ := s.Failures(ctx)
	if f, ok := failures[a]; !ok || f.Error != "boom" {
		t.Errorf("failures = %v", failures)
	}
	// Queued again and deleted: no failure is left.
	if err := s.Enqueue(ctx, []library.Deletion{deletion(a)}, nil); err != nil {
		t.Fatal(err)
	}
	ds, _ := s.Deletions(ctx, at.Add(-time.Hour))
	again := ds[len(ds)-1]
	again.Status, again.FinishedAt = library.StatusDeleted, at
	if err := s.FinishDeletion(ctx, again, []library.Action{{Kind: library.Deleted, Key: a, Title: "a", Size: 1e9, At: at}}); err != nil {
		t.Fatal(err)
	}
	if failures, _ := s.Failures(ctx); len(failures) != 0 {
		t.Errorf("failures = %v, want none once deleted", failures)
	}
	if freed, _ := s.Freed(ctx); freed != 1e9 {
		t.Errorf("freed = %d", freed)
	}
	ds, _ = s.Deletions(ctx, at.Add(time.Hour))
	if len(ds) != 1 || ds[0].Key != b {
		t.Fatalf("deletions = %+v, want only the one still queued", ds)
	}
	if d, found, _ := s.Unqueue(ctx, ds[0].ID); !found || d.Status != library.StatusQueued {
		t.Errorf("unqueued %+v, %v", d, found)
	}
	if _, found, _ := s.NextQueued(ctx); found {
		t.Error("the queue isn't empty")
	}
}

func TestPostponeForgetsNotified(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a, b := library.MovieKey(1), library.MovieKey(2)
	if err := s.SaveNotification(ctx, library.Notification{SentAt: at, Keys: []library.Key{a, b}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Postpone(ctx, []library.Decision{{Key: a, Title: "A", At: at}}); err != nil {
		t.Fatal(err)
	}
	n, _, _ := s.Notification(ctx)
	if !reflect.DeepEqual(n.Keys, []library.Key{b}) || !n.SentAt.Equal(at) {
		t.Errorf("notification = %+v, want A forgotten", n)
	}
	later := at.Add(time.Hour)
	if err := s.Postpone(ctx, []library.Decision{{Key: a, Title: "A", At: later}}); err != nil {
		t.Fatal(err)
	}
	if ps, _ := s.Postponed(ctx); len(ps) != 1 || !ps[0].At.Equal(later) {
		t.Errorf("postponed = %+v, want the new date", ps)
	}
}

func TestActions(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	var actions []library.Action
	for i := range 5 {
		kind := library.Unmonitored
		if i%2 == 1 {
			kind = library.Deleted
		}
		actions = append(actions, library.Action{Kind: kind, Key: library.MovieKey(i), Title: "t", At: at})
	}
	if err := s.Advance(ctx, library.Cursor{HistoryID: 1}, actions); err != nil {
		t.Fatal(err)
	}
	page, more, _ := s.Actions(ctx, ActionFilter{Limit: 2})
	if len(page) != 2 || !more || page[0].Key != library.MovieKey(4) {
		t.Errorf("first page = %+v, %v", page, more)
	}
	page, more, _ = s.Actions(ctx, ActionFilter{Limit: 10, Before: page[1].ID, Kind: library.Deleted})
	if len(page) != 1 || more || page[0].Key != library.MovieKey(1) {
		t.Errorf("deletions before = %+v, %v", page, more)
	}
}

func TestPlexClientID(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	id, err := s.PlexClientID(ctx)
	if err != nil || len(id) < 20 {
		t.Fatalf("client ID = %q, %v", id, err)
	}
	if again, _ := s.PlexClientID(ctx); again != id {
		t.Errorf("client ID changed: %q, then %q", id, again)
	}
}

func TestRemoveSeries(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	s4, s5, other := library.SeasonKey(9, 4), library.SeasonKey(9, 5), library.SeasonKey(19, 1)
	if err := s.Enqueue(ctx, []library.Deletion{deletion(s4), deletion(other)}, nil); err != nil {
		t.Fatal(err)
	}
	// Queuing the last season, to remove the series once empty, marks the
	// season queued before too, and only it.
	if err := s.Enqueue(ctx, []library.Deletion{deletion(s5)}, []library.Key{library.SeriesKey(9)}); err != nil {
		t.Fatal(err)
	}
	ds, _ := s.Deletions(ctx, at)
	got := map[library.Key]bool{}
	for _, d := range ds {
		got[d.Key] = d.RemoveSeries
	}
	if want := map[library.Key]bool{s4: true, s5: true, other: false}; !reflect.DeepEqual(got, want) {
		t.Errorf("remove series = %v, want %v", got, want)
	}
}
