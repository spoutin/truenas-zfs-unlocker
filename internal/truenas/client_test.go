package truenas_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ablack/truenas-zfs-unlocker/internal/config"
	"github.com/ablack/truenas-zfs-unlocker/internal/truenas"
	"github.com/coder/websocket"
)

type rpcRequest struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      any               `json:"id"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params"`
}

type rpcHandler func(ctx context.Context, conn *websocket.Conn, req rpcRequest)

func startMockTrueNAS(t *testing.T, handler rpcHandler) (host string, cleanup func()) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/current" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("websocket.Accept: %v", err)
			return
		}
		defer conn.CloseNow()

		ctx := r.Context()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var req rpcRequest
			if err := json.Unmarshal(data, &req); err != nil {
				t.Errorf("unmarshal request: %v", err)
				return
			}
			handler(ctx, conn, req)
		}
	}))

	host = strings.TrimPrefix(srv.URL, "https://")
	return host, srv.Close
}

func sendJSON(t *testing.T, ctx context.Context, conn *websocket.Conn, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
		t.Errorf("conn.Write: %v", err)
	}
}

func TestUnlockWithLoginExAndNotificationHandling(t *testing.T) {
	var mu sync.Mutex
	var calls []string

	host, cleanup := startMockTrueNAS(t, func(ctx context.Context, conn *websocket.Conn, req rpcRequest) {
		mu.Lock()
		calls = append(calls, req.Method)
		mu.Unlock()

		switch req.Method {
		case "auth.login_ex":
			var payload struct {
				Mechanism string `json:"mechanism"`
				Username  string `json:"username"`
				APIKey    string `json:"api_key"`
			}
			if err := json.Unmarshal(req.Params[0], &payload); err != nil {
				t.Errorf("unmarshal login_ex: %v", err)
			}
			if payload.Mechanism != "API_KEY_PLAIN" || payload.Username != "backup-svc" || payload.APIKey != "1-secret" {
				t.Errorf("unexpected login_ex payload: %+v", payload)
			}
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"response_type": "SUCCESS"},
			})

		case "pool.dataset.get_instance":
			var ds string
			_ = json.Unmarshal(req.Params[0], &ds)
			locked := ds == "tank/locked"
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"id":     ds,
					"locked": locked,
				},
			})

		case "pool.dataset.unlock":
			// Emit an unsolicited notification before sending the actual response.
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"method":  "collection_update",
				"params": map[string]any{
					"msg":        "changed",
					"collection": "core.get_jobs",
					"fields":     map[string]any{"id": 99},
				},
			})

			var ds string
			var opts struct {
				Force             bool `json:"force"`
				ToggleAttachments bool `json:"toggle_attachments"`
				Datasets          []struct {
					Name       string `json:"name"`
					Passphrase string `json:"passphrase"`
				} `json:"datasets"`
			}
			_ = json.Unmarshal(req.Params[0], &ds)
			_ = json.Unmarshal(req.Params[1], &opts)

			if ds != "tank/locked" || !opts.Force || !opts.ToggleAttachments ||
				len(opts.Datasets) != 1 || opts.Datasets[0].Name != "tank/locked" || opts.Datasets[0].Passphrase != "pass123" {
				t.Errorf("unexpected unlock params: ds=%q opts=%+v", ds, opts)
			}

			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"unlocked": []string{"tank/locked"},
					"failed":   map[string]any{},
				},
			})
		}
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := truenas.Dial(ctx, truenas.Options{
		Host:           host,
		Username:       "backup-svc",
		APIKey:         "1-secret",
		SkipCertVerify: true,
	})
	if err != nil {
		t.Fatalf("Dial() unexpected error: %v", err)
	}
	defer client.Close()

	results := client.EnsureUnlocked(ctx, []config.Dataset{
		{Path: "tank/open", Passphrase: "unused"},
		{Path: "tank/locked", Passphrase: "pass123"},
	})

	if len(results) != 2 {
		t.Fatalf("len(results) = %d, want 2", len(results))
	}
	if results[0].Status != truenas.StatusAlreadyUnlocked || results[0].Err != nil {
		t.Errorf("results[0] = %+v, want AlreadyUnlocked", results[0])
	}
	if results[1].Status != truenas.StatusUnlocked || results[1].Err != nil {
		t.Errorf("results[1] = %+v, want Unlocked", results[1])
	}

	mu.Lock()
	defer mu.Unlock()
	// Ensure unlock was called only once (for tank/locked, not tank/open).
	unlockCalls := 0
	for _, m := range calls {
		if m == "pool.dataset.unlock" {
			unlockCalls++
		}
	}
	if unlockCalls != 1 {
		t.Errorf("pool.dataset.unlock calls = %d, want 1 (calls=%v)", unlockCalls, calls)
	}
}

