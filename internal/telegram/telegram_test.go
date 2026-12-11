package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
)

type sent struct {
	path string
	msg  map[string]any
}

func fakeBot(t *testing.T, replies ...string) (*httptest.Server, *[]sent) {
	t.Helper()
	var got []sent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg map[string]any
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Errorf("decoding a message: %v", err)
		}
		got = append(got, sent{path: r.URL.Path, msg: msg})
		reply := `{"ok":true}`
		if len(got) <= len(replies) {
			reply = replies[len(got)-1]
		}
		w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func newClient(srv *httptest.Server, pageURL string) *Client {
	c := New("123:secret", -100123, 7, pageURL, srv.Client())
	c.baseURL = srv.URL
	c.sleep = func(context.Context, time.Duration) error { return nil }
	return c
}

func TestNotifySuggestions(t *testing.T) {
	srv, got := fakeBot(t)
	c := newClient(srv, "http://192.168.1.10:7880")
	sum := library.Summary{Count: 14, New: 5, Size: 1.8e12, Movies: 9, MoviesSize: 1.1e12, Seasons: 5, SeasonsSize: 0.7e12}
	nas := []library.Disk{{Free: 5440609816576, Total: 17268860907520, Movies: true, TV: true}}
	if err := c.NotifySuggestions(context.Background(), sum, nas); err != nil {
		t.Fatal(err)
	}
	want := `🧹 <b>Arrumarr</b>: 14 suggestions (5 new), 1.8 TB
Movies: 9, 1.1 TB
TV: 5 seasons, 700 GB
Disk: 5.4 TB free of 17 TB
<a href="http://192.168.1.10:7880">http://192.168.1.10:7880</a>`
	if len(*got) != 1 {
		t.Fatalf("sent %d messages", len(*got))
	}
	m := (*got)[0]
	if m.path != "/bot123:secret/sendMessage" || m.msg["text"] != want || m.msg["chat_id"] != -100123.0 || m.msg["message_thread_id"] != 7.0 {
		t.Errorf("sent %s %v, want text:\n%s", m.path, m.msg, want)
	}

	// The disks not read yet.
	if err := c.NotifySuggestions(context.Background(), library.Summary{Count: 1, New: 1, Size: 5e9, Seasons: 1, SeasonsSize: 5e9}, nil); err != nil {
		t.Fatal(err)
	}
	if text := (*got)[1].msg["text"].(string); !strings.HasPrefix(text, "🧹 <b>Arrumarr</b>: 1 suggestion (1 new), 5.0 GB\nTV: 1 season, 5.0 GB\n<a ") {
		t.Errorf("text = %q, without the movies and the disks", text)
	}
}

func TestNotifyLowSpace(t *testing.T) {
	srv, got := fakeBot(t)
	c := newClient(srv, "")
	disks := []library.Disk{{Free: 900e9, Total: 8e12, Movies: true}, {Free: 3e12, Total: 8e12, TV: true}}
	sum := library.Summary{Count: 3, Size: 100e9}
	if err := c.NotifyLowSpace(context.Background(), disks, 1e12, sum); err != nil {
		t.Fatal(err)
	}
	if err := c.NotifyLowSpace(context.Background(), disks[:1], 1e12, library.Summary{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"⚠️ <b>Arrumarr</b>: free space is below 1.0 TB\nDisk (Movies): 900 GB free of 8.0 TB\nDeleting the 3 suggestions would free 100 GB.",
		"⚠️ <b>Arrumarr</b>: free space is below 1.0 TB\nDisk: 900 GB free of 8.0 TB\nNothing is suggested for deletion.",
	}
	for i, w := range want {
		if text := (*got)[i].msg["text"]; text != w {
			t.Errorf("text = %q, want %q", text, w)
		}
	}
}

func TestNotifyFailure(t *testing.T) {
	srv, got := fakeBot(t, `{"ok":false,"description":"Too Many Requests","parameters":{"retry_after":3}}`)
	c := newClient(srv, "")
	since := time.Date(2026, 12, 2, 21, 13, 0, 0, time.UTC)
	if err := c.NotifyFailure(context.Background(), since, "radarr: <refused>"); err != nil {
		t.Fatal(err)
	}
	want := "⚠️ <b>Arrumarr</b> can't unmonitor what was watched, since 2 Dec 21:13:\n<i>radarr: &lt;refused&gt;</i>"
	if len(*got) != 2 || (*got)[1].msg["text"] != want {
		t.Errorf("sent %v, want a retry of\n%s", *got, want)
	}
}

func TestErrorsHideTheToken(t *testing.T) {
	srv, _ := fakeBot(t, `{"ok":false,"description":"Unauthorized"}`)
	err := newClient(srv, "").SendTest(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "Unauthorized") {
		t.Errorf("error = %v", err)
	}
}

func TestSize(t *testing.T) {
	for bytes, want := range map[int64]string{
		0:       "0 B",
		999:     "999 B",
		850e6:   "850 MB",
		8.14e9:  "8.1 GB",
		124.9e9: "125 GB",
		1.84e12: "1.8 TB",
		12e12:   "12 TB",
	} {
		if got := Size(bytes); got != want {
			t.Errorf("Size(%d) = %q, want %q", bytes, got, want)
		}
	}
}
