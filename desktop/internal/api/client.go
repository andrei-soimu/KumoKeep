// Package api is a client for the parts of the KumoKeep API the sync client
// uses (api/openapi.yaml): device tokens, files, sync and tus uploads.
package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Error is an API error response.
type Error struct {
	Status  int
	Code    string         `json:"error"`
	Field   string         `json:"field"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params"`
}

func (e *Error) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s (%d %s)", e.Message, e.Status, e.Code)
	}
	return fmt.Sprintf("server returned %d %s", e.Status, e.Code)
}

// IsCode reports whether err is an API error with this code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// ErrSignedOut means the refresh token was rejected: the device was revoked
// on the Devices page, or the token expired. Sign in again.
var ErrSignedOut = errors.New("signed out: this device's sign-in is no longer valid")

// TokenStore keeps the refresh token between runs (the OS keyring).
type TokenStore interface {
	Load() (string, error)
	Save(refreshToken string) error
}

type Client struct {
	base   string
	http   *http.Client
	stream *http.Client // no overall timeout, for downloads, uploads and events
	tokens TokenStore
	agent  string

	mu        sync.Mutex
	access    string
	accessExp time.Time
}

// New returns a client for the server origin (https://cloud.example.com).
func New(server string, tokens TokenStore, userAgent string) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 60 * time.Second
	return &Client{
		base:   strings.TrimRight(server, "/"),
		http:   &http.Client{Timeout: 60 * time.Second, Transport: transport},
		stream: &http.Client{Transport: transport},
		tokens: tokens,
		agent:  userAgent,
	}
}

func (c *Client) Server() string { return c.base }

// Tokens is a device token response.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Device       Device `json:"device"`
}

type Device struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

// ExchangeCode finishes a device sign-in and stores the refresh token.
func (c *Client) ExchangeCode(ctx context.Context, code, verifier, redirectURI string) (Device, error) {
	t, err := c.token(ctx, map[string]string{
		"grant_type": "authorization_code", "code": code, "code_verifier": verifier, "redirect_uri": redirectURI,
	})
	if err != nil {
		return Device{}, err
	}
	return t.Device, nil
}

func (c *Client) token(ctx context.Context, body map[string]string) (Tokens, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/api/v1/devices/token", bytes.NewReader(b))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.agent)
	resp, err := c.http.Do(req)
	if err != nil {
		return Tokens{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Tokens{}, readError(resp)
	}
	var t Tokens
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return Tokens{}, err
	}
	// Store the new refresh token before using the access token: the old
	// one is now spent, and presenting it again would revoke the device.
	if err := c.tokens.Save(t.RefreshToken); err != nil {
		return Tokens{}, fmt.Errorf("saving the refresh token: %w", err)
	}
	c.access, c.accessExp = t.AccessToken, time.Now().Add(time.Duration(t.ExpiresIn)*time.Second-30*time.Second)
	return t, nil
}

// accessToken returns a valid access token, refreshing it if needed.
// stale is a token the server just rejected.
func (c *Client) accessToken(ctx context.Context, stale string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.access != "" && c.access != stale && time.Now().Before(c.accessExp) {
		return c.access, nil
	}
	refresh, err := c.tokens.Load()
	if err != nil {
		return "", err
	}
	if refresh == "" {
		return "", ErrSignedOut
	}
	_, err = c.token(ctx, map[string]string{"grant_type": "refresh_token", "refresh_token": refresh})
	if IsCode(err, "invalid_grant") {
		return "", ErrSignedOut
	}
	if err != nil {
		return "", err
	}
	return c.access, nil
}

// do sends an authenticated request built by mk, refreshing the access
// token and retrying once if the server rejects it.
func (c *Client) do(ctx context.Context, hc *http.Client, mk func() (*http.Request, error)) (*http.Response, error) {
	stale := ""
	for attempt := 0; ; attempt++ {
		tok, err := c.accessToken(ctx, stale)
		if err != nil {
			return nil, err
		}
		req, err := mk()
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("User-Agent", c.agent)
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			resp.Body.Close()
			stale = tok
			continue
		}
		return resp, nil
	}
}