func TestLoginWithAPIKeyFallbackAndJobPolling(t *testing.T) {
	var polls int
	host, cleanup := startMockTrueNAS(t, func(ctx context.Context, conn *websocket.Conn, req rpcRequest) {
		switch req.Method {
		case "auth.login_with_api_key":
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  true,
			})
		case "pool.dataset.get_instance":
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"id": "pool/data", "locked": true},
			})
		case "pool.dataset.unlock":
			// TrueNAS 27.0 job methods return a numeric job ID.
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  42,
			})
		case "core.get_jobs":
			polls++
			state := "RUNNING"
			var result any
			if polls >= 2 {
				state = "SUCCESS"
				result = map[string]any{
					"unlocked": []string{"pool/data"},
					"failed":   map[string]any{},
				}
			}
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": []map[string]any{
					{
						"id":     42,
						"state":  state,
						"result": result,
						"error":  nil,
					},
				},
			})
		}
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := truenas.Dial(ctx, truenas.Options{
		Host:           host,
		APIKey:         "1-legacy-key",
		SkipCertVerify: true,
	})
	if err != nil {
		t.Fatalf("Dial() unexpected error: %v", err)
	}
	defer client.Close()

	results := client.EnsureUnlocked(ctx, []config.Dataset{
		{Path: "pool/data", Passphrase: "secret"},
	})
	if len(results) != 1 || results[0].Status != truenas.StatusUnlocked || results[0].Err != nil {
		t.Fatalf("results = %+v, want Unlocked with nil Err", results)
	}
	if polls < 2 {
		t.Errorf("core.get_jobs polls = %d, want >= 2", polls)
	}
}

func TestUnlockJobFailedStateReturnsError(t *testing.T) {
	host, cleanup := startMockTrueNAS(t, func(ctx context.Context, conn *websocket.Conn, req rpcRequest) {
		switch req.Method {
		case "auth.login_with_api_key":
			sendJSON(t, ctx, conn, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": true})
		case "pool.dataset.get_instance":
			sendJSON(t, ctx, conn, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"id": "pool/data", "locked": true}})
		case "pool.dataset.unlock":
			sendJSON(t, ctx, conn, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": 77})
		case "core.get_jobs":
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": []map[string]any{
					{
						"id":    77,
						"state": "FAILED",
						"error": "Key verification failed",
					},
				},
			})
		}
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := truenas.Dial(ctx, truenas.Options{
		Host:           host,
		APIKey:         "1-key",
		SkipCertVerify: true,
	})
	if err != nil {
		t.Fatalf("Dial() unexpected error: %v", err)
	}
	defer client.Close()

	results := client.EnsureUnlocked(ctx, []config.Dataset{
		{Path: "pool/data", Passphrase: "bad-passphrase"},
	})
	if len(results) != 1 || results[0].Status != truenas.StatusFailed || results[0].Err == nil {
		t.Fatalf("results = %+v, want StatusFailed with error", results)
	}
	if !strings.Contains(results[0].Err.Error(), "Key verification failed") {
		t.Errorf("Err = %q, want substring %q", results[0].Err.Error(), "Key verification failed")
	}
}

func TestUnlockFailureReportedWithoutLeakingSecrets(t *testing.T) {
	host, cleanup := startMockTrueNAS(t, func(ctx context.Context, conn *websocket.Conn, req rpcRequest) {
		switch req.Method {
		case "auth.login_with_api_key":
			sendJSON(t, ctx, conn, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": true})
		case "pool.dataset.get_instance":
			sendJSON(t, ctx, conn, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"id": "tank/vault", "locked": true}})
		case "pool.dataset.unlock":
			sendJSON(t, ctx, conn, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"unlocked": []string{},
					"failed": map[string]any{
						"tank/vault": map[string]any{"error": "Invalid passphrase"},
					},
				},
			})
		}
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := truenas.Dial(ctx, truenas.Options{
		Host:           host,
		APIKey:         "1-key",
		SkipCertVerify: true,
	})
	if err != nil {
		t.Fatalf("Dial() unexpected error: %v", err)
	}
	defer client.Close()

	results := client.EnsureUnlocked(ctx, []config.Dataset{
		{Path: "tank/vault", Passphrase: "wrong-super-secret-passphrase"},
	})
	if len(results) != 1 {
		t.Fatalf("len(results) = %d, want 1", len(results))
	}
	if results[0].Status != truenas.StatusFailed || results[0].Err == nil {
		t.Fatalf("results[0] = %+v, want StatusFailed with error", results[0])
	}
	if !strings.Contains(results[0].Err.Error(), "Invalid passphrase") {
		t.Errorf("Err = %q, want substring %q", results[0].Err.Error(), "Invalid passphrase")
	}
	if strings.Contains(results[0].Err.Error(), "wrong-super-secret-passphrase") {
		t.Errorf("Err leaked passphrase: %q", results[0].Err.Error())
	}
}

func TestDialRejectsSelfSignedCertByDefault(t *testing.T) {
	host, cleanup := startMockTrueNAS(t, func(ctx context.Context, conn *websocket.Conn, req rpcRequest) {})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := truenas.Dial(ctx, truenas.Options{
		Host:           host,
		APIKey:         "1-key",
		SkipCertVerify: false,
	})
	if err == nil {
		t.Fatal("expected TLS verification error for self-signed cert, got nil")
	}
}

func TestDialAuthFailureReturnsError(t *testing.T) {
	host, cleanup := startMockTrueNAS(t, func(ctx context.Context, conn *websocket.Conn, req rpcRequest) {
		sendJSON(t, ctx, conn, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"response_type": "AUTH_ERR"},
		})
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := truenas.Dial(ctx, truenas.Options{
		Host:           host,
		Username:       "backup-svc",
		APIKey:         "1-bad-secret-key",
		SkipCertVerify: true,
	})
	if err == nil {
		t.Fatal("expected auth error, got nil")
	}
	if strings.Contains(err.Error(), "1-bad-secret-key") {
		t.Errorf("auth error leaked API key: %q", err.Error())
	}
}
