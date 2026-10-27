// Package canvas is a minimal client for the Canvas LMS REST API.
package canvas

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Object is a decoded Canvas JSON object. Numbers decode as json.Number so
// that IDs survive unchanged.
type Object = map[string]any

// Client talks to one Canvas instance with a personal access token.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func New(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
	}
}

// Error is a non-2xx response from Canvas.
type Error struct {
	Method, URL string
	Status      int
	Body        string
}

func (e *Error) Error() string {
	body := e.Body
	if len(body) > 500 {
		body = body[:500] + "..."
	}
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.URL, e.Status, body)
}

func (c *Client) Get(ctx context.Context, path string) (Object, error) {
	var obj Object
	_, err := c.do(ctx, http.MethodGet, c.url(path), nil, &obj)
	return obj, err
}

func (c *Client) Post(ctx context.Context, path string, body any) (Object, error) {
	var obj Object
	_, err := c.do(ctx, http.MethodPost, c.url(path), body, &obj)
	return obj, err
}

func (c *Client) Put(ctx context.Context, path string, body any) (Object, error) {
	var obj Object
	_, err := c.do(ctx, http.MethodPut, c.url(path), body, &obj)
	return obj, err
}

func (c *Client) Patch(ctx context.Context, path string, body any) (Object, error) {
	var obj Object
	_, err := c.do(ctx, http.MethodPatch, c.url(path), body, &obj)
	return obj, err
}

func (c *Client) Delete(ctx context.Context, path string) error {
	_, err := c.do(ctx, http.MethodDelete, c.url(path), nil, nil)
	return err
}

// List fetches every page of a collection endpoint by following the Link
// header's rel="next" URLs.
func (c *Client) List(ctx context.Context, path string) ([]Object, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	next := c.url(path + sep + "per_page=100")
	var all []Object
	for next != "" {
		// The token is sent with every request, so never follow a link off-host.
		if !strings.HasPrefix(next, c.BaseURL+"/") {
			return nil, fmt.Errorf("refusing to follow pagination link to %s", next)
		}
		var batch []Object
		header, err := c.do(ctx, http.MethodGet, next, nil, &batch)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
		next = nextLink(header.Get("Link"))
	}
	return all, nil
}

// url resolves an API path such as /api/v1/courses/1/pages. Paths are
// absolute because Canvas serves New Quizzes under /api/quiz/v1.
func (c *Client) url(path string) string {
	return c.BaseURL + path
}

const maxRetries = 5

func (c *Client) do(ctx context.Context, method, rawURL string, body, out any) (http.Header, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.Token)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}

		// Canvas signals throttling with a 403 rather than a 429.
		if resp.StatusCode == http.StatusForbidden && bytes.Contains(data, []byte("Rate Limit Exceeded")) && attempt < maxRetries {
			select {
			case <-time.After(time.Duration(1<<attempt) * time.Second):
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if resp.StatusCode >= 300 {
			return nil, &Error{Method: method, URL: rawURL, Status: resp.StatusCode, Body: string(data)}
		}
		if out != nil && len(data) > 0 {
			dec := json.NewDecoder(bytes.NewReader(data))
			dec.UseNumber()
			if err := dec.Decode(out); err != nil {
				return nil, fmt.Errorf("%s %s: decoding response: %w", method, rawURL, err)
			}
		}
		return resp.Header, nil
	}
}

// nextLink extracts the rel="next" URL from a Link header.
func nextLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		segs := strings.Split(part, ";")
		for _, param := range segs[1:] {
			if strings.TrimSpace(param) == `rel="next"` {
				return strings.Trim(strings.TrimSpace(segs[0]), "<>")
			}
		}
	}
	return ""
}

// Download copies the file at rawURL, a URL on the Canvas instance such as
// an attachment's, to w. Canvas redirects downloads to its file store; the
// HTTP client drops the token on redirects that leave the instance's host.
func (c *Client) Download(ctx context.Context, rawURL string, w io.Writer) error {
	if !strings.HasPrefix(rawURL, c.BaseURL+"/") {
		return fmt.Errorf("refusing to download %s, which is not on %s", rawURL, c.BaseURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	// No overall timeout: files can be large; ctx cancels a stalled one.
	client := &http.Client{Transport: c.HTTP.Transport}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return &Error{Method: http.MethodGet, URL: rawURL, Status: resp.StatusCode, Body: string(body)}
	}
	_, err = io.Copy(w, resp.Body)
	return err
}
