package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

var ui = fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Arrumarr</title>")}}

const pageURL = "http://arrumarr.test:7880"

var settingsBody = map[string]any{
	"plex":     map[string]any{"url": "http://plex.test", "token": plexToken},
	"radarr":   map[string]any{"url": "http://radarr.test", "apiKey": radarrKey},
	"sonarr":   map[string]any{"url": "http://sonarr.test", "apiKey": sonarrKey},
	"telegram": map[string]any{"token": telegramToken, "chatId": fmt.Sprint(telegramChat), "topicId": "", "pageUrl": pageURL},
	"rules":    map[string]any{"watchIntervalMinutes": 60, "idleDays": 90, "postponeDays": 90, "notifyIntervalDays": 30, "warnAfterDays": 1, "lowSpaceTB": 1},
}

// TestEndToEnd runs arrumarr against fake services from its first start: it
// sets it up, unmonitors a play, deletes what the owner chooses, and starts
// again, to check that nothing is done twice. Run it with -v to see the
// messages and logs.
func TestEndToEnd(t *testing.T) {
	fake := newFakeServices(t)
	db := filepath.Join(t.TempDir(), "arrumarr.db")
	app := startApp(t, fake, db)

	if st := app.get(t, "/api/status"); st["configured"] != false {
		t.Errorf("status of a new arrumarr = %v, want not configured", st)
	}
	app.request(t, http.MethodGet, "/api/suggestions", nil, http.StatusConflict)

	t.Run("sign in to Plex", func(t *testing.T) {
		signIn := app.request(t, http.MethodPost, "/api/settings/plex/signin", nil, http.StatusOK)
		if url := signIn["url"].(string); !strings.HasPrefix(url, "https://app.plex.tv/auth#?clientID=arrumarr-") || !strings.Contains(url, "code=pin-code") {
			t.Errorf("sign-in URL = %s", url)
		}
		if got := app.get(t, "/api/settings/plex/signin/42"); got["done"] != false || got["token"] != nil {
			t.Errorf("sign-in before approval = %v", got)
		}
		fake.approvePin()
		got := app.get(t, "/api/settings/plex/signin/42")
		if got["done"] != true || got["token"] != plexToken || got["account"] != "Owner" {
			t.Errorf("sign-in after approval = %v", got)
		}
		// The token is handed out once.
		app.request(t, http.MethodGet, "/api/settings/plex/signin/42", nil, http.StatusGone)
		app.request(t, http.MethodGet, "/api/settings/plex/signin/7", nil, http.StatusGone)
	})

	t.Run("set up", func(t *testing.T) {
		found := app.request(t, http.MethodPost, "/api/settings/plex/test", map[string]any{"url": "http://plex.test", "token": plexToken}, http.StatusOK)
		if want := map[string]any{"name": "Living room", "version": "1.43.5", "members": []any{"Owner", "Partner"}}; !reflect.DeepEqual(found, want) {
			t.Errorf("plex test = %v, want %v", found, want)
		}
		app.request(t, http.MethodPost, "/api/settings/plex/test", map[string]any{"url": "http://plex.test", "token": "wrong"}, http.StatusBadGateway)
		if got := app.request(t, http.MethodPost, "/api/settings/sonarr/test", map[string]any{"url": "http://sonarr.test", "apiKey": sonarrKey}, http.StatusOK); got["version"] != "5.0.0" {
			t.Errorf("sonarr test = %v", got)
		}
		app.request(t, http.MethodPost, "/api/settings/telegram/test", map[string]any{"token": telegramToken, "chatId": fmt.Sprint(telegramChat)}, http.StatusNoContent)
		app.request(t, http.MethodPut, "/api/settings", settingsBody, http.StatusOK)
		if st := app.get(t, "/api/status"); st["configured"] != true {
			t.Errorf("status = %v, want configured", st)
		}
	})

	t.Run("first scan", func(t *testing.T) {
		st := app.waitFor(t, "the first scan, and the start of the history", func(st map[string]any) bool {
			scan := st["scan"].(map[string]any)
			return scan["scannedAt"] != nil && st["watcher"].(map[string]any)["handledUntil"] != nil
		})
		if !reflect.DeepEqual(st["members"], []any{"Owner", "Partner"}) {
			t.Errorf("members = %v", st["members"])
		}
		list := app.get(t, "/api/suggestions")
		if want := []any{map[string]any{"key": "series:1", "title": "Dave", "year": 2020.0, "posterUrl": "", "seasons": 1.0}}; !reflect.DeepEqual(list["emptySeries"], want) {
			t.Errorf("empty series = %v, want %v", list["emptySeries"], want)
		}
		got := keysOf(list["suggestions"])
		if want := []string{"movie:438631", "movie:603", "season:383203:1"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("suggestions = %v, want %v", got, want)
		}
		dune := list["suggestions"].([]any)[0].(map[string]any)
		checkFields(t, dune, map[string]any{"title": "Dune", "year": 2002.0, "size": 60e9, "season": 0.0, "posterUrl": "https://image.tmdb.org/Dune.jpg"})
		viewings := dune["viewings"].([]any)
		if v := viewings[0].(map[string]any); v["name"] != "Owner" || v["watched"] != false {
			t.Errorf("owner's viewing of Dune = %v, want not watched: the friend's play doesn't count", v)
		}
		if v := viewings[1].(map[string]any); v["name"] != "Partner" || v["watched"] != true || v["played"] != 1.0 {
			t.Errorf("partner's viewing of Dune = %v", v)
		}

		if want := []any{map[string]any{"free": 950e9, "total": 2e12, "movies": true, "tv": true, "low": true}}; !reflect.DeepEqual(list["disks"], want) || list["lowSpace"] != 1e12 {
			t.Errorf("disks = %v below %v, want %v below 1 TB", list["disks"], list["lowSpace"], want)
		}

		link := "\n" + `<a href="` + pageURL + `">` + pageURL + `</a>`
		msgs := waitForMessages(t, fake, 3)
		want := []string{`🧹 <b>Arrumarr</b>: 3 suggestions (3 new), 100 GB
Movies: 2, 90 GB
TV: 1 season, 10 GB
Disk: 950 GB free of 2.0 TB` + link, `⚠️ <b>Arrumarr</b>: free space is below 1.0 TB
Disk: 950 GB free of 2.0 TB
Deleting the 3 suggestions would free 100 GB.` + link}
		if !reflect.DeepEqual(msgs[1:], want) {
			t.Errorf("notifications:\n%s\nwant\n%s", strings.Join(msgs[1:], "\n\n"), strings.Join(want, "\n\n"))
		}
	})

	t.Run("unmonitor a play", func(t *testing.T) {
		fake.play("103", partnerID) // Inception
		fake.play("204", friendID)  // a friend's: nothing
		fake.play("204", 1)         // Ted Lasso S02E02
		// Read now, rather than within the hour.
		app.request(t, http.MethodPost, "/api/refresh", nil, http.StatusOK)
		waitForChanges(t, fake, []string{"radarr: unmonitor Inception", "sonarr: unmonitor S02E02"})
		history := app.get(t, "/api/history")
		var got []string
		for _, a := range history["actions"].([]any) {
			a := a.(map[string]any)
			got = append(got, fmt.Sprint(a["kind"], " ", a["title"], " by ", a["member"]))
		}
		if want := []string{"unmonitor Ted Lasso S02E02 by Owner", "unmonitor Inception (2003) by Partner"}; !reflect.DeepEqual(got, want) {
			t.Errorf("history = %q, want %q", got, want)
		}
	})

	t.Run("delete", func(t *testing.T) {
		app.request(t, http.MethodPost, "/api/suggestions/delete", map[string]any{"keys": []string{"season:383203:1", "movie:438631", "series:1"}}, http.StatusOK)
		app.request(t, http.MethodPost, "/api/suggestions/delete", map[string]any{"keys": []string{"series:383203"}}, http.StatusConflict)
		app.request(t, http.MethodPost, "/api/suggestions/delete", map[string]any{"keys": []string{"movie:27205"}}, http.StatusConflict)
		app.request(t, http.MethodPost, "/api/suggestions/delete", map[string]any{"keys": []string{"episode:1"}}, http.StatusBadRequest)
		waitForChanges(t, fake, []string{
			"radarr: unmonitor Inception", "sonarr: unmonitor S02E02",
			"sonarr: unmonitor S01E01 S01E02", "sonarr: delete S01E01", "sonarr: delete S01E02",
			"radarr: delete Dune", "sonarr: remove Dave",
		})
		list := app.get(t, "/api/suggestions")
		if got := keysOf(list["suggestions"]); !reflect.DeepEqual(got, []string{"movie:603"}) {
			t.Errorf("suggestions once deleted = %v", got)
		}
		var queue []string
		for _, d := range list["queue"].([]any) {
			d := d.(map[string]any)
			queue = append(queue, fmt.Sprint(d["title"], ": ", d["status"]))
		}
		if want := []string{"Ted Lasso · Season 1: deleted", "Dune (2002): deleted", "Dave (2020): deleted"}; !reflect.DeepEqual(queue, want) {
			t.Errorf("queue = %q, want %q", queue, want)
		}
		if freed := app.get(t, "/api/history?kind=delete")["freed"]; freed != 70e9 {
			t.Errorf("freed %v, want 70 GB", freed)
		}

		// Read a minute after the deletions, or with the next scan.
		app.request(t, http.MethodPost, "/api/refresh", nil, http.StatusOK)
		disk := app.get(t, "/api/suggestions")["disks"].([]any)[0].(map[string]any)
		if disk["free"] != 1.02e12 || disk["low"] != false {
			t.Errorf("disk once deleted = %v, want 1.02 TB free, not low", disk)
		}
	})

	t.Run("keep and postpone", func(t *testing.T) {
		app.request(t, http.MethodPost, "/api/suggestions/postpone", map[string]any{"keys": []string{"movie:603"}}, http.StatusOK)
		ds := app.get(t, "/api/decisions")
		postponed := ds["postponed"].([]any)
		if len(postponed) != 1 || postponed[0].(map[string]any)["title"] != "The Matrix (2001)" || postponed[0].(map[string]any)["until"] == nil {
			t.Errorf("postponed = %v", postponed)
		}
		app.request(t, http.MethodDelete, "/api/postponed/movie:603", nil, http.StatusOK)
		app.request(t, http.MethodPost, "/api/suggestions/keep", map[string]any{"key": "movie:603"}, http.StatusOK)
		if got := keysOf(app.get(t, "/api/suggestions")["suggestions"]); len(got) != 0 {
			t.Errorf("suggestions once kept = %v", got)
		}
		app.request(t, http.MethodDelete, "/api/kept/movie:603", nil, http.StatusOK)
		app.request(t, http.MethodDelete, "/api/kept/movie:603", nil, http.StatusNotFound)
	})

	app.stop(t)
	changes := len(fake.changes())

	t.Run("start again", func(t *testing.T) {
		app := startApp(t, fake, db)
		defer app.stop(t)
		settings := app.get(t, "/api/settings")
		if s := settings["secrets"].(map[string]any); s["plex.token"] != true || s["radarr.apiKey"] != true {
			t.Errorf("secrets = %v, want them kept", s)
		}
		if p := settings["settings"].(map[string]any)["plex"].(map[string]any); p["token"] != "" {
			t.Errorf("the token left arrumarr: %v", p)
		}
		app.waitFor(t, "a scan", func(st map[string]any) bool {
			return st["scan"].(map[string]any)["scannedAt"] != nil && st["watcher"].(map[string]any)["checkedAt"] != nil
		})
		if got := fake.changes(); len(got) != changes {
			t.Errorf("changes after starting again = %q, want none new", got[changes:])
		}
	})
}

