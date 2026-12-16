package qoqo

// Temporary live reproduction probe. Run with:
//   QOQO_PROBE=1 QOQO_PROBE_HOME=$HOME/.forebrain QOQO_PROBE_MODEL=kmodel_latest \
//     go test ./plugins/subscriptions/qoqo -run TestProbeLiveTransport -v -count=1
// QOQO_PROBE_NOSTREAM=1 folds the answer instead of streaming.
// QOQO_PROBE_PAD=<runs> pads the prompt with N x 1000 chars to test size.
// Delete after use.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProbeLiveTransport(t *testing.T) {
	if os.Getenv("QOQO_PROBE") == "" {
		t.Skip("set QOQO_PROBE=1 to run the live probe")
	}
	home := os.Getenv("QOQO_PROBE_HOME")
	model := os.Getenv("QOQO_PROBE_MODEL")
	if model == "" {
		model = "kmodel_latest"
	}
	stream := os.Getenv("QOQO_PROBE_NOSTREAM") == ""
	pad := 0
	if v := os.Getenv("QOQO_PROBE_PAD"); v != "" {
		pad, _ = strconv.Atoi(v)
	}
	content := "你好"
	if pad > 0 {
		content = strings.Repeat("背景资料。", pad*250) + "你好"
	}
	payload := fmt.Sprintf(`{"model":%q,"stream":%t,"messages":[{"role":"user","content":%q}]}`,
		model, stream, content)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		"https://openapi.qoder.sh/v1/chat/completions", strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &Transport{Home: home}, Timeout: 120 * time.Second}
	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("model=%s pad=%d payload=%dB elapsed=%s err=%v", model, pad, len(payload), elapsed, err)
	}
	defer func() { _ = resp.Body.Close() }()
	t.Logf("model=%s pad=%d payload=%dB status=%d elapsed=%s ctype=%q",
		model, pad, len(payload), resp.StatusCode, elapsed, resp.Header.Get("Content-Type"))
	head, readErr := io.ReadAll(io.LimitReader(resp.Body, 4000))
	t.Logf("model=%s body=%q readErr=%v", model, string(head), readErr)
}
