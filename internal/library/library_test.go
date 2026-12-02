package library

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

var (
	now   = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	owner = Member{AccountID: 1, Name: "owner"}
	other = Member{AccountID: 2000002, Name: "other"}
	rules = Rules{Idle: 90 * day, Postpone: 90 * day}
)

const day = 24 * time.Hour

func daysAgo(n int) time.Time {
	return now.Add(-time.Duration(n) * day)
}

func plays(m Member, days ...int) []Play {
	var ps []Play
	for _, d := range days {
		ps = append(ps, Play{AccountID: m.AccountID, At: daysAgo(d)})
	}
	return ps
}

// season returns a season of the given episodes, all aired, with files,
// played as each says.
func season(n int, episodes ...[]Play) SeasonInfo {
	s := SeasonInfo{Number: n, Size: int64(len(episodes)) * 1e9}
	for i, ps := range episodes {
		s.Episodes = append(s.Episodes, Episode{
			SonarrID: n*100 + i + 1,
			Number:   i + 1,
			AiredAt:  daysAgo(400 - i),
			FileID:   n*1000 + i + 1,
			Plays:    ps,
		})
	}
	return s
}

func TestKeys(t *testing.T) {
	for k, want := range map[Key]Kind{
		MovieKey(603):          Movie,
		SeasonKey(383203, 3):   Season,
		SeriesKey(383203):      Series,
		"movie:":               "",
		"movie:01":             "",
		"movie:-1":             "",
		"season:383203":        "",
		"series:383203:1":      "",
		"episode:1":            "",
		"":                     "",
		"movie:603:1":          "",
		Key("season:12:0"):     Season,
		Key("movie:603 "):      "",
		Key("movie:6.03"):      "",
		Key("season:12:1:2"):   "",
		Key("SEASON:383203:1"): "",
	} {
		if got := k.Kind(); got != want {
			t.Errorf("Key(%q).Kind() = %q, want %q", k, got, want)
		}
	}
	if got := SeasonKey(383203, 3).SeriesKey(); got != SeriesKey(383203) {
		t.Errorf("SeriesKey of a season = %q", got)
	}
	if got := MovieKey(603).SeriesKey(); got != "" {
		t.Errorf("SeriesKey of a movie = %q, want none", got)
	}
}

func TestEvaluateMovie(t *testing.T) {
	movie := MovieInfo{RadarrID: 7, TMDBID: 603, Title: "The Matrix", Year: 1999, HasFile: true, Size: 30e9}
	key := MovieKey(603)
	tests := []struct {
		name   string
		plays  []Play
		noFile bool
		d      Decisions
		want   Reason
	}{
		{name: "never watched", want: Unwatched},
		{name: "watched long ago", plays: plays(owner, 200)},
		{name: "watched by another member", plays: plays(other, 91)},
		{name: "watched again lately", plays: append(plays(owner, 200), plays(other, 30)...), want: WatchedRecently},
		{name: "exactly the idle period", plays: plays(owner, 90), want: WatchedRecently},
		{name: "no file", plays: plays(owner, 200), noFile: true, want: NoFiles},
		{name: "kept", plays: plays(owner, 200), d: Decisions{Kept: map[Key]bool{key: true}}, want: Kept},
		{name: "postponed lately", plays: plays(owner, 200), d: Decisions{Postponed: map[Key]time.Time{key: daysAgo(10)}}, want: Postponed},
		{name: "postponed long ago", plays: plays(owner, 200), d: Decisions{Postponed: map[Key]time.Time{key: daysAgo(91)}}},
		{name: "queued", plays: plays(owner, 200), d: Decisions{Queued: map[Key]bool{key: true}}, want: InQueue},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := movie
			m.Plays = tt.plays
			m.HasFile = !tt.noFile
			snap := &Snapshot{At: now, Members: []Member{owner, other}, Movies: []MovieInfo{m}}
			it, ok := snap.Item(key, now)
			if !ok {
				t.Fatal("the movie isn't an item")
			}
			s, reason := Evaluate(it, tt.d, rules, now)
			if reason != tt.want {
				t.Fatalf("reason = %q, want %q", reason, tt.want)
			}
			if tt.want == "" && it.Name() != "The Matrix (1999)" {
				t.Errorf("name = %q", it.Name())
			}
			if last := tt.plays; len(last) > 0 && s.LastPlayed.IsZero() {
				t.Errorf("no last play")
			}
		})
	}
}

