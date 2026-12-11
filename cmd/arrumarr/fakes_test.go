package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	plexToken     = "plex-secret"
	radarrKey     = "radarr-secret"
	sonarrKey     = "sonarr-secret"
	telegramToken = "123:telegram-secret"
	telegramChat  = -1001234567890

	ownerID   = 1000001
	partnerID = 2000002
	friendID  = 3000003
	lasso     = "/media/tv/Ted Lasso (2020)"
)

// fakeServices impersonates Plex, plex.tv, Radarr, Sonarr and Telegram, over
// the same library, and fails any request to another host.
type fakeServices struct {
	t   *testing.T
	mux *http.ServeMux

	mu       sync.Mutex
	history  []historyEntry
	movies   []fakeMovie
	episodes []fakeEpisode
	playing  []string
	messages []string
	// daveRemoved is true once Dave, an ended series with nothing on disk
	// nor monitored, is removed from Sonarr.
	daveRemoved bool
	// clientID is the X-Plex-Client-Identifier every request to Plex and
	// plex.tv must carry, and pinApproved whether the owner let the PIN
	// sign in.
	clientID    string
	pinApproved bool
	// calls lists the requests that changed something.
	calls []string
	// free is the free space of the disk of /media, which deletions free.
	free int64
}

// mediaDisk is the size of the disk of /media.
const mediaDisk = 2e12

type historyEntry struct {
	id        int
	ratingKey string
	accountID int
	at        time.Time
}

type fakeMovie struct {
	id, tmdbID int
	ratingKey  string
	title      string
	size       int64
	monitored  bool
}

type fakeEpisode struct {
	id, season, number, fileID int
	ratingKey                  string
	size                       int64
	monitored                  bool
}

func (e fakeEpisode) path() string {
	return fmt.Sprintf("%s/Season %02d/Ted Lasso (2020) - S%02dE%02d.mkv", lasso, e.season, e.season, e.number)
}