func (c *Client) jsonCall(ctx context.Context, method, path string, headers map[string]string, in, out any) error {
	var body []byte
	if in != nil {
		body, _ = json.Marshal(in)
	}
	resp, err := c.do(ctx, c.http, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, method, c.base+"/api/v1"+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return req, nil
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readError(resp)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func readError(resp *http.Response) error {
	e := &Error{Status: resp.StatusCode}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(e); err != nil || e.Code == "" {
		e.Code = http.StatusText(resp.StatusCode)
	}
	return e
}

// Node is a server file or folder.
type Node struct {
	ID       string  `json:"id"`
	ParentID *string `json:"parent_id"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`
	Path     string  `json:"path"`
	Size     int64   `json:"size"`
	SHA256   string  `json:"sha256"`
	MtimeMs  int64   `json:"mtime_ms"`
	Version  int64   `json:"version"`
}

func (n Node) IsDir() bool { return n.Kind == "dir" }

// Resolve returns the node at a server path.
func (c *Client) Resolve(ctx context.Context, path string) (Node, error) {
	var n Node
	err := c.jsonCall(ctx, "GET", "/files?path="+url.QueryEscape(path), nil, nil, &n)
	return n, err
}

// Mkdir creates a folder.
func (c *Client) Mkdir(ctx context.Context, parentID, name string) (Node, error) {
	var n Node
	err := c.jsonCall(ctx, "POST", "/files/"+url.PathEscape(parentID)+"/children", nil,
		map[string]string{"name": name, "kind": "dir"}, &n)
	return n, err
}

// Move renames and/or moves a node, if it is still at version.
func (c *Client) Move(ctx context.Context, id, parentID, name string, version int64) (Node, error) {
	body := map[string]string{}
	if parentID != "" {
		body["parent_id"] = parentID
	}
	if name != "" {
		body["name"] = name
	}
	var n Node
	err := c.jsonCall(ctx, "PATCH", "/files/"+url.PathEscape(id), ifMatch(version), body, &n)
	return n, err
}

// RevokeSelf signs this device out on the server, so it leaves the
// Devices page.
func (c *Client) RevokeSelf(ctx context.Context) error {
	return c.jsonCall(ctx, "DELETE", "/devices/current", nil, nil, nil)
}

// Trash moves a node to the server trash, if it is still at version.
func (c *Client) Trash(ctx context.Context, id string, version int64) error {
	return c.jsonCall(ctx, "DELETE", "/files/"+url.PathEscape(id), ifMatch(version), nil, nil)
}

func ifMatch(version int64) map[string]string {
	if version <= 0 {
		return nil
	}
	return map[string]string{"If-Match": `"` + strconv.FormatInt(version, 10) + `"`}
}

// SnapshotPage is one page of a subtree listing.
type SnapshotPage struct {
	Nodes         []Node  `json:"nodes"`
	Cursor        int64   `json:"cursor"`
	NextPageToken *string `json:"next_page_token"`
}

func (c *Client) Snapshot(ctx context.Context, id, pageToken string) (SnapshotPage, error) {
	q := url.Values{"limit": {"1000"}}
	if id != "" {
		q.Set("id", id)
	} else {
		q.Set("path", "/")
	}
	if pageToken != "" {
		q.Set("page_token", pageToken)
	}
	var p SnapshotPage
	err := c.jsonCall(ctx, "GET", "/sync/snapshot?"+q.Encode(), nil, nil, &p)
	return p, err
}

type Change struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
	Node    *Node  `json:"node"`
}

type ChangesPage struct {
	Changes []Change `json:"changes"`
	Cursor  int64    `json:"cursor"`
	HasMore bool     `json:"has_more"`
}

// Changes returns what changed after cursor. A pruned cursor is
// IsCode(err, "cursor_expired"): take a new snapshot.
func (c *Client) Changes(ctx context.Context, cursor int64) (ChangesPage, error) {
	var p ChangesPage
	err := c.jsonCall(ctx, "GET", "/sync/changes?limit=1000&cursor="+strconv.FormatInt(cursor, 10), nil, nil, &p)
	return p, err
}

// Download opens a file's content.
func (c *Client) Download(ctx context.Context, id string) (io.ReadCloser, error) {
	resp, err := c.do(ctx, c.stream, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, "GET", c.base+"/api/v1/files/"+url.PathEscape(id)+"/content", nil)
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, readError(resp)
	}
	return resp.Body, nil
}

// Upload describes a file to create or replace.
type Upload struct {
	ParentID    string
	Name        string
	BaseVersion int64 // version being replaced, 0 for a new file
	SHA256      string
	MtimeMs     int64
	Size        int64
	Body        io.ReaderAt
}

