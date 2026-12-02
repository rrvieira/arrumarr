// Package server serves the web UI, where the owner decides what to delete
// and sets Arrumarr up, and the JSON API behind it.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rrvieira/arrumarr/internal/cleaner"
	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/plex"
	"github.com/rrvieira/arrumarr/internal/settings"
	"github.com/rrvieira/arrumarr/internal/store"
	"github.com/rrvieira/arrumarr/internal/watcher"
)

const (
	// maxBody bounds the size of request bodies.
	maxBody = 64 << 10
	// defaultLimit and maxLimit bound how many actions a page of the
	// history has.
	defaultLimit = 50
	maxLimit     = 200
)

// Cleaner suggests what to delete, and deletes what it is told.
type Cleaner interface {
	Status() cleaner.Status
	Refresh(ctx context.Context) error
	Suggestions(ctx context.Context) (cleaner.List, error)
	Delete(ctx context.Context, keys, removeSeries []library.Key) error
	Postpone(ctx context.Context, keys []library.Key) error
	Keep(ctx context.Context, key library.Key, wholeSeries bool) error
	Unkeep(ctx context.Context, key library.Key) error
	Unpostpone(ctx context.Context, key library.Key) error
	Unqueue(ctx context.Context, id int64) error
	Decisions(ctx context.Context) (cleaner.Decisions, error)
}

// Watcher unmonitors what the household watches.
type Watcher interface {
	Status() watcher.Status
	// Wake has it read Plex's history now.
	Wake()
}

// History is what Arrumarr did.
type History interface {
	Actions(ctx context.Context, f store.ActionFilter) ([]library.Action, bool, error)
	Freed(ctx context.Context) (int64, error)
}

// Household tells who lives in the house.
type Household interface {
	Last() []library.Member
}

// PlexServer is what a test of the connection to Plex finds.
type PlexServer struct {
	Name    string
	Version string
	Members []library.Member
}

// PlexSignIn is a sign-in to plex.tv under way: the owner lets it at URL.
type PlexSignIn struct {
	ID        int64
	URL       string
	ExpiresAt time.Time
}

// PlexAccount is what a sign-in to plex.tv got: a token of the account, and
// its name.
type PlexAccount struct {
	Token string
	Name  string
}

// SettingsService keeps the settings, and puts changes to them into effect.
type SettingsService interface {
	Settings() settings.Settings
	// UpdateSettings changes the settings to s, as settings.Settings.Update
	// does, and returns them as saved. It returns settings.Problems, and
	// changes nothing, when s cannot be used.
	UpdateSettings(ctx context.Context, s settings.Settings) (settings.Settings, error)
	// TestPlex reaches the Plex server at p, and plex.tv, with the saved
	// token when p has none. It returns settings.Problems when p cannot be
	// used.
	TestPlex(ctx context.Context, p settings.Plex) (PlexServer, error)
	// StartPlexSignIn asks plex.tv for a PIN to sign in with.
	StartPlexSignIn(ctx context.Context) (PlexSignIn, error)
	// CheckPlexSignIn tells whether the sign-in with the given ID is done,
	// with what it got once it is. It returns plex.ErrPinExpired for one
	// that isn't waiting.
	CheckPlexSignIn(ctx context.Context, id int64) (PlexAccount, bool, error)
	// TestService reaches Radarr or Sonarr, as field says, at svc, with the
	// saved API key when svc has none, and returns its version. It returns
	// settings.Problems when svc cannot be used.
	TestService(ctx context.Context, field string, svc settings.Service) (string, error)
	// TestTelegram sends a test message as t says, with the saved bot token
	// when t has none. It returns settings.Problems when t cannot be used.
	TestTelegram(ctx context.Context, t settings.Telegram) error
}

// Services are what the API relies on.
type Services struct {
	Cleaner   Cleaner
	Watcher   Watcher
	History   History
	Household Household
	Settings  SettingsService
}

type server struct {
	Services
	logger *slog.Logger
}

