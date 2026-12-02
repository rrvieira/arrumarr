package plex

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
)

func TestHistory(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != "token" || r.URL.Query().Get("X-Plex-Token") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		q := r.URL.Query()
		queries = append(queries, q.Get("viewedAt>")+"@"+q.Get("X-Plex-Container-Start"))
		start, _ := strconv.Atoi(q.Get("X-Plex-Container-Start"))
		var md []string
		for i := start; i < min(start+2, 5); i++ {
			if i == 3 {
				// Gone from the library: no rating key.
				md = append(md, fmt.Sprintf(`{"historyKey":"/status/sessions/history/%d","accountID":1,"viewedAt":%d,"type":"movie","title":"Gone"}`, 100+i, 1795526693+i))
				continue
			}
			md = append(md, fmt.Sprintf(`{"historyKey":"/status/sessions/history/%d","ratingKey":"%d","accountID":2000002,"viewedAt":%d,"type":"episode","title":"Being Alive","grandparentTitle":"Ted Lasso","parentIndex":4,"index":10}`, 100+i, 20+i, 1795526693+i))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"MediaContainer":{"size":%d,"totalSize":5,"Metadata":[%s]}}`, len(md), strings.Join(md, ","))
	}))
	defer srv.Close()
	c := New(Config{URL: srv.URL + "/", Token: "token"}, srv.Client())
	c.pageSize = 2

	plays, err := c.History(context.Background(), time.Unix(1795000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(queries, []string{"1795000000@0", "1795000000@2", "1795000000@4"}) {
		t.Errorf("queries = %v, want three pages since the time given", queries)
	}
	if len(plays) != 5 {
		t.Fatalf("plays = %+v", plays)
	}
	want := Play{HistoryID: 100, RatingKey: "20", AccountID: 2000002, At: time.Unix(1795526693, 0), Type: "episode", Title: "Ted Lasso S04E10"}
	if plays[0] != want {
		t.Errorf("first play = %+v, want %+v", plays[0], want)
	}
	if plays[3].RatingKey != "" || plays[3].HistoryID != 103 {
		t.Errorf("play of an item gone = %+v", plays[3])
	}
}

func TestHousehold(t *testing.T) {
	home := `{"users":[{"id":1000001,"title":"Owner"},{"id":2000002,"title":"","username":"partner"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Client-Identifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/v2/user":
			w.Write([]byte(`{"id":1000001,"title":"Owner","username":"owner"}`))
		case "/api/v2/home/users":
			if home == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Write([]byte(home))
		}
	}))
	defer srv.Close()
	c := New(Config{Token: "token"}, srv.Client())
	c.tvURL = srv.URL

	got, err := c.Household(context.Background())
	want := []library.Member{{AccountID: 1, Name: "Owner"}, {AccountID: 2000002, Name: "partner"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("household = %v, %v, want %v", got, err, want)
	}
	home = ""
	if got, err := c.Household(context.Background()); err != nil || !reflect.DeepEqual(got, want[:1]) {
		t.Errorf("household without a Plex Home = %v, %v, want the owner alone", got, err)
	}
}

func TestMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/library/metadata/22253" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Plex's own ID comes as "guid", the others as "Guid", in either
		// order.
		w.Write([]byte(`{"MediaContainer":{"Metadata":[{"ratingKey":"22253","type":"movie","guid":"plex://movie/5d776826","Guid":[{"id":"imdb://tt0289043"},{"id":"tmdb://170"}],"guid":"plex://movie/5d776826",
"Media":[{"Part":[{"file":"/media/movies/28 Days Later.mkv"}]},{"Part":[{"file":"/media/movies/28 Days Later 4K.mkv"}]}]}]}}`))
	}))
	defer srv.Close()
	c := New(Config{URL: srv.URL, Token: "token"}, srv.Client())

	it, found, err := c.Metadata(context.Background(), "22253")
	want := Item{RatingKey: "22253", Type: "movie", TMDBID: 170, Files: []string{"/media/movies/28 Days Later.mkv", "/media/movies/28 Days Later 4K.mkv"}}
	if err != nil || !found || !reflect.DeepEqual(it, want) {
		t.Errorf("metadata = %+v, %v, %v", it, found, err)
	}
	if _, found, err := c.Metadata(context.Background(), "1"); found || err != nil {
		t.Errorf("metadata of nothing = %v, %v, want not found", found, err)
	}
}
