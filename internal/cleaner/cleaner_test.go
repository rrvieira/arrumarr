package cleaner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rrvieira/arrumarr/internal/httpjson"
	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/plex"
	"github.com/rrvieira/arrumarr/internal/servarr"
	"github.com/rrvieira/arrumarr/internal/store"
)

const day = 24 * time.Hour

var (
	start  = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	owner  = library.Member{AccountID: 1, Name: "owner"}
	member = library.Member{AccountID: 2000002, Name: "member"}
	lasso  = "/media/tv/Ted Lasso (2020)"

	matrix  = library.MovieKey(603)
	dune    = library.MovieKey(438631)
	season1 = library.SeasonKey(383203, 1)
)

// world fakes Plex, Radarr and Sonarr, over the same library.
type world struct {
	mu       sync.Mutex
	plays    []plex.Play
	movies   []servarr.Movie
	episodes []servarr.Episode
	files    []servarr.EpisodeFile
	playing  []string
	failing  error
	// failTimes is how many deletions of movies fail with failing, all of
	// them when 0.
	failTimes int
	// fileFails holds, by file ID, the error its next deletion fails with.
	fileFails map[int]error
	calls     []string
	// daveMonitored is true once the episodes of Dave, empty, are
	// monitored again.
	daveMonitored bool
	// free is the free space of the one disk of Radarr and Sonarr, which
	// deletions free, and disksFail the error reading it fails with.
	free      int64
	disksFail error
}

const diskSize = 2e12

func newWorld() *world {
	w := &world{
		movies: []servarr.Movie{
			{ID: 7, TMDBID: 603, Title: "The Matrix", Year: 1999, HasFile: true, Size: 30e9, Monitored: true},
			{ID: 8, TMDBID: 438631, Title: "Dune", Year: 2021, HasFile: true, Size: 60e9},
		},
		free: 1.5e12,
	}
	for e := 1; e <= 2; e++ {
		file := servarr.EpisodeFile{ID: 100 + e, Season: 1, Path: fmt.Sprintf("%s/Season 01/S01E%02d.mkv", lasso, e), Size: 5e9}
		w.files = append(w.files, file)
		w.episodes = append(w.episodes, servarr.Episode{ID: 10 + e, Season: 1, Number: e, AiredAt: start.Add(-1000 * day), FileID: file.ID, Monitored: true})
	}
	w.play(1, "10", owner, 200)
	w.play(2, "11", member, 150)
	w.play(3, "21", owner, 300)
	w.play(4, "22", owner, 299)
	return w
}

func (w *world) play(id int64, rk string, m library.Member, daysAgo int) {
	w.plays = append(w.plays, plex.Play{HistoryID: id, RatingKey: rk, AccountID: m.AccountID, At: start.Add(-time.Duration(daysAgo) * day)})
}

func (w *world) record(call string) {
	w.calls = append(w.calls, call)
}

func (w *world) History(context.Context, time.Time) ([]plex.Play, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.plays, nil
}

func (w *world) Library(context.Context) ([]plex.Item, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	items := []plex.Item{
		{RatingKey: "10", Type: "movie", TMDBID: 603},
		{RatingKey: "11", Type: "movie", TMDBID: 438631},
	}
	for i, f := range w.files {
		items = append(items, plex.Item{RatingKey: strconv.Itoa(21 + i), Type: "episode", Files: []string{f.Path}})
	}
	return items, nil
}

func (w *world) Playing(context.Context) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.playing, nil
}

func (w *world) Movies(context.Context) ([]servarr.Movie, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.movies, nil
}

func (w *world) DeleteMovie(_ context.Context, id int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failing != nil {
		err := w.failing
		if w.failTimes > 0 {
			if w.failTimes--; w.failTimes == 0 {
				w.failing = nil
			}
		}
		return err
	}
	w.record("radarr: delete movie " + strconv.Itoa(id))
	for i, m := range w.movies {
		if m.ID == id {
			w.free += m.Size
			w.movies = append(w.movies[:i], w.movies[i+1:]...)
			break
		}
	}
	return nil
}

