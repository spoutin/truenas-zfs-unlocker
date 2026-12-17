package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestRunOneShotUnlock(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()

		ctx := r.Context()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(data, &req)

			var res any
			switch req.Method {
			case "auth.login_ex":
				res = map[string]any{"response_type": "SUCCESS"}
			case "pool.dataset.get_instance":
				res = map[string]any{"id": "tank/backups", "locked": false}
			}
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
			_ = conn.Write(ctx, websocket.MessageText, b)
		}
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	env := []string{
		"TRUENAS_HOST=" + strings.TrimPrefix(srv.URL, "https://"),
		"TRUENAS_USERNAME=svc",
		"TRUENAS_API_KEY=1-secret",
		"SKIP_CERT_VERIFY=true",
		"ZFS__tank__backups=my-passphrase",
	}

	if err := run(context.Background(), []string{"unlock"}, env, logger); err != nil {
		t.Fatalf("run(unlock) unexpected error: %v\nlogs:\n%s", err, logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "already_unlocked") {
		t.Errorf("expected already_unlocked in logs, got:\n%s", logBuf.String())
	}
	if strings.Contains(logBuf.String(), "my-passphrase") || strings.Contains(logBuf.String(), "1-secret") {
		t.Errorf("logs leaked secrets:\n%s", logBuf.String())
	}
}
