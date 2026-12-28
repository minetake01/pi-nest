package hubconn

import (
	"bufio"
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// TunnelProtocol is what a connection to the Hub turns into when it becomes one
// half of a tunnel. A GUI and a node that cannot reach each other both connect
// to the Hub, which passes the bytes on. Inside, they speak TLS with each
// other's keys, so the Hub can read and change nothing.
const TunnelProtocol = "pinest-tunnel"

// Tunnel asks the Hub for a connection to the node with that key.
func (c *Client) Tunnel(ctx context.Context, node string) (net.Conn, error) {
	return c.upgrade(ctx, "/api/tunnels?node="+url.QueryEscape(node))
}

// Attach is how a node takes the other end of a tunnel the Hub told it of.
func (c *Client) Attach(ctx context.Context, id string) (net.Conn, error) {
	return c.upgrade(ctx, "/api/tunnels/"+url.PathEscape(id))
}

func (c *Client) upgrade(ctx context.Context, path string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+path, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", TunnelProtocol)
	raw, err := c.dial(ctx, "tcp", request.URL.Host)
	if err != nil {
		return nil, err
	}
	conn := tls.Client(raw, c.tls)
	stop := context.AfterFunc(ctx, func() { _ = raw.SetDeadline(time.Unix(1, 0)) })
	reader := bufio.NewReader(conn)
	response, err := func() (*http.Response, error) {
		if err := request.Write(conn); err != nil {
			return nil, err
		}
		return http.ReadResponse(reader, request)
	}()
	if err == nil && response.StatusCode != http.StatusSwitchingProtocols {
		err = readError(response)
	}
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &tunnelConn{Conn: conn, reader: reader}, nil
}

// tunnelConn first gives out what was read together with the Hub's answer.
type tunnelConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *tunnelConn) Read(data []byte) (int, error) { return c.reader.Read(data) }

// Through prepares a client for the node with that key, whose connections are
// made by dial.
func Through(key *trust.Key, node string, dial func(context.Context) (net.Conn, error)) (*Client, error) {
	return newClient(key, "https://node", node, func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) })
}