func (w *world) Series(context.Context) ([]servarr.Series, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var size int64
	for _, f := range w.files {
		size += f.Size
	}
	specials := 0
	for _, f := range w.files {
		if f.Season == 0 {
			specials++
		}
	}
	return []servarr.Series{
		{ID: 99, TVDBID: 383203, Title: "Ted Lasso", Year: 2020, Ended: true, Path: lasso,
			Seasons: []servarr.SeasonStats{{Number: 0, Files: specials}, {Number: 1, Files: len(w.files) - specials, Size: size}}},
		{ID: 98, TVDBID: 1, Title: "Dave", Year: 2020, Ended: true, Path: "/media/tv/Dave",
			Seasons: []servarr.SeasonStats{{Number: 0}, {Number: 1}, {Number: 2}, {Number: 3}}},
	}, nil
}

func (w *world) Episodes(_ context.Context, id int) ([]servarr.Episode, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if id == 98 {
		return []servarr.Episode{{ID: 900, Season: 1, Number: 1, Monitored: w.daveMonitored}}, nil
	}
	return w.episodes, nil
}

func (w *world) EpisodeFiles(context.Context, int) ([]servarr.EpisodeFile, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.files, nil
}

func (w *world) Unmonitor(_ context.Context, ids ...int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.record("sonarr: unmonitor episodes " + joinInts(ids))
	for i := range w.episodes {
		for _, id := range ids {
			if w.episodes[i].ID == id {
				w.episodes[i].Monitored = false
			}
		}
	}
	return nil
}

func (w *world) DeleteSeries(_ context.Context, id int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.record("sonarr: delete series " + strconv.Itoa(id))
	return nil
}

func (w *world) DeleteEpisodeFile(_ context.Context, id int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err, ok := w.fileFails[id]; ok {
		delete(w.fileFails, id)
		return err
	}
	w.record("sonarr: delete file " + strconv.Itoa(id))
	for i, f := range w.files {
		if f.ID == id {
			w.free += f.Size
			w.files = append(w.files[:i], w.files[i+1:]...)
			break
		}
	}
	for i := range w.episodes {
		if w.episodes[i].FileID == id {
			w.episodes[i].FileID = 0
		}
	}
	return nil
}

// Disks answers for Radarr and Sonarr alike, whose root folders are on the
// same disk.
func (w *world) Disks(context.Context) ([]servarr.Disk, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.disksFail != nil {
		return nil, w.disksFail
	}
	return []servarr.Disk{{Folder: "/media/movies", Free: w.free, Total: diskSize}}, nil
}

func (w *world) setFree(free int64, fail error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.free, w.disksFail = free, fail
}

func joinInts(ids []int) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.Itoa(id)
	}
	return strings.Join(s, ",")
}

type fakeMembers []library.Member

func (f fakeMembers) Members(context.Context) ([]library.Member, error) { return f, nil }

type fakeNotifier struct {
	sent []library.Summary
	// disks are those told with each notification of suggestions.
	disks [][]library.Disk
	// low are the warnings of low free space.
	low []lowSpace
}

type lowSpace struct {
	disks     []library.Disk
	threshold int64
	sum       library.Summary
}

func (f *fakeNotifier) NotifySuggestions(_ context.Context, sum library.Summary, disks []library.Disk) error {
	f.sent = append(f.sent, sum)
	f.disks = append(f.disks, disks)
	return nil
}

func (f *fakeNotifier) NotifyLowSpace(_ context.Context, disks []library.Disk, threshold int64, sum library.Summary) error {
	f.low = append(f.low, lowSpace{disks: disks, threshold: threshold, sum: sum})
	return nil
}

type fixture struct {
	c     *Cleaner
	db    *store.Store
	world *world
	notes *fakeNotifier
	now   time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "arrumarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &fixture{db: db, world: newWorld(), notes: &fakeNotifier{}, now: start}
	f.c = &Cleaner{Store: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), now: func() time.Time { return f.now }}
	f.c.Configure(f.config())
	return f
}

func (f *fixture) config() Config {
	return Config{
		Plex:           f.world,
		Radarr:         f.world,
		Sonarr:         f.world,
		Members:        fakeMembers{owner, member},
		Notifier:       f.notes,
		Rules:          library.Rules{Idle: 90 * day, Postpone: 90 * day},
		NotifyInterval: 30 * day,
		LowSpace:       1e12,
	}
}