func keysOf(suggestions any) []string {
	keys := []string{}
	for _, s := range suggestions.([]any) {
		keys = append(keys, s.(map[string]any)["key"].(string))
	}
	return keys
}

func checkFields(t *testing.T, got map[string]any, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if !reflect.DeepEqual(got[k], v) {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

func waitForMessages(t *testing.T, fake *fakeServices, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		msgs := fake.sent()
		if len(msgs) >= n {
			return msgs
		}
		if time.Now().After(deadline) {
			t.Fatalf("messages = %q, want %d", msgs, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitForChanges(t *testing.T, fake *fakeServices, want []string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := fake.changes()
		if reflect.DeepEqual(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("changes = %q, want %q", got, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type app struct {
	url    string
	cancel context.CancelFunc
	done   chan error
	log    *syncBuffer
}

func startApp(t *testing.T, fake *fakeServices, db string) *app {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &app{url: "http://" + ln.Addr().String(), cancel: cancel, done: make(chan error, 1), log: &syncBuffer{}}
	env := map[string]string{"DATABASE_PATH": db, "LOG_LEVEL": "debug"}
	go func() {
		a.done <- run(ctx, func(k string) string { return env[k] }, a.log, ln, fake, ui)
	}()
	t.Cleanup(func() {
		cancel()
		if t.Failed() || testing.Verbose() {
			t.Logf("log:\n%s", a.log.String())
		}
	})
	return a
}

func (a *app) stop(t *testing.T) {
	t.Helper()
	a.cancel()
	select {
	case err := <-a.done:
		if err != nil {
			t.Errorf("run = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("arrumarr didn't stop")
	}
}

func (a *app) get(t *testing.T, path string) map[string]any {
	t.Helper()
	return a.request(t, http.MethodGet, path, nil, http.StatusOK)
}

func (a *app) request(t *testing.T, method, path string, body any, want int) map[string]any {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, a.url+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var resp *http.Response
	var err error
	// The server may still be starting.
	for range 50 {
		if resp, err = http.DefaultClient.Do(req); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, b, want)
	}
	var v map[string]any
	if len(b) > 0 {
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
	return v
}

func (a *app) waitFor(t *testing.T, what string, ok func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := a.get(t, "/api/status")
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %v, waiting for %s", st, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// syncBuffer is a bytes.Buffer safe for concurrent use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Clone(b.buf.String())
}
