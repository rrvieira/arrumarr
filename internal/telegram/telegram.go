// Package telegram tells the owner, through a bot, in a Telegram chat or a
// topic of one, of the suggestions waiting for a decision, and warns when
// free space runs low, or unmonitoring fails for long.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
)

const (
	apiURL = "https://api.telegram.org"

	// maxAttempts bounds how many times a message is sent when Telegram
	// asks to retry later.
	maxAttempts = 3
	// maxText bounds how much of an error is told, to stay well below
	// Telegram's limit of 4096 characters.
	maxText = 500
	// maxResponse bounds how much of a response is read.
	maxResponse = 1 << 20
)

// Client sends messages to a Telegram chat through a bot.
type Client struct {
	token   string
	chatID  int64
	topicID int64
	pageURL string
	http    *http.Client
	baseURL string
	sleep   func(context.Context, time.Duration) error
}

// New returns a Client that sends messages as the bot with the given token
// to the chat with the given ID, in the topic with the given ID unless 0.
// Messages link to pageURL, Arrumarr's page, unless empty.
func New(token string, chatID, topicID int64, pageURL string, hc *http.Client) *Client {
	return &Client{
		token:   token,
		chatID:  chatID,
		topicID: topicID,
		pageURL: pageURL,
		http:    hc,
		baseURL: apiURL,
		sleep:   sleep,
	}
}

// NotifySuggestions tells how many suggestions wait for a decision, how many
// are new, and what deleting them would free, in all and by kind, and the
// free space of the disks.
func (c *Client) NotifySuggestions(ctx context.Context, sum library.Summary, disks []library.Disk) error {
	var b strings.Builder
	fmt.Fprintf(&b, "🧹 <b>Arrumarr</b>: %s (%d new), %s", plural(sum.Count, "suggestion"), sum.New, Size(sum.Size))
	if sum.Movies > 0 {
		fmt.Fprintf(&b, "\nMovies: %d, %s", sum.Movies, Size(sum.MoviesSize))
	}
	if sum.Seasons > 0 {
		fmt.Fprintf(&b, "\nTV: %s, %s", plural(sum.Seasons, "season"), Size(sum.SeasonsSize))
	}
	for _, d := range disks {
		b.WriteString("\n" + diskLine(d, len(disks) > 1))
	}
	c.writeLink(&b)
	return c.send(ctx, b.String())
}

// NotifyLowSpace warns that the disks with less free space than threshold
// are low, and tells what the suggestions would free.
func (c *Client) NotifyLowSpace(ctx context.Context, disks []library.Disk, threshold int64, sum library.Summary) error {
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️ <b>Arrumarr</b>: free space is below %s", Size(threshold))
	for _, d := range disks {
		if d.Low(threshold) {
			b.WriteString("\n" + diskLine(d, len(disks) > 1))
		}
	}
	if sum.Count > 0 {
		fmt.Fprintf(&b, "\nDeleting the %s would free %s.", plural(sum.Count, "suggestion"), Size(sum.Size))
	} else {
		b.WriteString("\nNothing is suggested for deletion.")
	}
	c.writeLink(&b)
	return c.send(ctx, b.String())
}

// diskLine tells the free space of d, naming what it holds when there are
// several disks.
func diskLine(d library.Disk, several bool) string {
	name := "Disk"
	if several {
		name += " (" + d.Name() + ")"
	}
	return fmt.Sprintf("%s: %s free of %s", name, Size(d.Free), Size(d.Total))
}

// NotifyFailure warns that what the household watched couldn't be
// unmonitored since the given time, and why.
func (c *Client) NotifyFailure(ctx context.Context, since time.Time, problem string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️ <b>Arrumarr</b> can't unmonitor what was watched, since %s:\n<i>%s</i>",
		esc(since.Format("2 Jan 15:04")), esc(shorten(problem)))
	c.writeLink(&b)
	return c.send(ctx, b.String())
}

// SendTest sends a message telling that the notifications arrive.
func (c *Client) SendTest(ctx context.Context) error {
	var b strings.Builder
	b.WriteString("🧹 <b>Arrumarr</b> tells here what is worth deleting from the library.")
	c.writeLink(&b)
	return c.send(ctx, b.String())
}

// writeLink ends a message with the address of the web page, if set.
func (c *Client) writeLink(b *strings.Builder) {
	if c.pageURL != "" {
		b.WriteString("\n" + `<a href="` + esc(c.pageURL) + `">` + esc(c.pageURL) + `</a>`)
	}
}

// Size tells a size in bytes as people read it, in powers of 1000, as disks
// are sold: "850 MB", "8.1 GB", "125 GB", "1.8 TB". web/src/format.ts
// mirrors it.
func Size(bytes int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	v := float64(bytes)
	i := 0
	for v >= 1000 && i < len(units)-1 {
		v /= 1000
		i++
	}
	if i == 0 || v >= 10 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// send sends an HTML message, waiting and trying again when Telegram reports
// that too many messages were sent.
func (c *Client) send(ctx context.Context, text string) error {
	msg := map[string]any{
		"chat_id":              c.chatID,
		"text":                 text,
		"parse_mode":           "HTML",
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if c.topicID != 0 {
		msg["message_thread_id"] = c.topicID
	}
	for attempt := 1; ; attempt++ {
		err := c.call(ctx, "sendMessage", msg)
		ae, ok := errors.AsType[*apiError](err)
		if err == nil || !ok || ae.retryAfter == 0 || attempt == maxAttempts {
			return err
		}
		if err := c.sleep(ctx, ae.retryAfter); err != nil {
			return err
		}
	}
}

// apiError is an error Telegram reported.
type apiError struct {
	method      string
	description string
	retryAfter  time.Duration
}

func (e *apiError) Error() string {
	return fmt.Sprintf("telegram: %s: %s", e.method, e.description)
}

// call calls a method of the Bot API with params.
//
// Errors never include the request URL, which holds the bot token.
func (c *Client) call(ctx context.Context, method string, params any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("telegram: %s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		// The URL may be the culprit, so the error is not passed on.
		return fmt.Errorf("telegram: %s: invalid request; check the bot token", method)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return fmt.Errorf("telegram: %s: %w", method, err)
	}
	defer resp.Body.Close()

	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponse)).Decode(&r); err != nil {
		return fmt.Errorf("telegram: %s: unexpected response, status %d", method, resp.StatusCode)
	}
	if !r.OK {
		if r.Description == "" {
			r.Description = fmt.Sprintf("status %d", resp.StatusCode)
		}
		return &apiError{method: method, description: r.Description, retryAfter: time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	return nil
}

func esc(s string) string {
	return html.EscapeString(s)
}

// shorten returns s, cut to maxText characters with an ellipsis if it is
// longer.
func shorten(s string) string {
	if r := []rune(s); len(r) > maxText {
		return strings.TrimSpace(string(r[:maxText-1])) + "…"
	}
	return s
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