func (f *fixture) scan(t *testing.T) {
	t.Helper()
	if err := f.c.scanAndNotify(context.Background(), f.config()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) suggested(t *testing.T) []library.Key {
	t.Helper()
	list, err := f.c.Suggestions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	keys := []library.Key{}
	for _, s := range list.Suggestions {
		keys = append(keys, s.Key)
	}
	return keys
}

// drain processes the queue, as Run does.
func (f *fixture) drain(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for {
		d, found, err := f.db.NextQueued(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			return
		}
		f.c.process(ctx, f.config(), d)
	}
}

func (f *fixture) queue(t *testing.T) []string {
	t.Helper()
	list, err := f.c.Suggestions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range list.Queue {
		got = append(got, d.Title+": "+string(d.Status)+" "+d.Error)
	}
	return got
}

func TestNotifications(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.scan(t)
	want := library.Summary{Count: 3, New: 3, Size: 100e9, Movies: 2, MoviesSize: 90e9, Seasons: 1, SeasonsSize: 10e9}
	if len(f.notes.sent) != 1 || f.notes.sent[0] != want {
		t.Fatalf("notifications = %+v, want %+v, as soon as there are suggestions", f.notes.sent, want)
	}

	f.now = start.Add(40 * day)
	f.scan(t)
	if len(f.notes.sent) != 1 {
		t.Errorf("notified again with nothing new")
	}

	// Postponed, it comes back new once the postponement is over.
	if err := f.c.Postpone(ctx, []library.Key{matrix}); err != nil {
		t.Fatal(err)
	}
	if got := f.suggested(t); !reflect.DeepEqual(got, []library.Key{dune, season1}) {
		t.Errorf("suggestions once postponed = %v", got)
	}
	f.now = start.Add(131 * day)
	f.scan(t)
	if len(f.notes.sent) != 2 || f.notes.sent[1].New != 1 {
		t.Errorf("notifications = %+v, want The Matrix new again", f.notes.sent)
	}

	// Something new, too soon after the last notification.
	f.world.mu.Lock()
	f.world.movies = append(f.world.movies, servarr.Movie{ID: 9, TMDBID: 1, Title: "New", HasFile: true, Size: 1e9})
	f.world.mu.Unlock()
	f.now = start.Add(140 * day)
	f.scan(t)
	if len(f.notes.sent) != 2 {
		t.Errorf("notified sooner than the interval")
	}
}

func TestDeletions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.scan(t)
	if err := f.c.Delete(ctx, []library.Key{season1, matrix, season1}); err != nil {
		t.Fatal(err)
	}
	if got := f.suggested(t); !reflect.DeepEqual(got, []library.Key{dune}) {
		t.Errorf("suggestions once queued = %v, want the rest", got)
	}
	var nse *NotSuggestedError
	if err := f.c.Delete(ctx, []library.Key{matrix}); !errors.As(err, &nse) {
		t.Errorf("queuing again = %v, want not suggested", err)
	}

	f.drain(t)
	wantCalls := []string{
		"sonarr: unmonitor episodes 11,12",
		"sonarr: delete file 101",
		"sonarr: delete file 102",
		"radarr: delete movie 7",
	}
	if !reflect.DeepEqual(f.world.calls, wantCalls) {
		t.Errorf("calls = %q, want %q", f.world.calls, wantCalls)
	}
	wantQueue := []string{"Ted Lasso · Season 1: deleted ", "The Matrix (1999): deleted "}
	if got := f.queue(t); !reflect.DeepEqual(got, wantQueue) {
		t.Errorf("queue = %q, want %q", got, wantQueue)
	}
	if got := f.suggested(t); !reflect.DeepEqual(got, []library.Key{dune}) {
		t.Errorf("suggestions once deleted = %v, want the rest", got)
	}
	freed, _ := f.db.Freed(ctx)
	if freed != 40e9 {
		t.Errorf("freed %d, want 40 GB", freed)
	}

	// The finished ones leave the queue shown after a day.
	f.now = start.Add(25 * time.Hour)
	if got := f.queue(t); len(got) != 0 {
		t.Errorf("queue a day later = %q, want empty", got)
	}
}

func TestDeletionChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.scan(t)
	if err := f.c.Delete(ctx, []library.Key{matrix, dune, season1}); err != nil {
		t.Fatal(err)
	}
	f.world.mu.Lock()
	f.world.play(5, "10", member, 2) // The Matrix, watched again
	f.world.playing = []string{"22"} // Ted Lasso, being played
	f.world.failing = errors.New("radarr: DELETE movie/8: unexpected status 500")
	f.world.mu.Unlock()
	// The deletions are checked against a new scan.
	f.now = start.Add(2 * time.Minute)
	f.drain(t)

	want := []string{
		"The Matrix (1999): skipped Watched again on 30 Nov 2026, less than 90 days ago.",
		"Dune (2021): failed radarr: DELETE movie/8: unexpected status 500",
		"Ted Lasso · Season 1: skipped Someone was playing it.",
	}
	if got := f.queue(t); !reflect.DeepEqual(got, want) {
		t.Errorf("queue = %q, want %q", got, want)
	}
	list, _ := f.c.Suggestions(ctx)
	if len(list.Suggestions) != 2 || list.Suggestions[0].Key != dune || list.Suggestions[0].Failure == nil {
		t.Errorf("suggestions = %+v, want Dune back with its failure, and Ted Lasso", list.Suggestions)
	}
	if len(f.world.calls) > 0 {
		t.Errorf("calls = %q, want nothing deleted", f.world.calls)
	}
}

func TestUnqueue(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.scan(t)
	if err := f.c.Delete(ctx, []library.Key{matrix, dune}); err != nil {
		t.Fatal(err)
	}
	list, _ := f.c.Suggestions(ctx)
	if err := f.c.Unqueue(ctx, list.Queue[1].ID); err != nil {
		t.Fatal(err)
	}
	if started, _ := f.db.StartDeletion(ctx, list.Queue[0].ID); !started {
		t.Fatal("couldn't start")
	}
	if err := f.c.Unqueue(ctx, list.Queue[0].ID); !errors.Is(err, ErrNotQueued) {
		t.Errorf("removing a deletion under way = %v, want ErrNotQueued", err)
	}
	if err := f.c.Unqueue(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing no deletion = %v, want ErrNotFound", err)
	}
	if got := f.suggested(t); !reflect.DeepEqual(got, []library.Key{dune, season1}) {
		t.Errorf("suggestions = %v, want Dune back", got)
	}
}

func TestKeep(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.scan(t)
	if err := f.c.Keep(ctx, season1, true); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Postpone(ctx, []library.Key{dune}); err != nil {
		t.Fatal(err)
	}
	if got := f.suggested(t); !reflect.DeepEqual(got, []library.Key{matrix}) {
		t.Errorf("suggestions = %v", got)
	}
	ds, err := f.c.Decisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Kept) != 1 || ds.Kept[0].Key != library.SeriesKey(383203) || ds.Kept[0].Title != "Ted Lasso" {
		t.Errorf("kept = %+v, want the series", ds.Kept)
	}
	if len(ds.Postponed) != 1 || !ds.Postponed[0].Until.Equal(start.Add(90*day)) {
		t.Errorf("postponed = %+v", ds.Postponed)
	}
	if err := f.c.Unkeep(ctx, library.SeriesKey(383203)); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Unpostpone(ctx, dune); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Unpostpone(ctx, dune); !errors.Is(err, ErrNotFound) {
		t.Errorf("undoing twice = %v, want ErrNotFound", err)
	}
	if got := f.suggested(t); len(got) != 3 {
		t.Errorf("suggestions once undone = %v", got)
	}
}

func TestEmptySeries(t *testing.T) {
	dave := library.SeriesKey(1)
	f := newFixture(t)
	ctx := context.Background()
	f.scan(t)
	list, _ := f.c.Suggestions(ctx)
	if want := []library.EmptySeries{{SonarrID: 98, TVDBID: 1, Title: "Dave", Year: 2020, Seasons: 3}}; !reflect.DeepEqual(list.Empty, want) {
		t.Fatalf("empty series = %+v, want %+v", list.Empty, want)
	}
	var nse *NotSuggestedError
	if err := f.c.Delete(ctx, []library.Key{library.SeriesKey(383203)}); !errors.As(err, &nse) {
		t.Errorf("removing a series with files = %v, want NotSuggestedError", err)
	}

	if err := f.c.Delete(ctx, []library.Key{dave}); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.c.Suggestions(ctx); len(list.Empty) != 0 {
		t.Errorf("empty series once queued = %+v", list.Empty)
	}
	f.drain(t)
	if want := []string{"sonarr: delete series 98"}; !reflect.DeepEqual(f.world.calls, want) {
		t.Errorf("calls = %q, want %q", f.world.calls, want)
	}
	if got := f.queue(t); !reflect.DeepEqual(got, []string{"Dave (2020): deleted "}) {
		t.Errorf("queue = %q", got)
	}
	if list, _ := f.c.Suggestions(ctx); len(list.Empty) != 0 {
		t.Errorf("empty series once removed = %+v", list.Empty)
	}
}

