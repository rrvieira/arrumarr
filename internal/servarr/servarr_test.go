package servarr

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

// fakeArr records the requests it gets, and answers each with status.
func fakeArr(t *testing.T, status int) (Config, *[]string) {
	t.Helper()
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(body))
		w.WriteHeader(status)
		w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	return Config{URL: srv.URL + "/", APIKey: "key"}, &got
}

func TestChanges(t *testing.T) {
	ctx := context.Background()
	cfg, got := fakeArr(t, http.StatusAccepted)
	sonarr := NewSonarr(cfg, http.DefaultClient)
	if err := sonarr.Unmonitor(ctx, 7894, 7895); err != nil {
		t.Fatal(err)
	}
	if err := sonarr.DeleteEpisodeFile(ctx, 3302); err != nil {
		t.Fatal(err)
	}
	if err := sonarr.DeleteSeries(ctx, 99); err != nil {
		t.Fatal(err)
	}
	radarr := NewRadarr(cfg, http.DefaultClient)
	if err := radarr.Unmonitor(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if err := radarr.DeleteMovie(ctx, 7); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`PUT /api/v3/episode/monitor {"episodeIds":[7894,7895],"monitored":false}`,
		`DELETE /api/v3/episodefile/3302 `,
		`DELETE /api/v3/series/99?addImportListExclusion=false&deleteFiles=true `,
		`PUT /api/v3/movie/editor {"monitored":false,"movieIds":[7]}`,
		`DELETE /api/v3/movie/7?addImportExclusion=false&deleteFiles=true `,
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("requests:\n%q\nwant\n%q", *got, want)
	}

	cfg, _ = fakeArr(t, http.StatusInternalServerError)
	failing := NewSonarr(cfg, http.DefaultClient)
	failing.c.waits = nil
	if err := failing.DeleteSeries(ctx, 99); err == nil {
		t.Error("a 500 was taken for success")
	}
}

func TestRetries(t *testing.T) {
	ctx := context.Background()
	locked := `{"message": "database is locked\ndatabase is locked", "description": "code = Busy (5), message = System.Data.SQLite.SQLiteException (0x87AF00AA): database is locked\n   at System.Data.SQLite.SQLite3.Prepare(...)"}`
	var replies []int
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		status := http.StatusOK
		if len(replies) > 0 {
			status, replies = replies[0], replies[1:]
		}
		w.WriteHeader(status)
		if status == http.StatusInternalServerError {
			w.Write([]byte(locked))
		}
	}))
	defer srv.Close()
	sonarr := NewSonarr(Config{URL: srv.URL, APIKey: "key"}, srv.Client())
	sonarr.c.waits = []time.Duration{0, 0, 0}

	replies = []int{500, 500}
	if err := sonarr.DeleteEpisodeFile(ctx, 3058); err != nil || requests != 3 {
		t.Errorf("delete while Sonarr is busy = %v after %d requests, want done on the third", err, requests)
	}

	// The first attempt deleted it, but answered with an error.
	requests, replies = 0, []int{500, 404}
	if err := sonarr.DeleteEpisodeFile(ctx, 3058); err != nil {
		t.Errorf("delete found gone on a retry = %v, want done", err)
	}

	requests, replies = 0, []int{500, 500, 500, 500}
	err := sonarr.DeleteEpisodeFile(ctx, 3058)
	if want := "sonarr: DELETE episodefile/3058: unexpected status 500: database is locked"; err == nil || err.Error() != want || requests != 4 {
		t.Errorf("delete while Sonarr stays busy = %v after %d requests, want %q after 4", err, requests, want)
	}

	// Not found, at once: not retried.
	requests, replies = 0, []int{404}
	if err := sonarr.DeleteEpisodeFile(ctx, 1); err == nil || requests != 1 {
		t.Errorf("delete of nothing = %v after %d requests, want an error at once", err, requests)
	}
}

func TestDisks(t *testing.T) {
	// As Radarr answers on the NAS, with a root folder in /media, which a
	// container sees as a mount of its own, and one in the container's own
	// file system.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/rootfolder":
			w.Write([]byte(`[{"path": "/media/movies", "accessible": true, "freeSpace": 5440609816576, "id": 1},
				{"path": "/movies-elsewhere/", "accessible": true, "freeSpace": 20000000000, "id": 2}]`))
		case "/api/v3/diskspace":
			w.Write([]byte(`[{"path": "/", "label": "", "freeSpace": 20000000000, "totalSpace": 60000000000},
				{"path": "/config", "label": "", "freeSpace": 5440609816576, "totalSpace": 17268860907520},
				{"path": "/media", "label": "", "freeSpace": 5440609816576, "totalSpace": 17268860907520},
				{"path": "/med", "label": "", "freeSpace": 1, "totalSpace": 2}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	got, err := NewRadarr(Config{URL: srv.URL, APIKey: "key"}, srv.Client()).Disks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Disk{
		{Folder: "/media/movies", Free: 5440609816576, Total: 17268860907520},
		{Folder: "/movies-elsewhere/", Free: 20e9, Total: 60e9},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("disks = %+v, want %+v", got, want)
	}
}
