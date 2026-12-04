package peer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// relayClient talks the relay HTTP API (proto/relayapi.go) for one fleet.
type relayClient struct {
	base string
	k    *proto.Keys
	hc   *http.Client
}

// HTTPClient is used for relay calls; tests may replace it.
var HTTPClient = &http.Client{Timeout: proto.MaxPollWait + 30*time.Second}

func newRelay(base string, k *proto.Keys) *relayClient {
	return &relayClient{base: strings.TrimRight(base, "/"), k: k, hc: HTTPClient}
}

// do sends a signed request; out, when non-nil, gets the JSON response.
func (c *relayClient) do(ctx context.Context, method, path, query string, body []byte, out any) ([]byte, error) {
	u := c.base + path
	if query != "" {
		u += "?" + query
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set(proto.AuthHeader, proto.SignRequest(c.k, method, path, body))
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, proto.MaxBlob+1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		var e proto.ErrorResp
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(data))
		}
		return nil, &relayError{Status: resp.StatusCode, Msg: fmt.Sprintf("relay %s %s: %d %s", method, path, resp.StatusCode, e.Error)}
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("relay %s %s: %w", method, path, err)
		}
	}
	return data, nil
}

type relayError struct {
	Status int
	Msg    string
}

func (e *relayError) Error() string { return e.Msg }

// permanent reports whether retrying the same request can't help.
func permanent(err error) bool {
	re := &relayError{}
	ok := errors.As(err, &re)
	return ok && re.Status/100 == 4 && re.Status != http.StatusTooManyRequests && re.Status != http.StatusRequestTimeout
}

func (c *relayClient) postJSON(ctx context.Context, path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPost, path, "", b, nil)
	return err
}

func (c *relayClient) poll(ctx context.Context, wait time.Duration) ([]proto.Envelope, error) {
	if wait > proto.MaxPollWait {
		wait = proto.MaxPollWait
	}
	var r proto.PollResp
	_, err := c.do(ctx, http.MethodGet, proto.PathEnv, fmt.Sprintf("wait=%d", int(wait/time.Second)), nil, &r)
	return r.Envs, err
}

func (c *relayClient) putBlob(ctx context.Context, id string, ct []byte) error {
	_, err := c.do(ctx, http.MethodPut, proto.PathBlob+id, "", ct, nil)
	return err
}

func (c *relayClient) getBlob(ctx context.Context, id string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, proto.PathBlob+id, "", nil, nil)
}
