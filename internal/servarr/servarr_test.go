package servarr

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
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
	if err := NewSonarr(cfg, http.DefaultClient).DeleteSeries(ctx, 99); err == nil {
		t.Error("a 500 was taken for success")
	}
}
