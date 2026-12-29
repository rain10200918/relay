package starcreate

import (
	"bufio"
	"context"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

type streamThrottle time.Duration

func (streamThrottle) Error() string               { return "starcreate: ready stream throttled" }
func (e streamThrottle) RetryAfter() time.Duration { return time.Duration(e) }

// WatchReady opens one mock-only stream. Notifications are hints, never
// authoritative receipts. Callbacks run synchronously and must return promptly.
// The caller owns reconnection, including the cooldown after a 429.
func (c *Client) WatchReady(ctx context.Context, opened func(), emit func(string)) error {
	// New pins mock clients to 127.0.0.1 with no redirects or ambient proxies.
	if !c.mock || emit == nil {
		return errConfig
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/mock-ready", nil)
	if err != nil {
		return errWire
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "text/event-stream")
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errNetwork
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		now, seconds := time.Now(), 1
		for _, field := range res.Header.Values("Retry-After") {
			seconds = max(seconds, retrySeconds(field, now))
		}
		return streamThrottle(time.Duration(seconds) * time.Second)
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || err != nil || media != "text/event-stream" {
		return errNetwork
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if opened != nil {
		opened()
	}

	// A complete event contains exactly one data field and a terminating
	// blank line. Reject malformed/multiline IDs without poisoning the next event.
	scan := bufio.NewScanner(res.Body)
	scan.Buffer(make([]byte, 256), 1024)
	var id string
	invalid := false
	for scan.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scan.Text()
		switch {
		case line == "":
			if !invalid && id != "" {
				emit(id)
			}
			id, invalid = "", false
		case strings.HasPrefix(line, ":"):
			continue // heartbeat
		case strings.HasPrefix(line, "data:"):
			value := strings.TrimPrefix(line[len("data:"):], " ")
			if id != "" || !taskID.MatchString(value) {
				invalid = true
				continue
			}
			id = value
		default:
			invalid = true
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if scan.Err() != nil {
		return errNetwork
	}
	return io.EOF
}
