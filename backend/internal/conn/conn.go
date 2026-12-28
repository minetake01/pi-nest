// Package conn is how one PiNest device reaches another: over TLS, with the keys
// of both sides checked. What is asked of the Hub is in hubclient.
package conn

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/trust"
)

const (
	// maxResponseBytes is the Hub's own limit for a context snapshot.
	maxResponseBytes = 64 << 20
	// maxConnections lets a screen ask for all parts of a long context at once
	// without a TLS connection for each.
	maxConnections = 8
)

// Error is a refusal: the other side answered, and said no.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// Temporary says that the same request may be taken later.
func (e *Error) Temporary() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}

// Unreachable means that no answer came, or only part of one.
type Unreachable struct{ Err error }

func (e *Unreachable) Error() string { return e.Err.Error() }
func (e *Unreachable) Unwrap() error { return e.Err }

// Client talks to one device whose key is known.
type Client struct {
	URL string
	// Peer is the key of the other side.
	Peer string
	tls  *tls.Config
	dial dialer
	http *http.Client
}

type dialer func(ctx context.Context, network, address string) (net.Conn, error)

var network dialer = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}).DialContext

// Dial prepares a client for the device with that key; any other is refused.
func Dial(key *trust.Key, address, peer string) (*Client, error) {
	return dialPeer(key, address, peer, network)
}

// Through prepares a client for the device with that key, whose connections are
// made by dial.
func Through(key *trust.Key, peer string, dial func(context.Context) (net.Conn, error)) (*Client, error) {
	return dialPeer(key, "https://node", peer, func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) })
}

func dialPeer(key *trust.Key, address, peer string, dial dialer) (*Client, error) {
	config, err := key.ClientTLS(peer)
	if err != nil {
		return nil, err
	}
	return newClient(address, peer, config, dial), nil
}

// Stranger prepares a client for a device met for the first time. Nothing
// vouches for the key it shows, which seen is told.
func Stranger(key *trust.Key, address string, seen func(peer string)) (*Client, error) {
	config, err := key.ProbeTLS(seen)
	if err != nil {
		return nil, err
	}
	return newClient(address, "", config, network), nil
}

func newClient(address, peer string, config *tls.Config, dial dialer) *Client {
	return &Client{URL: address, Peer: peer, tls: config, dial: dial, http: &http.Client{Transport: &http.Transport{
		TLSClientConfig: config, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 90 * time.Second,
		MaxConnsPerHost: maxConnections, MaxIdleConnsPerHost: maxConnections,
		DialContext: dial,
	}}}
}

func (c *Client) CloseIdle() { c.http.CloseIdleConnections() }

func (c *Client) WebSocket(ctx context.Context) (*websocket.Conn, error) {
	dialer := websocket.Dialer{TLSClientConfig: c.tls, HandshakeTimeout: 20 * time.Second, NetDialContext: c.dial}
	ws, response, err := dialer.DialContext(ctx, "wss"+strings.TrimPrefix(c.URL, "https")+"/ws", nil)
	if err != nil && response != nil {
		return nil, readError(response)
	}
	return ws, err
}

func readError(response *http.Response) error {
	failure := &Error{Status: response.StatusCode, Message: response.Status}
	var envelope struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&envelope) == nil && envelope.Error.Message != "" {
		failure.Code, failure.Message = envelope.Error.Code, envelope.Error.Message
	}
	return failure
}

// JSON sends and reads JSON. Numbers in an untyped result stay as they were
// written.
func (c *Client) JSON(ctx context.Context, method, path string, body, result any) error {
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return err
		}
	}
	answer, err := c.Bytes(ctx, method, path, data, "application/json")
	if err != nil || result == nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(answer))
	decoder.UseNumber()
	return decoder.Decode(result)
}

// Bytes sends a body, unless it is nil, and returns the answer to it.
func (c *Client) Bytes(ctx context.Context, method, path string, body []byte, contentType string) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.URL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, &Unreachable{err}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readError(response)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, &Unreachable{err}
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("the answer to %s is too large", path)
	}
	return data, nil
}

// Addressed reads an object that is named by the SHA-256 of its content, and
// checks that it is the one asked for.
func (c *Client) Addressed(ctx context.Context, path, digest string) ([]byte, error) {
	data, err := c.Bytes(ctx, http.MethodGet, path+url.PathEscape(digest), nil, "")
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
		return nil, fmt.Errorf("%s%s does not match its digest", path, digest)
	}
	return data, nil
}

// Snapshot reads one object of the write-once store, which the Hub and the nodes
// have.
func (c *Client) Snapshot(ctx context.Context, digest string) ([]byte, error) {
	return c.Addressed(ctx, "/api/snapshots/", digest)
}