func newFakeServices(t *testing.T) *fakeServices {
	f := &fakeServices{t: t, free: 950e9}
	f.movies = []fakeMovie{
		{id: 1, tmdbID: 603, ratingKey: "101", title: "The Matrix", size: 30e9, monitored: true},
		{id: 2, tmdbID: 438631, ratingKey: "102", title: "Dune", size: 60e9, monitored: true},
		{id: 3, tmdbID: 27205, ratingKey: "103", title: "Inception", size: 20e9, monitored: true},
	}
	for i, e := range []fakeEpisode{{season: 1, number: 1}, {season: 1, number: 2}, {season: 2, number: 1}, {season: 2, number: 2}} {
		e.id, e.fileID, e.ratingKey, e.size, e.monitored = 11+i, 201+i, strconv.Itoa(201+i), 5e9, true
		f.episodes = append(f.episodes, e)
	}
	f.history = []historyEntry{
		{id: 1, ratingKey: "101", accountID: 1, at: daysAgo(200)},
		{id: 2, ratingKey: "102", accountID: friendID, at: daysAgo(10)},
		{id: 3, ratingKey: "102", accountID: partnerID, at: daysAgo(150)},
		{id: 4, ratingKey: "201", accountID: 1, at: daysAgo(300)},
		{id: 5, ratingKey: "202", accountID: 1, at: daysAgo(299)},
		{id: 6, ratingKey: "203", accountID: partnerID, at: daysAgo(100)},
		{id: 7, ratingKey: "", accountID: 1, at: daysAgo(50)},
	}

	f.mux = http.NewServeMux()
	f.mux.HandleFunc("GET plex.test/{$}", f.plex(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"MediaContainer": map[string]any{"friendlyName": "Living room", "version": "1.43.5", "myPlexUsername": "owner@example.com"}})
	}))
	f.mux.HandleFunc("GET plex.test/status/sessions/history/all", f.plex(f.plexHistory))
	f.mux.HandleFunc("GET plex.test/library/sections", f.plex(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"MediaContainer": map[string]any{"Directory": []any{
			map[string]any{"key": "1", "type": "movie"},
			map[string]any{"key": "2", "type": "show"},
			map[string]any{"key": "3", "type": "photo"},
		}}})
	}))
	f.mux.HandleFunc("GET plex.test/library/sections/{key}/all", f.plex(f.plexSection))
	f.mux.HandleFunc("GET plex.test/library/metadata/{rk}", f.plex(f.plexMetadata))
	f.mux.HandleFunc("GET plex.test/status/sessions", f.plex(func(w http.ResponseWriter, r *http.Request) {
		var md []any
		for _, rk := range f.playing {
			md = append(md, map[string]any{"ratingKey": rk})
		}
		writeJSON(w, map[string]any{"MediaContainer": map[string]any{"size": len(md), "Metadata": md}})
	}))
	f.mux.HandleFunc("GET plex.tv/api/v2/user", f.plex(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"id": ownerID, "title": "Owner", "username": "owner", "email": "owner@example.com"})
	}))
	f.mux.HandleFunc("POST plex.tv/api/v2/pins", f.client(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("strong") != "true" {
			f.t.Errorf("a PIN asked for with %s", r.URL.RawQuery)
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"id": 42, "code": "pin-code", "authToken": nil, "expiresAt": time.Now().Add(30 * time.Minute)})
	}))
	f.mux.HandleFunc("GET plex.tv/api/v2/pins/{id}", f.client(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != "42" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var token any
		if f.pinApproved {
			token = plexToken
		}
		writeJSON(w, map[string]any{"id": 42, "code": "pin-code", "authToken": token, "expiresAt": time.Now().Add(30 * time.Minute)})
	}))
	f.mux.HandleFunc("GET plex.tv/api/v2/home/users", f.plex(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"users": []any{
			map[string]any{"id": ownerID, "title": "Owner", "admin": true},
			map[string]any{"id": partnerID, "title": "Partner", "admin": false},
		}})
	}))

	f.mux.HandleFunc("GET radarr.test/api/v3/system/status", f.arr(radarrKey, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"appName": "Radarr", "version": "7.0.3"})
	}))
	f.mux.HandleFunc("GET radarr.test/api/v3/movie", f.arr(radarrKey, f.radarrMovies))
	f.mux.HandleFunc("PUT radarr.test/api/v3/movie/editor", f.arr(radarrKey, f.radarrEditor))
	f.mux.HandleFunc("GET radarr.test/api/v3/rootfolder", f.arr(radarrKey, f.rootFolder("/media/movies")))
	f.mux.HandleFunc("GET radarr.test/api/v3/diskspace", f.arr(radarrKey, f.diskSpace))
	f.mux.HandleFunc("DELETE radarr.test/api/v3/movie/{id}", f.arr(radarrKey, f.radarrDelete))

	f.mux.HandleFunc("GET sonarr.test/api/v3/system/status", f.arr(sonarrKey, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"appName": "Sonarr", "version": "5.0.0"})
	}))
	f.mux.HandleFunc("GET sonarr.test/api/v3/series", f.arr(sonarrKey, f.sonarrSeries))
	f.mux.HandleFunc("GET sonarr.test/api/v3/episode", f.arr(sonarrKey, f.sonarrEpisodes))
	f.mux.HandleFunc("GET sonarr.test/api/v3/episodefile", f.arr(sonarrKey, f.sonarrFiles))
	f.mux.HandleFunc("GET sonarr.test/api/v3/rootfolder", f.arr(sonarrKey, f.rootFolder("/media/tv")))
	f.mux.HandleFunc("GET sonarr.test/api/v3/diskspace", f.arr(sonarrKey, f.diskSpace))
	f.mux.HandleFunc("PUT sonarr.test/api/v3/episode/monitor", f.arr(sonarrKey, f.sonarrMonitor))
	f.mux.HandleFunc("DELETE sonarr.test/api/v3/episodefile/{id}", f.arr(sonarrKey, f.sonarrDeleteFile))
	f.mux.HandleFunc("DELETE sonarr.test/api/v3/series/{id}", f.arr(sonarrKey, f.sonarrDeleteSeries))

	f.mux.HandleFunc("POST api.telegram.org/{bot}/sendMessage", f.telegram)
	return f
}

func daysAgo(n int) time.Time {
	return time.Now().Add(-time.Duration(n) * 24 * time.Hour).Truncate(time.Second)
}

