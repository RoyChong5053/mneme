package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// A capped audit argument must still report its real length: a log line
// showing 120 runes of a 500-rune query reads like query_max_chars is broken.
func TestSummarizeArgsReportsFullLengthWhenCapped(t *testing.T) {
	q := strings.Repeat("你", argPreviewRunes+200)
	out := summarizeArgs(map[string]any{"query": q})

	if !strings.Contains(out, strings.Repeat("你", argPreviewRunes)) {
		t.Fatalf("expected the first %d runes in the preview", argPreviewRunes)
	}
	if !strings.Contains(out, "[700 runes total]") {
		t.Fatalf("capped value must report its real rune count: %s", out)
	}
	if !utf8.ValidString(out) {
		t.Fatal("audit line must stay valid UTF-8")
	}
	if strings.Contains(out, "\n") {
		t.Fatal("audit line must stay single-line")
	}
}

func toolCallRequest(id int, name string) *http.Request {
	params, _ := json.Marshal(ToolCallRequest{Name: name, Arguments: map[string]any{}})
	body, _ := json.Marshal(Request{
		JSONRPC: JSONRPCVersion,
		ID:      json.RawMessage(fmt.Sprintf("%d", id)),
		Method:  MethodToolsCall,
		Params:  params,
	})
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:0"
	return req
}

// Concurrent tool calls must run one at a time: a small host cannot hold
// several collection searches in RAM at once.
func TestToolsCallSerialized(t *testing.T) {
	s := NewServer()
	var inFlight, maxInFlight, calls atomic.Int32
	s.RegisterTool(Tool{Name: "slow"}, func(ctx context.Context, args map[string]any) (any, error) {
		n := inFlight.Add(1)
		for {
			cur := maxInFlight.Load()
			if n <= cur || maxInFlight.CompareAndSwap(cur, n) {
				break
			}
		}
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		inFlight.Add(-1)
		return "ok", nil
	})

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			s.HandleMCP(rec, toolCallRequest(id, "slow"))
			if rec.Code != http.StatusOK {
				t.Errorf("call %d: status %d", id, rec.Code)
			}
		}(i)
	}
	wg.Wait()
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("max in-flight tool calls = %d, want 1", got)
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("completed calls = %d, want 5", got)
	}
}

// A request that gives up while queued must return promptly and never run.
func TestToolsCallQueuedCancelDoesNotRun(t *testing.T) {
	s := NewServer()
	started := make(chan struct{})
	release := make(chan struct{})
	s.RegisterTool(Tool{Name: "block"}, func(ctx context.Context, args map[string]any) (any, error) {
		close(started)
		<-release
		return "ok", nil
	})
	var secondRan atomic.Bool
	s.RegisterTool(Tool{Name: "second"}, func(ctx context.Context, args map[string]any) (any, error) {
		secondRan.Store(true)
		return "ok", nil
	})

	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		rec := httptest.NewRecorder()
		s.HandleMCP(rec, toolCallRequest(1, "block"))
	}()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	req := toolCallRequest(2, "second").WithContext(ctx)
	rec := httptest.NewRecorder()
	begin := time.Now()
	s.HandleMCP(rec, req)
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("queued cancel took %s, want prompt return", elapsed)
	}
	if !strings.Contains(rec.Body.String(), "cancelled while waiting") {
		t.Fatalf("queued cancel response = %s", rec.Body.String())
	}

	close(release)
	<-firstDone
	if secondRan.Load() {
		t.Fatal("cancelled queued tool call ran anyway")
	}
}