func TestEmptySeriesNoLonger(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.scan(t)
	if err := f.c.Delete(ctx, []library.Key{library.SeriesKey(1)}); err != nil {
		t.Fatal(err)
	}
	// Added again meanwhile: Sonarr looks for its episodes.
	f.world.mu.Lock()
	f.world.daveMonitored = true
	f.world.mu.Unlock()
	f.now = start.Add(2 * time.Minute)
	f.drain(t)
	if got := f.queue(t); len(got) != 1 || !strings.HasPrefix(got[0], "Dave (2020): skipped It isn't empty anymore") {
		t.Errorf("queue = %q, want it left alone", got)
	}
	if len(f.world.calls) > 0 {
		t.Errorf("calls = %q, want none", f.world.calls)
	}
}

func TestRequeue(t *testing.T) {
	busy := fmt.Errorf("radarr: DELETE movie/8: %w", &httpjson.StatusError{StatusCode: 500, Body: `{"message": "database is locked"}`})
	t.Run("busy once", func(t *testing.T) {
		f := newFixture(t)
		ctx := context.Background()
		f.scan(t)
		if err := f.c.Delete(ctx, []library.Key{dune, matrix}); err != nil {
			t.Fatal(err)
		}
		f.world.mu.Lock()
		f.world.failing, f.world.failTimes = busy, 1
		f.world.mu.Unlock()
		f.drain(t)
		// Dune failed, went to the end, after The Matrix, then was deleted.
		if want := []string{"radarr: delete movie 7", "radarr: delete movie 8"}; !reflect.DeepEqual(f.world.calls, want) {
			t.Errorf("calls = %q, want %q", f.world.calls, want)
		}
		if got := f.queue(t); !reflect.DeepEqual(got, []string{"The Matrix (1999): deleted ", "Dune (2021): deleted "}) {
			t.Errorf("queue = %q, want Dune last, deleted", got)
		}
	})

	t.Run("busy for good", func(t *testing.T) {
		f := newFixture(t)
		ctx := context.Background()
		f.scan(t)
		if err := f.c.Delete(ctx, []library.Key{dune}); err != nil {
			t.Fatal(err)
		}
		f.world.mu.Lock()
		f.world.failing = busy
		f.world.mu.Unlock()
		f.drain(t)
		got := f.queue(t)
		if len(got) != 1 || got[0] != "Dune (2021): failed radarr: DELETE movie/8: unexpected status 500: database is locked" {
			t.Errorf("queue = %q, want failed after %d requeues", got, maxRequeues)
		}
	})

	t.Run("not passing", func(t *testing.T) {
		f := newFixture(t)
		ctx := context.Background()
		f.scan(t)
		if err := f.c.Delete(ctx, []library.Key{dune}); err != nil {
			t.Fatal(err)
		}
		f.world.mu.Lock()
		f.world.failing = errors.New("radarr: DELETE movie/8: unexpected status 400")
		f.world.mu.Unlock()
		f.drain(t)
		list, _ := f.c.Suggestions(ctx)
		if len(list.Queue) != 1 || list.Queue[0].Status != library.StatusFailed || list.Queue[0].Requeues != 0 {
			t.Errorf("queue = %+v, want failed at once", list.Queue)
		}
	})
}