func (f *fakeServices) RoundTrip(req *http.Request) (*http.Response, error) {
	switch req.URL.Host {
	case "plex.test", "plex.tv", "radarr.test", "sonarr.test", "api.telegram.org":
	default:
		return nil, fmt.Errorf("unexpected request to %s", req.URL.Host)
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec.Result(), nil
}

// plex checks the token of a request to Plex or plex.tv, and serves it as
// client does.
func (f *fakeServices) plex(h http.HandlerFunc) http.HandlerFunc {
	return f.client(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != plexToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h(w, r)
	})
}

// client checks that a request to Plex or plex.tv tells who sends it, as
// the first did, and serves it with the lock held.
func (f *fakeServices) client(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.Header.Get("X-Plex-Client-Identifier")
		if f.clientID == "" {
			f.clientID = id
		}
		if id == "" || id != f.clientID || r.Header.Get("X-Plex-Product") != "Arrumarr" {
			f.t.Errorf("%s %s from client %q, product %q, want %q, Arrumarr", r.Method, r.URL.Path, id, r.Header.Get("X-Plex-Product"), f.clientID)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h(w, r)
	}
}

func (f *fakeServices) approvePin() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pinApproved = true
}

// arr checks the API key of a request to Radarr or Sonarr, and serves it
// with the lock held.
func (f *fakeServices) arr(key string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		h(w, r)
	}
}

func (f *fakeServices) plexHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("sort") != "viewedAt:asc" {
		f.t.Errorf("history sorted by %q", q.Get("sort"))
	}
	var since int64
	if v := q.Get("viewedAt>"); v != "" {
		since, _ = strconv.ParseInt(v, 10, 64)
	}
	entries := slices.Clone(f.history)
	slices.SortStableFunc(entries, func(a, b historyEntry) int { return a.at.Compare(b.at) })
	var md []any
	for _, e := range entries {
		if e.at.Unix() < since {
			continue
		}
		m := map[string]any{
			"historyKey": fmt.Sprintf("/status/sessions/history/%d", e.id),
			"accountID":  e.accountID,
			"viewedAt":   e.at.Unix(),
			"type":       "movie",
			"title":      "?",
		}
		if e.ratingKey != "" {
			m["ratingKey"] = e.ratingKey
		}
		if ep, ok := f.episode(e.ratingKey); ok {
			m["type"], m["grandparentTitle"], m["parentIndex"], m["index"] = "episode", "Ted Lasso", ep.season, ep.number
		}
		md = append(md, m)
	}
	writeJSON(w, map[string]any{"MediaContainer": page(md, q)})
}