// Upload sends a file with tus, resuming after dropped connections, and
// returns the resulting node id and version.
func (c *Client) Upload(ctx context.Context, u Upload) (string, int64, error) {
	meta := []string{
		"parent_id " + b64(u.ParentID),
		"name " + b64(u.Name),
		"base_version " + b64(strconv.FormatInt(u.BaseVersion, 10)),
		"sha256 " + b64(u.SHA256),
		"mtime_ms " + b64(strconv.FormatInt(u.MtimeMs, 10)),
	}
	resp, err := c.do(ctx, c.http, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/api/v1/uploads", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Length", strconv.FormatInt(u.Size, 10))
		req.Header.Set("Upload-Metadata", strings.Join(meta, ","))
		return req, nil
	})
	if err != nil {
		return "", 0, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return "", 0, readError(resp)
	}
	if id, v, ok := nodeHeaders(resp); ok { // empty file: done already
		return id, v, nil
	}
	loc, err := resp.Location()
	if err != nil {
		return "", 0, err
	}
	var offset int64
	for attempt := 0; ; attempt++ {
		id, v, done, err := c.uploadFrom(ctx, loc.String(), u, offset)
		if done || err == nil {
			return id, v, err
		}
		var apiErr *Error
		if errors.As(err, &apiErr) || errors.Is(err, ErrSignedOut) || ctx.Err() != nil || attempt == 4 {
			c.cancelUpload(loc.String())
			return "", 0, err
		}
		// Connection dropped: ask how much arrived and continue from there.
		time.Sleep(time.Duration(attempt+1) * time.Second)
		if offset, err = c.uploadOffset(ctx, loc.String()); err != nil {
			c.cancelUpload(loc.String())
			return "", 0, err
		}
	}
}

func (c *Client) uploadFrom(ctx context.Context, loc string, u Upload, offset int64) (string, int64, bool, error) {
	resp, err := c.do(ctx, c.stream, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "PATCH", loc, io.NewSectionReader(u.Body, offset, u.Size-offset))
		if err != nil {
			return nil, err
		}
		req.ContentLength = u.Size - offset
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Offset", strconv.FormatInt(offset, 10))
		req.Header.Set("Content-Type", "application/offset+octet-stream")
		return req, nil
	})
	if err != nil {
		return "", 0, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return "", 0, true, readError(resp)
	}
	id, v, ok := nodeHeaders(resp)
	if !ok {
		return "", 0, true, errors.New("upload finished without a node id")
	}
	return id, v, true, nil
}

func (c *Client) uploadOffset(ctx context.Context, loc string) (int64, error) {
	resp, err := c.do(ctx, c.http, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "HEAD", loc, nil)
		if err == nil {
			req.Header.Set("Tus-Resumable", "1.0.0")
		}
		return req, err
	})
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, &Error{Status: resp.StatusCode, Code: "upload_gone"}
	}
	return strconv.ParseInt(resp.Header.Get("Upload-Offset"), 10, 64)
}

func (c *Client) cancelUpload(loc string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := c.do(ctx, c.http, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "DELETE", loc, nil)
		if err == nil {
			req.Header.Set("Tus-Resumable", "1.0.0")
		}
		return req, err
	})
	if err == nil {
		resp.Body.Close()
	}
}

func nodeHeaders(resp *http.Response) (string, int64, bool) {
	id := resp.Header.Get("Kumokeep-Node-Id")
	v, err := strconv.ParseInt(resp.Header.Get("Kumokeep-Node-Version"), 10, 64)
	return id, v, id != "" && err == nil
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// Events follows the change notification stream, calling onChange with the
// new cursor for each change (and once at the start with the current one).
// It returns when the stream ends or ctx is done.
func (c *Client) Events(ctx context.Context, onChange func(cursor int64)) error {
	resp, err := c.do(ctx, c.stream, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/api/v1/sync/events", nil)
		if err == nil {
			req.Header.Set("Accept", "text/event-stream")
		}
		return req, err
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return readError(resp)
	}
	// Heartbeats arrive every 25 s; a silent minute means a dead connection.
	alive := time.AfterFunc(time.Minute, func() { resp.Body.Close() })
	defer alive.Stop()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		alive.Reset(time.Minute)
		line := sc.Text()
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			var ev struct{ Cursor int64 }
			if json.Unmarshal([]byte(data), &ev) == nil {
				onChange(ev.Cursor)
			}
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return err
	}
	return ctx.Err()
}