// New returns the handler of the web UI and of its API, which relies on svc.
// assets holds the built UI and must contain index.html.
func New(svc Services, assets fs.FS, logger *slog.Logger) (http.Handler, error) {
	ui, err := spa(assets)
	if err != nil {
		return nil, err
	}
	s := &server{Services: svc, logger: logger}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/refresh", s.refresh)
	mux.HandleFunc("GET /api/suggestions", s.suggestions)
	mux.HandleFunc("POST /api/suggestions/delete", s.delete)
	mux.HandleFunc("POST /api/suggestions/postpone", s.postpone)
	mux.HandleFunc("POST /api/suggestions/keep", s.keep)
	mux.HandleFunc("DELETE /api/queue/{id}", s.unqueue)
	mux.HandleFunc("GET /api/decisions", s.decisions)
	mux.HandleFunc("DELETE /api/kept/{key}", s.unkeep)
	mux.HandleFunc("DELETE /api/postponed/{key}", s.unpostpone)
	mux.HandleFunc("GET /api/history", s.history)
	mux.HandleFunc("GET /api/settings", s.settings)
	mux.HandleFunc("PUT /api/settings", s.updateSettings)
	mux.HandleFunc("POST /api/settings/plex/test", s.testPlex)
	mux.HandleFunc("POST /api/settings/plex/signin", s.startPlexSignIn)
	mux.HandleFunc("GET /api/settings/plex/signin/{id}", s.checkPlexSignIn)
	mux.HandleFunc("POST /api/settings/{service}/test", s.testService)
	mux.HandleFunc("POST /api/settings/telegram/test", s.testTelegram)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		mux.HandleFunc(method+" /api/", func(w http.ResponseWriter, r *http.Request) {
			writeError(w, http.StatusNotFound, "not found")
		})
	}
	mux.Handle("GET /", ui)

	// Other sites can't have browsers send Arrumarr requests that change
	// anything.
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusForbidden, "cross-origin requests are not allowed")
	}))
	return withHeaders(cop.Handler(mux)), nil
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.statusJSON())
}

func (s *server) statusJSON() statusJSON {
	c, wt := s.Cleaner.Status(), s.Watcher.Status()
	st := statusJSON{
		Configured: c.Configured,
		Members:    []string{},
		Scan: scanJSON{
			Scanning:  c.Scanning,
			ScannedAt: timePtr(c.ScannedAt),
			Next:      timePtr(c.NextScan),
			Error:     c.ScanError,
		},
		Watcher: watcherJSON{
			HandledUntil: timePtr(wt.HandledUntil),
			CheckedAt:    timePtr(wt.CheckedAt),
			Next:         timePtr(wt.Next),
			FailingSince: timePtr(wt.FailingSince),
			Error:        wt.Error,
		},
	}
	for _, m := range s.Household.Last() {
		st.Members = append(st.Members, m.Name)
	}
	if cfg, err := s.Settings.Settings().Config(); err == nil {
		st.Notifications = cfg.Telegram != nil
	}
	return st
}

// refresh reads Plex's history, to unmonitor what was watched, and scans
// the library now. It answers once the scan is done.
func (s *server) refresh(w http.ResponseWriter, r *http.Request) {
	s.Watcher.Wake()
	if s.writeCleanerError(w, "refreshing", s.Cleaner.Refresh(r.Context())) {
		return
	}
	writeJSON(w, http.StatusOK, s.statusJSON())
}

func (s *server) suggestions(w http.ResponseWriter, r *http.Request) {
	list, err := s.Cleaner.Suggestions(r.Context())
	if s.writeCleanerError(w, "listing the suggestions", err) {
		return
	}
	writeJSON(w, http.StatusOK, toListJSON(list))
}

type keysRequest struct {
	Keys []library.Key `json:"keys"`
}

// keys decodes the keys of the items of a request. When they are missing or
// invalid, it replies with an error and returns false.
func keys(w http.ResponseWriter, r *http.Request) ([]library.Key, bool) {
	var req keysRequest
	if !decodeBody(w, r, &req) || !validKeys(w, req.Keys) {
		return nil, false
	}
	return req.Keys, true
}

// validKeys checks the keys of the items of a request. When they are
// missing or invalid, it replies with an error and returns false.
func validKeys(w http.ResponseWriter, ks []library.Key) bool {
	if len(ks) == 0 {
		writeError(w, http.StatusBadRequest, "no keys")
		return false
	}
	for _, k := range ks {
		if kind := k.Kind(); kind != library.Movie && kind != library.Season {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid key %q", k))
			return false
		}
	}
	return true
}

// delete queues suggestions for deletion, with the series to remove from
// Sonarr once they are empty, and answers with the list.
func (s *server) delete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Keys         []library.Key `json:"keys"`
		RemoveSeries []library.Key `json:"removeSeries"`
	}
	if !decodeBody(w, r, &req) || !validKeys(w, req.Keys) {
		return
	}
	for _, k := range req.RemoveSeries {
		if k.Kind() != library.Series {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid series key %q", k))
			return
		}
	}
	if s.writeCleanerError(w, "queuing deletions", s.Cleaner.Delete(r.Context(), req.Keys, req.RemoveSeries)) {
		return
	}
	s.suggestions(w, r)
}

