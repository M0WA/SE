package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nhooyr.io/websocket"
)

func TestNewComfyClientID_ReturnsNonEmptyUniqueIDs(t *testing.T) {
	a := newComfyClientID()
	b := newComfyClientID()
	if a == "" || b == "" {
		t.Fatal("expected a non-empty client id")
	}
	if a == b {
		t.Fatalf("expected two calls to return distinct ids, both got %q", a)
	}
}

func TestComfyWebsocketURL_DerivesSchemeHostAndQuery(t *testing.T) {
	cases := []struct {
		name          string
		comfyReadyURL string
		want          string
	}{
		{"http becomes ws", "http://127.0.0.1:8188/system_stats", "ws://127.0.0.1:8188/ws?clientId=abc"},
		{"https becomes wss", "https://comfy.example:8443/system_stats", "wss://comfy.example:8443/ws?clientId=abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := comfyWebsocketURL(tc.comfyReadyURL, "abc")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("expected %q, got %q", tc.want, got)
			}
		})
	}
}

func TestComfyWebsocketURL_InvalidReadyURLRejected(t *testing.T) {
	if _, err := comfyWebsocketURL("not-a-url", "abc"); err == nil {
		t.Fatal("expected an error for an invalid comfyReadyURL")
	}
}

// newFakeComfyWebsocketServer starts an httptest.Server that accepts
// exactly one websocket connection per client dial and writes msgs
// (each already a complete JSON text frame) to it in order, then closes
// the connection -- a minimal stand-in for ComfyUI's own /ws, enough to
// drive watchComfyProgressOnce/runComfyProgressWatcher without a real
// ComfyUI instance.
func newFakeComfyWebsocketServer(t *testing.T, msgs ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for _, m := range msgs {
			if err := conn.Write(r.Context(), websocket.MessageText, []byte(m)); err != nil {
				return
			}
		}
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// comfyReadyURLForWS turns an httptest.Server's own http:// URL into the
// shape comfyReadyURL is always configured as (a path ending in
// /system_stats, per comfyOrigin's own doc comment) -- the actual path
// is never read by comfyOrigin/comfyWebsocketURL, only scheme+host, so
// any path would do, but this matches production shape instead of an
// arbitrary one.
func comfyReadyURLForWS(srv *httptest.Server) string {
	return srv.URL + "/system_stats"
}

// TestWatchComfyProgressOnce_ProgressFrameLandsInMap proves a real
// "progress" frame, round-tripped through a real (if fake) websocket
// connection, ends up in generateProgressByJob keyed by prompt_id.
// TestHandleComfyProgressFrame_InitializesNilMap proves
// handleComfyProgressFrame lazily initializes generateProgressByJob when
// it's nil (a Controller{} literal, as every test but NewController's
// own builds one, starts with every map field at its zero value) rather
// than panicking on a nil-map write.
func TestHandleComfyProgressFrame_InitializesNilMap(t *testing.T) {
	c := newTestController(newFakeUnits(), newFakeReady())
	c.generateProgressByJob = nil
	c.handleComfyProgressFrame([]byte(`{"type":"progress","data":{"value":1,"max":2,"prompt_id":"job-1"}}`))
	if c.generateProgressByJob == nil {
		t.Fatal("expected generateProgressByJob to be initialized")
	}
	if got := c.generateProgressByJob["job-1"]; got != (generateProgress{Value: 1, Max: 2}) {
		t.Fatalf("expected {1 2}, got %+v", got)
	}
}

func TestWatchComfyProgressOnce_ProgressFrameLandsInMap(t *testing.T) {
	srv := newFakeComfyWebsocketServer(t, `{"type":"progress","data":{"value":7,"max":20,"prompt_id":"abc-123","node":"405:339"}}`)
	c := newTestController(newFakeUnits(), newFakeReady())
	c.comfyReadyURL = comfyReadyURLForWS(srv)
	c.comfyClientID = "test-client"
	c.generateProgressByJob = make(map[string]generateProgress)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.watchComfyProgressOnce(ctx)

	got, ok := c.generateProgressByJob["abc-123"]
	if !ok {
		t.Fatal("expected a generateProgressByJob entry for abc-123")
	}
	if got != (generateProgress{Value: 7, Max: 20}) {
		t.Fatalf("expected {7 20}, got %+v", got)
	}
}

// TestWatchComfyProgressOnce_IgnoresNonProgressMessages proves every
// other message type ComfyUI sends over the same socket (status/
// executing/executed/progress_state/execution_error/...) never writes
// anything into generateProgressByJob -- this watcher only ever acts on
// "progress".
func TestWatchComfyProgressOnce_IgnoresNonProgressMessages(t *testing.T) {
	srv := newFakeComfyWebsocketServer(t,
		`{"type":"status","data":{"status":{"exec_info":{"queue_remaining":0}}}}`,
		`{"type":"executing","data":{"node":null,"prompt_id":"abc-123"}}`,
	)
	c := newTestController(newFakeUnits(), newFakeReady())
	c.comfyReadyURL = comfyReadyURLForWS(srv)
	c.generateProgressByJob = make(map[string]generateProgress)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.watchComfyProgressOnce(ctx)

	if len(c.generateProgressByJob) != 0 {
		t.Fatalf("expected no progress entries, got %+v", c.generateProgressByJob)
	}
}

// TestWatchComfyProgressOnce_MalformedFrameIgnored proves a frame that
// doesn't even decode as the outer {type,data} envelope, or whose data
// doesn't decode into comfyProgressData, is silently ignored rather than
// panicking or blocking the read loop -- this is a best-effort cache
// feed, never an error path anything else observes.
func TestWatchComfyProgressOnce_MalformedFrameIgnored(t *testing.T) {
	srv := newFakeComfyWebsocketServer(t,
		`not even json`,
		`{"type":"progress","data":"not an object"}`,
		`{"type":"progress","data":{"value":1,"max":2}}`, // missing prompt_id
	)
	c := newTestController(newFakeUnits(), newFakeReady())
	c.comfyReadyURL = comfyReadyURLForWS(srv)
	c.generateProgressByJob = make(map[string]generateProgress)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.watchComfyProgressOnce(ctx)

	if len(c.generateProgressByJob) != 0 {
		t.Fatalf("expected no progress entries from malformed frames, got %+v", c.generateProgressByJob)
	}
}

// TestWatchComfyProgressOnce_MisconfiguredReadyURLReturnsImmediately
// proves a bad comfyReadyURL makes this return right away (logging, not
// panicking) rather than ever blocking -- this must never be able to
// wedge the one goroutine that owns it.
func TestWatchComfyProgressOnce_MisconfiguredReadyURLReturnsImmediately(t *testing.T) {
	c := newTestController(newFakeUnits(), newFakeReady())
	c.comfyReadyURL = "not-a-url"
	done := make(chan struct{})
	go func() {
		c.watchComfyProgressOnce(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("expected watchComfyProgressOnce to return immediately for an invalid comfyReadyURL")
	}
}

// TestWatchComfyProgressOnce_UnreachableComfyUIReturnsPromptly proves a
// dial failure (nothing listening) also returns promptly rather than
// hanging -- the caller (runComfyProgressWatcher) relies on this to
// retry on its own backoff schedule instead of getting stuck.
func TestWatchComfyProgressOnce_UnreachableComfyUIReturnsPromptly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	srv.Close() // closed before use -- guarantees nothing is listening
	c := newTestController(newFakeUnits(), newFakeReady())
	c.comfyReadyURL = comfyReadyURLForWS(srv)
	done := make(chan struct{})
	go func() {
		c.watchComfyProgressOnce(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected watchComfyProgressOnce to return once the dial fails")
	}
}

// TestRunComfyProgressWatcher_ReconnectsAfterDrop proves the full
// reconnect loop: the first connection delivers one progress message
// then the server drops it, and once runComfyProgressWatcher redials
// (pollInterval set tiny here so the test doesn't wait on the real
// production backoff), a second connection delivers a second,
// different prompt_id's progress -- both must end up in
// generateProgressByJob, proving the watcher survives a drop instead of
// giving up after the first disconnect.
func TestRunComfyProgressWatcher_ReconnectsAfterDrop(t *testing.T) {
	var connNum int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connNum++
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if connNum == 1 {
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"progress","data":{"value":1,"max":10,"prompt_id":"job-1"}}`))
			_ = conn.Close(websocket.StatusNormalClosure, "")
			return
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"progress","data":{"value":2,"max":10,"prompt_id":"job-2"}}`))
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(srv.Close)

	c := newTestController(newFakeUnits(), newFakeReady())
	c.comfyReadyURL = comfyReadyURLForWS(srv)
	c.generateProgressByJob = make(map[string]generateProgress)
	c.pollInterval = time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.runComfyProgressWatcher(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		_, job1 := c.generateProgressByJob["job-1"]
		_, job2 := c.generateProgressByJob["job-2"]
		c.mu.Unlock()
		if job1 && job2 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("expected the watcher to reconnect and observe progress from both connections")
}

// TestRunComfyProgressWatcher_StopsOnContextCancellation proves the
// reconnect loop actually exits once its context is cancelled, rather
// than looping forever -- matters since this goroutine is otherwise
// never joined (see NewController's own doc comment on why it's
// fire-and-forget), so a real exit path still needs to exist and work
// for a clean process shutdown.
func TestRunComfyProgressWatcher_StopsOnContextCancellation(t *testing.T) {
	c := newTestController(newFakeUnits(), newFakeReady())
	c.comfyReadyURL = "not-a-url" // watchComfyProgressOnce returns immediately
	c.pollInterval = time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c.runComfyProgressWatcher(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected runComfyProgressWatcher to return once its context is cancelled")
	}
}
