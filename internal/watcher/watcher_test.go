package watcher

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/plex"
	"github.com/rrvieira/arrumarr/internal/servarr"
	"github.com/rrvieira/arrumarr/internal/store"
)

var (
	start  = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	owner  = library.Member{AccountID: 1, Name: "owner"}
	member = library.Member{AccountID: 2000002, Name: "member"}
	lasso  = "/media/tv/Ted Lasso (2020)"
)

type fakePlex struct {
	plays []plex.Play
	items map[string]plex.Item
	since []time.Time
}

func (f *fakePlex) History(_ context.Context, since time.Time) ([]plex.Play, error) {
	f.since = append(f.since, since)
	var ps []plex.Play
	for _, p := range f.plays {
		if since.IsZero() || !p.At.Before(since) {
			ps = append(ps, p)
		}
	}
	return ps, nil
}

func (f *fakePlex) Metadata(_ context.Context, rk string) (plex.Item, bool, error) {
	it, ok := f.items[rk]
	return it, ok, nil
}

type fakeRadarr struct {
	movies      []servarr.Movie
	err         error
	unmonitored []int
}

func (f *fakeRadarr) MovieByTMDB(_ context.Context, id int) (servarr.Movie, bool, error) {
	if f.err != nil {
		return servarr.Movie{}, false, f.err
	}
	for _, m := range f.movies {
		if m.TMDBID == id {
			return m, true, nil
		}
	}
	return servarr.Movie{}, false, nil
}

func (f *fakeRadarr) Unmonitor(_ context.Context, ids ...int) error {
	f.unmonitored = append(f.unmonitored, ids...)
	for i := range f.movies {
		for _, id := range ids {
			if f.movies[i].ID == id {
				f.movies[i].Monitored = false
			}
		}
	}
	return nil
}

type fakeSonarr struct {
	episodes    []servarr.Episode
	unmonitored []int
}

func (f *fakeSonarr) Series(context.Context) ([]servarr.Series, error) {
	return []servarr.Series{
		{ID: 98, TVDBID: 1, Title: "Ted", Path: "/media/tv/Ted"},
		{ID: 99, TVDBID: 383203, Title: "Ted Lasso", Path: lasso},
	}, nil
}

func (f *fakeSonarr) Episodes(_ context.Context, id int) ([]servarr.Episode, error) {
	if id != 99 {
		return nil, nil
	}
	return f.episodes, nil
}

func (f *fakeSonarr) EpisodeFiles(_ context.Context, id int) ([]servarr.EpisodeFile, error) {
	if id != 99 {
		return nil, nil
	}
	return []servarr.EpisodeFile{
		{ID: 3302, Season: 4, Path: lasso + "/Season 04/Ted Lasso - S04E09.mkv"},
		{ID: 3303, Season: 4, Path: lasso + "/Season 04/Ted Lasso - S04E10.mkv"},
	}, nil
}

func (f *fakeSonarr) Unmonitor(_ context.Context, ids ...int) error {
	f.unmonitored = append(f.unmonitored, ids...)
	return nil
}

type fakeMembers []library.Member

func (f fakeMembers) Members(context.Context) ([]library.Member, error) { return f, nil }

type fakeNotifier struct {
	sent []string
}

func (f *fakeNotifier) NotifyFailure(_ context.Context, since time.Time, problem string) error {
	f.sent = append(f.sent, since.Format(time.RFC3339)+" "+problem)
	return nil
}

type fixture struct {
	w      *Watcher
	db     *store.Store
	plex   *fakePlex
	radarr *fakeRadarr
	sonarr *fakeSonarr
	notes  *fakeNotifier
	now    time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "arrumarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &fixture{
		db: db,
		plex: &fakePlex{items: map[string]plex.Item{
			"10": {RatingKey: "10", Type: "movie", TMDBID: 603},
			"11": {RatingKey: "11", Type: "movie", TMDBID: 604},
			"20": {RatingKey: "20", Type: "episode", Files: []string{lasso + "/Season 04/Ted Lasso - S04E10.mkv"}},
		}},
		radarr: &fakeRadarr{movies: []servarr.Movie{
			{ID: 7, TMDBID: 603, Title: "The Matrix", Year: 1999, Monitored: true},
			{ID: 8, TMDBID: 604, Title: "The Matrix Reloaded", Year: 2003},
		}},
		sonarr: &fakeSonarr{episodes: []servarr.Episode{
			{ID: 7894, Season: 4, Number: 9, FileID: 3302, Monitored: true},
			{ID: 7895, Season: 4, Number: 10, FileID: 3303, Monitored: true},
		}},
		notes: &fakeNotifier{},
		now:   start,
	}
	f.w = &Watcher{Store: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), now: func() time.Time { return f.now }}
	return f
}