// page returns the page of entries the query asks for, as Plex does.
func page(entries []any, q map[string][]string) map[string]any {
	start, _ := strconv.Atoi(first(q["X-Plex-Container-Start"]))
	size, err := strconv.Atoi(first(q["X-Plex-Container-Size"]))
	if err != nil {
		size = len(entries)
	}
	end := min(len(entries), start+size)
	start = min(start, end)
	return map[string]any{"size": end - start, "totalSize": len(entries), "Metadata": entries[start:end]}
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func (f *fakeServices) movieJSON(m fakeMovie) map[string]any {
	return map[string]any{
		"ratingKey": m.ratingKey,
		"type":      "movie",
		"Guid":      []any{map[string]any{"id": "imdb://tt1"}, map[string]any{"id": "tmdb://" + strconv.Itoa(m.tmdbID)}},
		"Media":     []any{map[string]any{"Part": []any{map[string]any{"file": "/media/movies/" + m.title + ".mkv"}}}},
	}
}

func (f *fakeServices) episodeJSON(e fakeEpisode) map[string]any {
	return map[string]any{
		"ratingKey":   e.ratingKey,
		"type":        "episode",
		"parentIndex": e.season,
		"index":       e.number,
		"Guid":        []any{map[string]any{"id": "tvdb://9" + strconv.Itoa(e.id)}},
		"Media":       []any{map[string]any{"Part": []any{map[string]any{"file": e.path()}}}},
	}
}

func (f *fakeServices) plexSection(w http.ResponseWriter, r *http.Request) {
	var md []any
	switch r.PathValue("key") {
	case "1":
		for _, m := range f.movies {
			md = append(md, f.movieJSON(m))
		}
	case "2":
		if r.URL.Query().Get("type") != "4" {
			f.t.Errorf("shows listed without their episodes")
		}
		for _, e := range f.episodes {
			md = append(md, f.episodeJSON(e))
		}
	default:
		f.t.Errorf("section %s listed", r.PathValue("key"))
	}
	writeJSON(w, map[string]any{"MediaContainer": page(md, r.URL.Query())})
}

func (f *fakeServices) plexMetadata(w http.ResponseWriter, r *http.Request) {
	rk := r.PathValue("rk")
	for _, m := range f.movies {
		if m.ratingKey == rk {
			writeJSON(w, map[string]any{"MediaContainer": map[string]any{"Metadata": []any{f.movieJSON(m)}}})
			return
		}
	}
	if e, ok := f.episode(rk); ok {
		writeJSON(w, map[string]any{"MediaContainer": map[string]any{"Metadata": []any{f.episodeJSON(e)}}})
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (f *fakeServices) episode(rk string) (fakeEpisode, bool) {
	i := slices.IndexFunc(f.episodes, func(e fakeEpisode) bool { return e.ratingKey == rk })
	if i < 0 || rk == "" {
		return fakeEpisode{}, false
	}
	return f.episodes[i], true
}

func (f *fakeServices) radarrMovies(w http.ResponseWriter, r *http.Request) {
	movies := []any{}
	for _, m := range f.movies {
		if id := r.URL.Query().Get("tmdbId"); id != "" && id != strconv.Itoa(m.tmdbID) {
			continue
		}
		movies = append(movies, map[string]any{
			"id": m.id, "tmdbId": m.tmdbID, "title": m.title, "year": 2000 + m.id,
			"monitored": m.monitored, "hasFile": true, "sizeOnDisk": m.size,
			"images": []any{map[string]any{"coverType": "poster", "remoteUrl": "https://image.tmdb.org/" + m.title + ".jpg"}},
		})
	}
	writeJSON(w, movies)
}

func (f *fakeServices) radarrEditor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MovieIDs  []int `json:"movieIds"`
		Monitored *bool `json:"monitored"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Monitored == nil || *req.Monitored {
		f.t.Errorf("movie editor asked for %+v, %v", req, err)
	}
	for i := range f.movies {
		if slices.Contains(req.MovieIDs, f.movies[i].id) {
			f.movies[i].monitored = false
			f.calls = append(f.calls, "radarr: unmonitor "+f.movies[i].title)
		}
	}
	writeJSON(w, []any{})
}

func (f *fakeServices) radarrDelete(w http.ResponseWriter, r *http.Request) {
	if q := r.URL.Query(); q.Get("deleteFiles") != "true" || q.Get("addImportExclusion") != "false" {
		f.t.Errorf("movie deleted with %s, want its files and no exclusion", r.URL.RawQuery)
	}
	id, _ := strconv.Atoi(r.PathValue("id"))
	i := slices.IndexFunc(f.movies, func(m fakeMovie) bool { return m.id == id })
	if i < 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.calls = append(f.calls, "radarr: delete "+f.movies[i].title)
	f.free += f.movies[i].size
	f.movies = slices.Delete(f.movies, i, i+1)
	w.WriteHeader(http.StatusOK)
}

func (f *fakeServices) sonarrSeries(w http.ResponseWriter, r *http.Request) {
	stats := map[int][2]int64{}
	for _, e := range f.episodes {
		if e.fileID != 0 {
			s := stats[e.season]
			stats[e.season] = [2]int64{s[0] + 1, s[1] + e.size}
		}
	}
	var seasons []any
	for _, n := range []int{0, 1, 2} {
		seasons = append(seasons, map[string]any{"seasonNumber": n, "statistics": map[string]any{"episodeFileCount": stats[n][0], "sizeOnDisk": stats[n][1]}})
	}
	shows := []any{map[string]any{
		"id": 99, "tvdbId": 383203, "title": "Ted Lasso", "year": 2020, "status": "ended", "ended": true,
		"path": lasso, "seasons": seasons,
		"images": []any{map[string]any{"coverType": "poster", "remoteUrl": "https://artworks.thetvdb.com/lasso.jpg"}},
	}}
	if !f.daveRemoved {
		shows = append(shows, map[string]any{
			"id": 98, "tvdbId": 1, "title": "Dave", "year": 2020, "status": "ended", "ended": true, "path": "/media/tv/Dave",
			"seasons": []any{map[string]any{"seasonNumber": 1, "statistics": map[string]any{"episodeFileCount": 0, "sizeOnDisk": 0}}},
		})
	}
	writeJSON(w, shows)
}

func (f *fakeServices) sonarrDeleteSeries(w http.ResponseWriter, r *http.Request) {
	if q := r.URL.Query(); q.Get("deleteFiles") != "true" || q.Get("addImportListExclusion") != "false" {
		f.t.Errorf("series removed with %s, want its folder and no exclusion", r.URL.RawQuery)
	}
	if r.PathValue("id") != "98" || f.daveRemoved {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.daveRemoved = true
	f.calls = append(f.calls, "sonarr: remove Dave")
	w.WriteHeader(http.StatusOK)
}

func (f *fakeServices) sonarrEpisodes(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Query().Get("seriesId") {
	case "99":
	case "98":
		writeJSON(w, []any{map[string]any{"id": 500, "seasonNumber": 1, "episodeNumber": 1, "hasFile": false, "monitored": false}})
		return
	default:
		writeJSON(w, []any{})
		return
	}
	var eps []any
	for _, e := range f.episodes {
		eps = append(eps, map[string]any{
			"id": e.id, "seasonNumber": e.season, "episodeNumber": e.number,
			"airDateUtc": daysAgo(1000 - e.id).Format(time.RFC3339),
			"hasFile":    e.fileID != 0, "episodeFileId": e.fileID, "monitored": e.monitored,
		})
	}
	writeJSON(w, eps)
}

func (f *fakeServices) sonarrFiles(w http.ResponseWriter, r *http.Request) {
	files := []any{}
	for _, e := range f.episodes {
		if e.fileID != 0 && r.URL.Query().Get("seriesId") == "99" {
			files = append(files, map[string]any{"id": e.fileID, "seasonNumber": e.season, "path": e.path(), "size": e.size})
		}
	}
	writeJSON(w, files)
}

func (f *fakeServices) sonarrMonitor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EpisodeIDs []int `json:"episodeIds"`
		Monitored  *bool `json:"monitored"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Monitored == nil || *req.Monitored {
		f.t.Errorf("episode monitor asked for %+v, %v", req, err)
	}
	var names []string
	for i, e := range f.episodes {
		if slices.Contains(req.EpisodeIDs, e.id) {
			f.episodes[i].monitored = false
			names = append(names, fmt.Sprintf("S%02dE%02d", e.season, e.number))
		}
	}
	f.calls = append(f.calls, "sonarr: unmonitor "+strings.Join(names, " "))
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, []any{})
}

func (f *fakeServices) sonarrDeleteFile(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	for i, e := range f.episodes {
		if e.fileID == id && id != 0 {
			f.episodes[i].fileID = 0
			f.free += e.size
			f.calls = append(f.calls, fmt.Sprintf("sonarr: delete S%02dE%02d", e.season, e.number))
			w.WriteHeader(http.StatusOK)
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
}

// rootFolder answers with the one root folder of Radarr or Sonarr, on the
// disk of /media.
func (f *fakeServices) rootFolder(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []any{map[string]any{"id": 1, "path": path, "accessible": true, "freeSpace": f.free}})
	}
}

// diskSpace answers as Radarr and Sonarr do in a container: its own file
// system, then its mounts.
func (f *fakeServices) diskSpace(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, []any{
		map[string]any{"path": "/", "label": "", "freeSpace": 20e9, "totalSpace": 60e9},
		map[string]any{"path": "/config", "label": "", "freeSpace": 20e9, "totalSpace": 60e9},
		map[string]any{"path": "/media", "label": "", "freeSpace": f.free, "totalSpace": mediaDisk},
	})
}

func (f *fakeServices) telegram(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("bot") != "bot"+telegramToken {
		writeJSON(w, map[string]any{"ok": false, "description": "Unauthorized"})
		return
	}
	var msg struct {
		ChatID int64  `json:"chat_id"`
		Text   string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || msg.ChatID != telegramChat {
		f.t.Errorf("message %+v, %v", msg, err)
	}
	f.mu.Lock()
	f.messages = append(f.messages, msg.Text)
	f.mu.Unlock()
	writeJSON(w, map[string]any{"ok": true})
}

func (f *fakeServices) play(rk string, accountID int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.history = append(f.history, historyEntry{id: len(f.history) + 1, ratingKey: rk, accountID: accountID, at: time.Now().Truncate(time.Second)})
}

func (f *fakeServices) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.messages)
}

func (f *fakeServices) changes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