// postpone postpones suggestions, and answers with the list.
func (s *server) postpone(w http.ResponseWriter, r *http.Request) {
	ks, ok := keys(w, r)
	if !ok || s.writeCleanerError(w, "postponing", s.Cleaner.Postpone(r.Context(), ks)) {
		return
	}
	s.suggestions(w, r)
}

// keep keeps a suggestion forever, or its whole series, and answers with the
// list.
func (s *server) keep(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key    library.Key `json:"key"`
		Series bool        `json:"series"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if kind := req.Key.Kind(); kind != library.Movie && kind != library.Season {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid key %q", req.Key))
		return
	}
	if s.writeCleanerError(w, "keeping", s.Cleaner.Keep(r.Context(), req.Key, req.Series)) {
		return
	}
	s.suggestions(w, r)
}

// unqueue removes a deletion from the queue, unless it started, and answers
// with the list.
func (s *server) unqueue(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid deletion ID")
		return
	}
	if s.writeCleanerError(w, "removing from the queue", s.Cleaner.Unqueue(r.Context(), id)) {
		return
	}
	s.suggestions(w, r)
}

func (s *server) decisions(w http.ResponseWriter, r *http.Request) {
	ds, err := s.Cleaner.Decisions(r.Context())
	if s.writeCleanerError(w, "listing the decisions", err) {
		return
	}
	writeJSON(w, http.StatusOK, toDecisionsJSON(ds))
}

func (s *server) unkeep(w http.ResponseWriter, r *http.Request) {
	s.undo(w, r, "undoing a keep", s.Cleaner.Unkeep)
}

func (s *server) unpostpone(w http.ResponseWriter, r *http.Request) {
	s.undo(w, r, "undoing a postponement", s.Cleaner.Unpostpone)
}

// undo undoes the decision about the key in the path, and answers with the
// decisions.
func (s *server) undo(w http.ResponseWriter, r *http.Request, doing string, f func(context.Context, library.Key) error) {
	key := library.Key(r.PathValue("key"))
	if key.Kind() == "" {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid key %q", key))
		return
	}
	if s.writeCleanerError(w, doing, f(r.Context(), key)) {
		return
	}
	s.decisions(w, r)
}

func (s *server) history(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.ActionFilter{Limit: defaultLimit}
	if v := q.Get("before"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid before: expected an action ID")
			return
		}
		f.Before = id
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 || n > maxLimit {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid limit: expected 1 to %d", maxLimit))
			return
		}
		f.Limit = n
	}
	switch kind := library.ActionKind(q.Get("kind")); kind {
	case "", library.Unmonitored, library.Deleted:
		f.Kind = kind
	default:
		writeError(w, http.StatusBadRequest, "invalid kind: expected unmonitor or delete")
		return
	}
	actions, more, err := s.History.Actions(r.Context(), f)
	if err != nil {
		s.internalError(w, "listing the history", err)
		return
	}
	freed, err := s.History.Freed(r.Context())
	if err != nil {
		s.internalError(w, "listing the history", err)
		return
	}
	resp := historyJSON{Actions: make([]actionJSON, len(actions)), More: more, Freed: freed}
	for i, a := range actions {
		resp.Actions[i] = toActionJSON(a)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, settingsToJSON(s.Settings.Settings()))
}

// updateSettings replaces the settings. Those left out of the request keep
// their values, as do the credentials left empty.
func (s *server) updateSettings(w http.ResponseWriter, r *http.Request) {
	next, _ := s.Settings.Settings().Redacted()
	if !decodeBody(w, r, &next) {
		return
	}
	saved, err := s.Settings.UpdateSettings(r.Context(), next)
	if problems, ok := settings.AsProblems(err); ok {
		writeProblems(w, problems)
		return
	}
	if err != nil {
		s.internalError(w, "saving settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settingsToJSON(saved))
}

func (s *server) testPlex(w http.ResponseWriter, r *http.Request) {
	var p settings.Plex
	if !decodeBody(w, r, &p) {
		return
	}
	found, err := s.Settings.TestPlex(r.Context(), p)
	if s.writeTestError(w, "plex", err) {
		return
	}
	resp := plexTestJSON{Name: found.Name, Version: found.Version, Members: []string{}}
	for _, m := range found.Members {
		resp.Members = append(resp.Members, m.Name)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) startPlexSignIn(w http.ResponseWriter, r *http.Request) {
	si, err := s.Settings.StartPlexSignIn(r.Context())
	if s.writeTestError(w, "plex.tv", err) {
		return
	}
	writeJSON(w, http.StatusOK, plexSignInJSON(si))
}

// checkPlexSignIn tells whether the owner let Arrumarr sign in. Once they
// did, it answers with the token, once, for the page to save it with the
// settings.
func (s *server) checkPlexSignIn(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid sign-in ID")
		return
	}
	account, done, err := s.Settings.CheckPlexSignIn(r.Context(), id)
	if errors.Is(err, plex.ErrPinExpired) {
		writeError(w, http.StatusGone, "The sign-in expired: start again")
		return
	}
	if s.writeTestError(w, "plex.tv", err) {
		return
	}
	writeJSON(w, http.StatusOK, plexAccountJSON{Done: done, Token: account.Token, Account: account.Name})
}

func (s *server) testService(w http.ResponseWriter, r *http.Request) {
	field := r.PathValue("service")
	if field != "radarr" && field != "sonarr" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var svc settings.Service
	if !decodeBody(w, r, &svc) {
		return
	}
	version, err := s.Settings.TestService(r.Context(), field, svc)
	if s.writeTestError(w, field, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"version": version})
}

// testTelegram sends a test message as the request says, which tells
// whether the notifications arrive.
func (s *server) testTelegram(w http.ResponseWriter, r *http.Request) {
	var t settings.Telegram
	if !decodeBody(w, r, &t) {
		return
	}
	if s.writeTestError(w, "telegram", s.Settings.TestTelegram(r.Context(), t)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeTestError replies with the error of a test of a connection, if not
// nil, and reports whether it did.
func (s *server) writeTestError(w http.ResponseWriter, name string, err error) bool {
	if err == nil {
		return false
	}
	if problems, ok := settings.AsProblems(err); ok {
		writeProblems(w, problems)
		return true
	}
	s.logger.Warn("testing a connection", "service", name, "error", err)
	writeError(w, http.StatusBadGateway, err.Error())
	return true
}

// writeCleanerError replies with err, if not nil, and reports whether it
// did.
func (s *server) writeCleanerError(w http.ResponseWriter, doing string, err error) bool {
	if err == nil {
		return false
	}
	if nse, ok := errors.AsType[*cleaner.NotSuggestedError](err); ok {
		writeError(w, http.StatusConflict, nse.Error())
		return true
	}
	if nre, ok := errors.AsType[*cleaner.NotRemovableError](err); ok {
		writeError(w, http.StatusConflict, nre.Error())
		return true
	}
	switch {
	case errors.Is(err, cleaner.ErrNotConfigured):
		writeError(w, http.StatusConflict, "Arrumarr isn't set up yet: finish its settings first")
	case errors.Is(err, cleaner.ErrNotScanned):
		writeError(w, http.StatusConflict, "The library wasn't scanned yet: try again in a moment")
	case errors.Is(err, cleaner.ErrNotFound):
		writeError(w, http.StatusNotFound, "Not found: reload the page")
	case errors.Is(err, cleaner.ErrNotQueued):
		writeError(w, http.StatusConflict, "Its deletion started already")
	case errors.Is(err, cleaner.ErrNotRunning):
		writeError(w, http.StatusServiceUnavailable, "Arrumarr is stopping")
	case errors.Is(err, context.Canceled):
		// The client went away.
	default:
		s.internalError(w, doing, err)
	}
	return true
}

func (s *server) internalError(w http.ResponseWriter, doing string, err error) {
	s.logger.Error(doing, "error", err)
	writeError(w, http.StatusInternalServerError, err.Error())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// A failed write means the client went away: there is nothing to do.
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeProblems replies that the request has problems, by field.
func writeProblems(w http.ResponseWriter, problems map[string]string) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"error":    "Some fields are missing or invalid",
		"problems": problems,
	})
}

// decodeBody decodes the JSON body of r into v. When it can't, it replies with
// an error and returns false.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected a JSON body")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// spa serves the built web UI. Paths that aren't files in assets get
// index.html, so the UI can route /settings itself.
func spa(assets fs.FS) (http.Handler, error) {
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, fmt.Errorf("server: loading the web UI: %w", err)
	}
	files := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if info, err := fs.Stat(assets, name); err == nil && info.Mode().IsRegular() && name != "index.html" {
			if strings.HasPrefix(name, "assets/") {
				// Vite names assets after their content.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	}), nil
}