func TestEvaluateSeason(t *testing.T) {
	both := func(days int) []Play { return append(plays(owner, days), plays(other, days+1)...) }
	tests := []struct {
		name   string
		series SeriesInfo
		want   Reason
	}{
		{
			name:   "watched whole by a member, ended",
			series: SeriesInfo{Ended: true, Seasons: []SeasonInfo{season(1, plays(owner, 300), plays(owner, 299))}},
		},
		{
			name:   "a later season exists",
			series: SeriesInfo{Seasons: []SeasonInfo{season(1, both(300), both(299)), season(2)}},
		},
		{
			name:   "last season of a running series, all aired episodes watched",
			series: SeriesInfo{Seasons: []SeasonInfo{season(1, both(300), both(299))}},
			want:   Airing,
		},
		{
			name: "an episode yet to air",
			series: func() SeriesInfo {
				s := season(1, both(300), nil)
				s.Episodes[1].AiredAt = now.Add(day)
				return SeriesInfo{Ended: true, Seasons: []SeasonInfo{s}}
			}(),
			want: Airing,
		},
		{
			name: "an episode with no air date",
			series: func() SeriesInfo {
				s := season(1, both(300), nil)
				s.Episodes[1].AiredAt = time.Time{}
				return SeriesInfo{Ended: true, Seasons: []SeasonInfo{s}}
			}(),
			want: Airing,
		},
		{
			name:   "each member watched part of it",
			series: SeriesInfo{Ended: true, Seasons: []SeasonInfo{season(1, plays(owner, 300), plays(other, 300))}},
			want:   Unwatched,
		},
		{
			name: "an episode never downloaded, so never watched",
			series: func() SeriesInfo {
				s := season(1, plays(owner, 300), nil)
				s.Episodes[1].FileID = 0
				return SeriesInfo{Ended: true, Seasons: []SeasonInfo{s}}
			}(),
			want: Unwatched,
		},
		{
			name:   "an episode watched again lately, by a member who hadn't watched it whole",
			series: SeriesInfo{Ended: true, Seasons: []SeasonInfo{season(1, plays(owner, 300), append(plays(owner, 300), plays(other, 5)...))}},
			want:   WatchedRecently,
		},
		{
			name: "no files left",
			series: func() SeriesInfo {
				s := season(1, plays(owner, 300))
				s.Episodes[0].FileID = 0
				return SeriesInfo{Ended: true, Seasons: []SeasonInfo{s}}
			}(),
			want: NoFiles,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sr := tt.series
			sr.TVDBID, sr.Title, sr.SonarrID = 383203, "Ted Lasso", 99
			snap := &Snapshot{At: now, Members: []Member{owner, other}, Series: []SeriesInfo{sr}}
			it, ok := snap.Item(SeasonKey(383203, 1), now)
			if !ok {
				t.Fatal("the season isn't an item")
			}
			if _, reason := Evaluate(it, Decisions{}, rules, now); reason != tt.want {
				t.Errorf("reason = %q, want %q", reason, tt.want)
			}
		})
	}
}

func TestSeasonItem(t *testing.T) {
	sr := SeriesInfo{SonarrID: 99, TVDBID: 383203, Title: "Ted Lasso", Ended: true, Seasons: []SeasonInfo{
		season(3, append(plays(owner, 300), plays(other, 120)...), plays(owner, 299), plays(owner, 298, 150)),
	}}
	snap := &Snapshot{At: now, Members: []Member{owner, other}, Series: []SeriesInfo{sr}}
	it, ok := snap.Item(SeasonKey(383203, 3), now)
	if !ok {
		t.Fatal("no season 3")
	}
	if it.Name() != "Ted Lasso · Season 3" || it.Episodes != 3 || it.Size != 3e9 || !it.HasFiles || !it.Finished {
		t.Errorf("item = %+v", it)
	}
	if !reflect.DeepEqual(it.EpisodeIDs, []int{301, 302, 303}) || !reflect.DeepEqual(it.FileIDs, []int{3001, 3002, 3003}) {
		t.Errorf("episodes %v, files %v", it.EpisodeIDs, it.FileIDs)
	}
	want := []Viewing{
		{Member: owner, Played: 3, Last: daysAgo(150)},
		{Member: other, Played: 1, Last: daysAgo(120)},
	}
	if !reflect.DeepEqual(it.Viewings, want) {
		t.Errorf("viewings = %+v, want %+v", it.Viewings, want)
	}
	if !it.Watched(it.Viewings[0]) || it.Watched(it.Viewings[1]) {
		t.Errorf("watched by the owner only, as told")
	}
	if !it.LastPlayed().Equal(daysAgo(120)) {
		t.Errorf("last played %v, want the other's play", it.LastPlayed())
	}
}

func TestKeptSeries(t *testing.T) {
	sr := SeriesInfo{TVDBID: 383203, Title: "Ted Lasso", Ended: true, Seasons: []SeasonInfo{season(1, plays(owner, 300))}}
	snap := &Snapshot{At: now, Members: []Member{owner}, Series: []SeriesInfo{sr}}
	it, _ := snap.Item(SeasonKey(383203, 1), now)
	if _, reason := Evaluate(it, Decisions{Kept: map[Key]bool{SeriesKey(383203): true}}, rules, now); reason != Kept {
		t.Errorf("reason = %q, want kept with its series", reason)
	}
	if _, reason := Evaluate(it, Decisions{Kept: map[Key]bool{SeasonKey(383203, 2): true}}, rules, now); reason != "" {
		t.Errorf("reason = %q, want suggested: another season is kept", reason)
	}
}

