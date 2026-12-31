// Package push publishes events to the page through nchan.
package push

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/ragequitninja/unrest/internal/product"
)

const (
	// Socket is where nginx takes what is published.
	Socket = "/var/run/nginx.socket"

	// buffer is how many events nchan holds for a page that is a little
	// behind. It never lets go of them by itself, so there are few.
	buffer = 32

	// pausedFile is there while the webGui restarts nginx, when none of its
	// own scripts publish either.
	pausedFile = "/tmp/publishPaused"
)

var errPaused = errors.New("nginx is restarting")

// Client publishes to the plugin's channel. It implements feed.Sink.
type Client struct {
	url    string
	paused string
	http   *http.Client
}

// New publishes through the nginx listening on socket.
func New(socket string) *Client {
	return &Client{
		url:    "http://localhost/pub/" + product.Channel + "?buffer_length=" + strconv.Itoa(buffer),
		paused: pausedFile,
		http: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
			// A connection kept open holds up an nginx that is told to quit.
			IdleConnTimeout: 5 * time.Second,
		}},
	}
}

// Send publishes one event, a JSON document, and returns once nchan has it or
// ctx ends. nginx not answering, as while it restarts, is an error; the event
// is lost, and the page asks again on its own.
func (c *Client) Send(ctx context.Context, event []byte) error {
	if _, err := os.Stat(c.paused); err == nil {
		return errPaused
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(event))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("nchan answered %s", resp.Status)
	}
	return nil
}