func (f *fixture) config() Config {
	return Config{
		Plex:      f.plex,
		Radarr:    f.radarr,
		Sonarr:    f.sonarr,
		Members:   fakeMembers{owner, member},
		Notifier:  f.notes,
		Interval:  time.Hour,
		WarnAfter: 24 * time.Hour,
	}
}

func (f *fixture) play(id int64, rk string, account int64, at time.Time) {
	f.plex.plays = append(f.plex.plays, plex.Play{HistoryID: id, RatingKey: rk, AccountID: account, At: at, Title: "play " + rk})
}

func (f *fixture) actions(t *testing.T) []string {
	t.Helper()
	actions, _, err := f.db.Actions(context.Background(), store.ActionFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range actions {
		got = append([]string{string(a.Kind) + " " + string(a.Key) + " " + a.Title + " by " + a.Member}, got...)
	}
	return got
}

func TestWatcher(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Before the first start: they unmonitor nothing.
	f.play(1000, "10", owner.AccountID, start.Add(-30*24*time.Hour))
	f.play(1001, "20", member.AccountID, start.Add(-20*24*time.Hour))

	f.w.pass(ctx, f.config())
	if c, _, _ := f.db.Cursor(ctx); c.HistoryID != 1001 {
		t.Fatalf("cursor after the first start = %+v, want at the end of the history", c)
	}
	if len(f.radarr.unmonitored)+len(f.sonarr.unmonitored) > 0 || len(f.actions(t)) > 0 {
		t.Fatalf("the first start unmonitored something")
	}

	f.now = start.Add(time.Hour)
	f.play(1002, "10", 3000003, start.Add(10*time.Minute))          // a friend's
	f.play(1003, "", owner.AccountID, start.Add(11*time.Minute))    // gone from the library
	f.play(1004, "99", owner.AccountID, start.Add(12*time.Minute))  // not in Plex anymore
	f.play(1005, "11", owner.AccountID, start.Add(13*time.Minute))  // unmonitored already
	f.play(1006, "20", member.AccountID, start.Add(14*time.Minute)) // S04E10
	f.play(1007, "10", owner.AccountID, start.Add(15*time.Minute))  // The Matrix
	f.play(1008, "10", member.AccountID, start.Add(16*time.Minute)) // again: nothing to do
	f.w.pass(ctx, f.config())

	if !reflect.DeepEqual(f.radarr.unmonitored, []int{7}) || !reflect.DeepEqual(f.sonarr.unmonitored, []int{7895}) {
		t.Errorf("unmonitored movies %v and episodes %v, want The Matrix and S04E10 only", f.radarr.unmonitored, f.sonarr.unmonitored)
	}
	want := []string{
		"unmonitor season:383203:4 Ted Lasso S04E10 by member",
		"unmonitor movie:603 The Matrix (1999) by owner",
	}
	if got := f.actions(t); !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %q, want %q", got, want)
	}
	st := f.w.Status()
	if c, _, _ := f.db.Cursor(ctx); c.HistoryID != 1008 || !st.HandledUntil.Equal(start.Add(16*time.Minute)) {
		t.Errorf("cursor = %+v, status %+v, want past the last play", c, st)
	}
	if since := f.plex.since[len(f.plex.since)-1]; !since.Equal(start.Add(-20*24*time.Hour - lookback)) {
		t.Errorf("history read since %v, want a week before the last play handled", since)
	}
}

func TestWatcherFailures(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.w.pass(ctx, f.config())

	f.play(1, "10", owner.AccountID, start.Add(time.Minute))
	f.radarr.err = errors.New("connection refused")
	for _, after := range []time.Duration{time.Hour, 2 * time.Hour, 26 * time.Hour, 27 * time.Hour} {
		f.now = start.Add(after)
		f.w.pass(ctx, f.config())
	}
	if c, _, _ := f.db.Cursor(ctx); c.HistoryID != 0 {
		t.Errorf("cursor = %+v, want the failing play not skipped", c)
	}
	st := f.w.Status()
	if !st.FailingSince.Equal(start.Add(time.Hour)) || !strings.Contains(st.Error, "connection refused") {
		t.Errorf("status = %+v, want failing since the first failure", st)
	}
	if len(f.notes.sent) != 1 || !strings.Contains(f.notes.sent[0], "connection refused") {
		t.Errorf("warnings = %q, want one, once failing for a day", f.notes.sent)
	}

	f.radarr.err = nil
	f.now = start.Add(28 * time.Hour)
	f.w.pass(ctx, f.config())
	if st := f.w.Status(); !st.FailingSince.IsZero() || st.Error != "" {
		t.Errorf("status after recovering = %+v", st)
	}
	if !reflect.DeepEqual(f.radarr.unmonitored, []int{7}) {
		t.Errorf("unmonitored %v, want the play handled once Radarr is back", f.radarr.unmonitored)
	}
}