func TestSuggest(t *testing.T) {
	snap := &Snapshot{
		At:      now,
		Members: []Member{owner, other},
		Movies: []MovieInfo{
			{TMDBID: 1, Title: "Small", HasFile: true, Size: 5e9, Plays: plays(owner, 200)},
			{TMDBID: 2, Title: "Big", HasFile: true, Size: 50e9, Plays: plays(other, 200)},
			{TMDBID: 3, Title: "Unwatched", HasFile: true, Size: 80e9},
			{TMDBID: 4, Title: "Recent", HasFile: true, Size: 90e9, Plays: plays(owner, 3)},
		},
		Series: []SeriesInfo{{TVDBID: 9, Title: "Show", Ended: true, Seasons: []SeasonInfo{
			season(1, plays(owner, 300), plays(owner, 300)),
			season(2, plays(owner, 300)),
		}}},
	}
	var got []Key
	for _, s := range Suggest(snap, Decisions{Kept: map[Key]bool{SeasonKey(9, 2): true}}, rules, now) {
		got = append(got, s.Key)
	}
	want := []Key{MovieKey(2), MovieKey(1), SeasonKey(9, 1)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("suggestions = %v, want %v, those that free the most first", got, want)
	}

	sum := Summarize(Suggest(snap, Decisions{}, rules, now), func(k Key) bool { return k != MovieKey(2) })
	wantSum := Summary{Count: 4, New: 3, Size: 58e9, Movies: 2, MoviesSize: 55e9, Seasons: 2, SeasonsSize: 3e9}
	if sum != wantSum {
		t.Errorf("summary = %+v, want %+v", sum, wantSum)
	}
}

func TestWithout(t *testing.T) {
	snap := &Snapshot{
		At:      now,
		Members: []Member{owner},
		Movies:  []MovieInfo{{TMDBID: 1, HasFile: true, Size: 5e9, Plays: plays(owner, 200)}},
		Series:  []SeriesInfo{{TVDBID: 9, Ended: true, Seasons: []SeasonInfo{season(1, plays(owner, 300)), season(2, plays(owner, 300))}}},
	}
	gone := snap.Without(MovieKey(1)).Without(SeasonKey(9, 1))
	if len(Suggest(gone, Decisions{}, rules, now)) != 1 {
		t.Errorf("suggestions once deleted = %v, want season 2 only", Suggest(gone, Decisions{}, rules, now))
	}
	if len(Suggest(snap, Decisions{}, rules, now)) != 3 {
		t.Errorf("the original snapshot changed")
	}
}

func TestSeriesState(t *testing.T) {
	sr := SeriesInfo{TVDBID: 9, Title: "Show", Ended: true, Seasons: []SeasonInfo{
		season(1, plays(owner, 300)),
		season(2, plays(owner, 300)),
		season(3),
	}}
	sr.Seasons[2].Episodes = []Episode{{SonarrID: 1, Number: 1}} // known, never downloaded
	snap := &Snapshot{Series: []SeriesInfo{sr}}
	st, ok := snap.SeriesState(9)
	if !ok || st.LastSeason != 3 || !reflect.DeepEqual(st.SeasonsOnDisk, []int{1, 2}) {
		t.Fatalf("state = %+v", st)
	}
	deleting := func(keys ...Key) func(Key) bool {
		return func(k Key) bool { return slices.Contains(keys, k) }
	}
	// The last season, 3, was never downloaded, so never watched.
	if st.Removable(deleting(SeasonKey(9, 1), SeasonKey(9, 2))) {
		t.Error("removable without its last season")
	}

	sr.Seasons = sr.Seasons[:2]
	snap = &Snapshot{Series: []SeriesInfo{sr}}
	st, _ = snap.SeriesState(9)
	for _, tt := range []struct {
		name     string
		st       SeriesState
		deleting []Key
		want     bool
	}{
		{"all its seasons, the last included", st, []Key{SeasonKey(9, 1), SeasonKey(9, 2)}, true},
		{"the last, with another left", st, []Key{SeasonKey(9, 2)}, false},
		{"all but the last", st, []Key{SeasonKey(9, 1)}, false},
		{"still running", func() SeriesState { s := st; s.Ended = false; return s }(), []Key{SeasonKey(9, 1), SeasonKey(9, 2)}, false},
		{"specials left", func() SeriesState { s := st; s.SpecialsOnDisk = true; return s }(), []Key{SeasonKey(9, 1), SeasonKey(9, 2)}, false},
	} {
		if got := tt.st.Removable(deleting(tt.deleting...)); got != tt.want {
			t.Errorf("%s: removable = %v, want %v", tt.name, got, tt.want)
		}
	}
	if k := SeasonKey(9, 2); k.TVDBID() != 9 || SeriesKey(9).TVDBID() != 9 || MovieKey(9).TVDBID() != 0 {
		t.Error("TVDBID of keys")
	}
}
