package scanner

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/plex"
	"github.com/rrvieira/arrumarr/internal/servarr"
)

var (
	now     = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	owner   = library.Member{AccountID: 1, Name: "owner"}
	member  = library.Member{AccountID: 2000002, Name: "member"}
	friend  = int64(3000003)
	lasso   = "/media/tv/Ted Lasso (2020)"
	episode = func(s, e int) string {
		return lasso + "/Season 0" + string(rune('0'+s)) + "/Ted Lasso - S0" + string(rune('0'+s)) + "E0" + string(rune('0'+e)) + ".mkv"
	}
)

type fakePlex struct {
	plays []plex.Play
	items []plex.Item
}

func (f fakePlex) History(context.Context, time.Time) ([]plex.Play, error) { return f.plays, nil }
func (f fakePlex) Library(context.Context) ([]plex.Item, error)            { return f.items, nil }

type fakeRadarr []servarr.Movie

func (f fakeRadarr) Movies(context.Context) ([]servarr.Movie, error) { return f, nil }

type fakeSonarr struct {
	series   []servarr.Series
	episodes map[int][]servarr.Episode
	files    map[int][]servarr.EpisodeFile
	asked    []int
}

func (f *fakeSonarr) Series(context.Context) ([]servarr.Series, error) { return f.series, nil }
func (f *fakeSonarr) Episodes(_ context.Context, id int) ([]servarr.Episode, error) {
	return f.episodes[id], nil
}
func (f *fakeSonarr) EpisodeFiles(_ context.Context, id int) ([]servarr.EpisodeFile, error) {
	f.asked = append(f.asked, id)
	return f.files[id], nil
}

type fakeMembers []library.Member

func (f fakeMembers) Members(context.Context) ([]library.Member, error) { return f, nil }

func at(days int) time.Time {
	return now.Add(-time.Duration(days) * 24 * time.Hour)
}

func TestScan(t *testing.T) {
	px := fakePlex{
		items: []plex.Item{
			{RatingKey: "10", Type: "movie", TMDBID: 603, Files: []string{"/media/movies/The Matrix.mkv"}},
			{RatingKey: "11", Type: "movie", TMDBID: 999, Files: []string{"/media/movies/Not in Radarr.mkv"}},
			// Plex numbers this one S04E10 and Sonarr S04E09: the file
			// tells.
			{RatingKey: "20", Type: "episode", Files: []string{episode(1, 1)}},
			{RatingKey: "21", Type: "episode", Files: []string{lasso + "/Season 01/../Season 01/Ted Lasso - S01E02.mkv"}},
			{RatingKey: "22", Type: "episode", Files: []string{lasso + "/Specials/Ted Lasso - S00E01.mkv"}},
		},
		plays: []plex.Play{
			{HistoryID: 1, RatingKey: "10", AccountID: owner.AccountID, At: at(200)},
			{HistoryID: 2, RatingKey: "10", AccountID: friend, At: at(10)},
			{HistoryID: 3, RatingKey: "", AccountID: owner.AccountID, At: at(9)},
			{HistoryID: 4, RatingKey: "20", AccountID: member.AccountID, At: at(150)},
			{HistoryID: 5, RatingKey: "21", AccountID: member.AccountID, At: at(149)},
			{HistoryID: 6, RatingKey: "22", AccountID: member.AccountID, At: at(148)},
			{HistoryID: 7, RatingKey: "11", AccountID: owner.AccountID, At: at(148)},
		},
	}
	radarr := fakeRadarr{{ID: 7, TMDBID: 603, Title: "The Matrix", Year: 1999, HasFile: true, Size: 30e9}}
	sonarr := &fakeSonarr{
		series: []servarr.Series{
			{ID: 99, TVDBID: 383203, Title: "Ted Lasso", Ended: true, Path: lasso, Seasons: []servarr.SeasonStats{
				{Number: 0, Files: 1, Size: 1e9}, {Number: 1, Files: 2, Size: 8e9},
			}},
			{ID: 100, TVDBID: 1, Title: "Nothing on disk", Seasons: []servarr.SeasonStats{{Number: 1}}},
			{ID: 101, TVDBID: 2, Title: "Dave", Year: 2020, Ended: true, Seasons: []servarr.SeasonStats{{Number: 0}, {Number: 1}, {Number: 2}}},
			{ID: 102, TVDBID: 3, Title: "Just added", Ended: true, Seasons: []servarr.SeasonStats{{Number: 1}}},
		},
		episodes: map[int][]servarr.Episode{
			101: {{ID: 50, Season: 1, Number: 1}},
			102: {{ID: 60, Season: 1, Number: 1, Monitored: true}},
			99: {
				{ID: 2, Season: 1, Number: 2, AiredAt: at(400), FileID: 12},
				{ID: 1, Season: 1, Number: 1, AiredAt: at(401), FileID: 11},
				{ID: 3, Season: 0, Number: 1, AiredAt: at(402), FileID: 13},
			}},
		files: map[int][]servarr.EpisodeFile{99: {
			{ID: 11, Season: 1, Path: episode(1, 1)},
			{ID: 12, Season: 1, Path: lasso + "/Season 01/Ted Lasso - S01E02.mkv"},
			{ID: 13, Season: 0, Path: lasso + "/Specials/Ted Lasso - S00E01.mkv"},
		}},
	}

	snap, err := Scan(context.Background(), Sources{Plex: px, Radarr: radarr, Sonarr: sonarr, Members: fakeMembers{owner, member}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sonarr.asked, []int{99}) {
		t.Errorf("Sonarr was asked for the files of %v, want only the series with files", sonarr.asked)
	}
	// Ended, with no file and no episode monitored; not the one just added,
	// whose episodes Sonarr looks for, nor the one still running.
	wantEmpty := []library.EmptySeries{{SonarrID: 101, TVDBID: 2, Title: "Dave", Year: 2020, Seasons: 2}}
	if !reflect.DeepEqual(snap.Empty, wantEmpty) {
		t.Errorf("empty series = %+v, want %+v", snap.Empty, wantEmpty)
	}
	if got := snap.Movies[0].Plays; !reflect.DeepEqual(got, []library.Play{{AccountID: owner.AccountID, At: at(200)}}) {
		t.Errorf("plays of the movie = %v, want the owner's only", got)
	}
	if len(snap.Series) != 1 || len(snap.Series[0].Seasons) != 1 {
		t.Fatalf("series = %+v, want Ted Lasso's season 1 only", snap.Series)
	}
	s1 := snap.Series[0].Seasons[0]
	if s1.Size != 8e9 || len(s1.Episodes) != 2 || s1.Episodes[0].Number != 1 {
		t.Fatalf("season 1 = %+v", s1)
	}
	for i, e := range s1.Episodes {
		if len(e.Plays) != 1 || e.Plays[0].AccountID != member.AccountID {
			t.Errorf("plays of episode %d = %v, want the member's", i+1, e.Plays)
		}
	}
	wantKeys := map[string]library.Key{
		"10": library.MovieKey(603),
		"20": library.SeasonKey(383203, 1),
		"21": library.SeasonKey(383203, 1),
	}
	if !reflect.DeepEqual(snap.RatingKeys, wantKeys) {
		t.Errorf("rating keys = %v, want %v", snap.RatingKeys, wantKeys)
	}

	got := library.Suggest(snap, library.Decisions{}, library.Rules{Idle: 90 * 24 * time.Hour}, now)
	if len(got) != 2 {
		t.Errorf("suggestions = %+v, want the movie and the season", got)
	}
}
