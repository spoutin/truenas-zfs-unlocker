package truenas

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/coder/websocket"
)

// Options configures a connection to a TrueNAS 27.0+ WebSocket API endpoint.
type Options struct {
	Host           string
	Username       string
	APIKey         string
	SkipCertVerify bool
}

// Client communicates with TrueNAS via JSON-RPC 2.0 over WebSocket.
type Client struct {
	conn   *websocket.Conn
	nextID atomic.Int64
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("jsonrpc error %d: %s (%s)", e.Code, e.Message, string(e.Data))
	}
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Dial connects to wss://<host>/api/current and authenticates the session.
func Dial(ctx context.Context, opts Options) (*Client, error) {
	endpoint := buildEndpoint(opts.Host)

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: opts.SkipCertVerify, //nolint:gosec // Explicitly controlled by SKIP_CERT_VERIFY for self-signed NAS certs.
	}

	conn, _, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", endpoint, err)
	}
	// Allow larger responses (e.g., datasets with many properties).
	conn.SetReadLimit(4 << 20)

	c := &Client{conn: conn}
	if err := c.authenticate(ctx, opts.Username, opts.APIKey); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Close closes the underlying WebSocket connection.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close(websocket.StatusNormalClosure, "")
}

// Call invokes a JSON-RPC 2.0 method and returns the raw JSON result.
// Any asynchronous server notifications received while waiting are ignored.
func (c *Client) Call(ctx context.Context, method string, params ...any) (json.RawMessage, error) {
	if params == nil {
		params = []any{}
	}
	id := c.nextID.Add(1)
	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshaling %s request: %w", method, err)
	}
	if err := c.conn.Write(ctx, websocket.MessageText, payload); err != nil {
		return nil, fmt.Errorf("sending %s request: %w", method, err)
	}

	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return nil, fmt.Errorf("reading %s response: %w", method, err)
		}

		var resp rpcResponse
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, fmt.Errorf("decoding %s response: %w", method, err)
		}

		// Ignore server-push notifications (no id field).
		if len(resp.ID) == 0 || string(resp.ID) == "null" {
			continue
		}

		var respID int64
		if err := json.Unmarshal(resp.ID, &respID); err != nil || respID != id {
			continue
		}

		if resp.Error != nil {
			return nil, fmt.Errorf("%s failed: %w", method, resp.Error)
		}
		return resp.Result, nil
	}
}

func (c *Client) authenticate(ctx context.Context, username, apiKey string) error {
	if username != "" {
		raw, err := c.Call(ctx, "auth.login_ex", map[string]any{
			"mechanism": "API_KEY_PLAIN",
			"username":  username,
			"api_key":   apiKey,
		})
		if err != nil {
			return fmt.Errorf("authenticating via auth.login_ex: %w", err)
		}
		var res struct {
			ResponseType string `json:"response_type"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return fmt.Errorf("decoding auth.login_ex response: %w", err)
		}
		if res.ResponseType != "SUCCESS" {
			return fmt.Errorf("authentication rejected by TrueNAS (response_type=%q)", res.ResponseType)
		}
		return nil
	}

	raw, err := c.Call(ctx, "auth.login_with_api_key", apiKey)
	if err != nil {
		return fmt.Errorf("authenticating via auth.login_with_api_key: %w", err)
	}
	var ok bool
	if err := json.Unmarshal(raw, &ok); err != nil {
		return fmt.Errorf("decoding auth.login_with_api_key response: %w", err)
	}
	if !ok {
		return fmt.Errorf("authentication rejected by TrueNAS (invalid API key)")
	}
	return nil
}

func buildEndpoint(host string) string {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "https://")
	h = strings.TrimPrefix(h, "http://")
	h = strings.TrimPrefix(h, "wss://")
	h = strings.TrimPrefix(h, "ws://")
	h = strings.TrimRight(h, "/")
	return "wss://" + h + "/api/current"
}