func TestHalfDeleted(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.scan(t)
	if err := f.c.Delete(ctx, []library.Key{season1}); err != nil {
		t.Fatal(err)
	}
	// Sonarr busy on the second file: the first is gone already.
	f.world.mu.Lock()
	f.world.fileFails = map[int]error{102: &httpjson.StatusError{StatusCode: 500, Body: `{"message": "database is locked"}`}}
	f.world.mu.Unlock()
	d, _, _ := f.db.NextQueued(ctx)
	f.c.process(ctx, f.config(), d)

	// Plex forgot the play of the episode deleted: the season no longer
	// looks watched whole, but its deletion is finished.
	f.now = start.Add(2 * time.Minute)
	d, found, _ := f.db.NextQueued(ctx)
	if !found || !d.Begun || d.Requeues != 1 {
		t.Fatalf("next = %+v, %v, want the season, begun, queued again", d, found)
	}
	f.c.process(ctx, f.config(), d)
	if got := f.queue(t); !reflect.DeepEqual(got, []string{"Ted Lasso · Season 1: deleted "}) {
		t.Errorf("queue = %q, want it deleted", got)
	}
	if want := []string{
		"sonarr: unmonitor episodes 11,12", "sonarr: delete file 101",
		"sonarr: unmonitor episodes 11,12", "sonarr: delete file 102",
	}; !reflect.DeepEqual(f.world.calls, want) {
		t.Errorf("calls = %q, want %q", f.world.calls, want)
	}
}

func TestLowSpace(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	disk := func(free int64) []library.Disk {
		return []library.Disk{{Free: free, Total: diskSize, Movies: true, TV: true}}
	}

	f.scan(t)
	if len(f.notes.low) != 0 {
		t.Errorf("warnings with 1.5 TB free = %+v, want none", f.notes.low)
	}
	if len(f.notes.disks) != 1 || !reflect.DeepEqual(f.notes.disks[0], disk(1.5e12)) {
		t.Errorf("disks told with the suggestions = %+v, want %+v", f.notes.disks, disk(1.5e12))
	}
	list, err := f.c.Suggestions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.Disks, disk(1.5e12)) || list.LowSpace != 1e12 {
		t.Errorf("list's disks = %+v, below %d", list.Disks, list.LowSpace)
	}

	// Downloads fill it.
	f.world.setFree(950e9, nil)
	f.scan(t)
	f.scan(t)
	want := lowSpace{disks: disk(950e9), threshold: 1e12, sum: library.Summary{Count: 3, Size: 100e9, Movies: 2, MoviesSize: 90e9, Seasons: 1, SeasonsSize: 10e9}}
	if len(f.notes.low) != 1 || !reflect.DeepEqual(f.notes.low[0], want) {
		t.Errorf("warnings = %+v, want once %+v", f.notes.low, want)
	}

	// When it can't be read, the last reading stands.
	f.world.setFree(2e12, errors.New("radarr: refused"))
	f.scan(t)
	if list, _ := f.c.Suggestions(ctx); !reflect.DeepEqual(list.Disks, disk(950e9)) {
		t.Errorf("disks once unreadable = %+v, want the last read", list.Disks)
	}
	if warned, _ := f.db.LowSpaceWarned(ctx); !warned {
		t.Error("an unreadable disk took the warning back")
	}

	// Deleting Dune frees 60 GB, which the reading after the deletions
	// sees.
	f.world.setFree(950e9, nil)
	if err := f.c.Delete(ctx, []library.Key{dune}); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
	f.c.readDisks(ctx, f.config())
	f.c.checkSpace(ctx, f.config())
	if list, _ := f.c.Suggestions(ctx); !reflect.DeepEqual(list.Disks, disk(1.01e12)) {
		t.Errorf("disks once Dune was deleted = %+v", list.Disks)
	}
	if warned, _ := f.db.LowSpaceWarned(ctx); warned {
		t.Error("the warning stands once there is enough free space again")
	}

	// It runs low again.
	f.world.setFree(800e9, nil)
	f.scan(t)
	if len(f.notes.low) != 2 || f.notes.low[1].sum.Count != 2 {
		t.Errorf("warnings = %+v, want a second one, of 2 suggestions", f.notes.low)
	}

	// Never, with no threshold.
	cfg := f.config()
	cfg.LowSpace = 0
	f.c.Configure(cfg)
	f.world.setFree(1e9, nil)
	if err := f.c.scanAndNotify(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if len(f.notes.low) != 2 {
		t.Errorf("warnings without a threshold = %+v", f.notes.low[2:])
	}
}
