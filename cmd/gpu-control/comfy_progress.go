package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/url"
	"strings"
	"time"

	"nhooyr.io/websocket"
)

// newComfyClientID mints a fresh id for this process's single shared
// ComfyUI client_id (see Controller.comfyClientID's own doc comment) --
// 16 random bytes, hex-encoded, is plenty of entropy to make a
// collision with some other process's id a non-concern; this id is
// never security-sensitive (it gates nothing -- X-Internal-Token
// already does that), only a demux key between this process and its own
// local ComfyUI, so crypto/rand is used here purely for its convenient,
// dependency-free randomness, not because a predictable id would be a
// security problem. rand.Read's own doc comment guarantees it never
// returns an error (it crashes the whole process irrecoverably instead,
// on the extremely rare "OS CSPRNG is broken" case) -- so unlike a
// typical fallible call, there's no error branch to handle or fall back
// from here.
func newComfyClientID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// comfyWebsocketURL derives ComfyUI's own GET /ws?clientId=... URL from
// comfyReadyURL (comfyOrigin's own input, already configured for the
// readiness poll) -- same host:port, just ws/wss in place of http/https
// and a different path+query. ComfyUI's HTTP and WS endpoints share one
// origin/port (verified against ComfyUI's own server.py), so no separate
// env var is needed for this, the same reasoning comfyOrigin's own doc
// comment already gives for /prompt, /history and /view.
func comfyWebsocketURL(comfyReadyURL, clientID string) (string, error) {
	origin, err := comfyOrigin(comfyReadyURL)
	if err != nil {
		return "", err
	}
	scheme := "ws"
	if strings.EqualFold(origin.Scheme, "https") {
		scheme = "wss"
	}
	ws := &url.URL{
		Scheme:   scheme,
		Host:     origin.Host,
		Path:     "/ws",
		RawQuery: url.Values{"clientId": {clientID}}.Encode(),
	}
	return ws.String(), nil
}

// comfyProgressMessage is the outer shape of every message ComfyUI sends
// over /ws (PromptServer.send_json/send_sync, confirmed against
// ComfyUI's own server.py) -- Data is left raw since this watcher only
// ever needs to decode it for Type=="progress"; every other message type
// (status/executing/executed/progress_state/execution_error/...) is
// simply ignored.
type comfyProgressMessage struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// comfyProgressData is Type=="progress"'s own Data payload (confirmed
// against ComfyUI's own main.py hijack_progress/comfy/utils.go
// ProgressBar.update_absolute) -- Value/Max are typed float64 since
// ComfyUI's own NodeProgressState types them float even though a
// diffusion step count is usually a plain int on the wire; PromptID is
// the correlation key against the same promptID strings
// knownGenerateJobs/generateProgressByJob are keyed by.
type comfyProgressData struct {
	Value    float64 `json:"value"`
	Max      float64 `json:"max"`
	PromptID string  `json:"prompt_id"`
}

// runComfyProgressWatcher owns cmd/gpu-control's one single, long-lived
// websocket connection to ComfyUI's own /ws endpoint for the controller's
// whole process lifetime (see comfyClientID's own doc comment for why
// one shared connection, not one per job, is enough) -- started once
// from NewController via `go c.runComfyProgressWatcher(...)`, never for a
// test-built Controller{} literal. It never blocks or errors any HTTP
// request path: every failure here (ComfyUI not reachable yet, a
// misconfigured comfyReadyURL, a dropped connection) just means
// generateProgressByJob stops gaining new entries until the next
// reconnect, which GenerateResult already tolerates gracefully (nil
// Progress, same as "nothing observed yet"). ctx is expected to be
// context.Background() in production -- this loop runs for as long as
// the process does, reconnecting with a fixed backoff (reusing
// effectivePollInterval, the same cadence GenerateResult's own callers
// already poll at) whenever the connection drops, which happens
// naturally every time ComfyUI's own process restarts on a chat<->vision
// mode switch.
func (c *Controller) runComfyProgressWatcher(ctx context.Context) {
	for ctx.Err() == nil {
		c.watchComfyProgressOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.effectivePollInterval()):
		}
	}
}

// watchComfyProgressOnce dials ComfyUI's /ws once and reads frames from
// it until the connection errors or closes (or ctx is cancelled), then
// returns -- the caller (runComfyProgressWatcher) is the one that sleeps
// and redials. Split out of that loop as its own function so each has a
// single, clearly-named responsibility (connect+read vs. reconnect
// loop/backoff), keeping both under SonarCloud's cognitive-complexity
// limit.
func (c *Controller) watchComfyProgressOnce(ctx context.Context) {
	wsURL, err := comfyWebsocketURL(c.comfyReadyURL, c.comfyClientID)
	if err != nil {
		log.Printf("gpu-control: comfy progress watcher: %v", err)
		return
	}
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		// Expected and routine whenever ComfyUI isn't running yet (e.g.
		// the controller is currently in ModeChat, or ComfyUI's own
		// process is still starting up after a mode switch) -- not worth
		// logging at every single backoff tick, so this stays silent;
		// a real misconfiguration (comfyReadyURL permanently wrong)
		// would instead show up as every poll-based health/status check
		// also failing, which already surfaces elsewhere.
		return
	}
	// websocket.StatusNormalClosure: this watcher is simply done with the
	// connection (reconnecting on its own schedule, or the process is
	// shutting down) -- never a protocol error worth reporting to
	// ComfyUI's own side.
	defer conn.Close(websocket.StatusNormalClosure, "")
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		c.handleComfyProgressFrame(data)
	}
}

// handleComfyProgressFrame decodes one /ws text frame and, if it's a
// "progress" message, writes its Value/Max into generateProgressByJob
// under c.mu, keyed by the message's own prompt_id -- every other
// message type, and any frame that fails to decode at all (ComfyUI
// sending something this file doesn't model, or a transient partial
// read), is silently ignored rather than logged: this is a best-effort
// cache feed, and a malformed/unrecognized frame here must never be
// treated as an error condition for anything polling GenerateResult.
func (c *Controller) handleComfyProgressFrame(frame []byte) {
	var msg comfyProgressMessage
	if err := json.Unmarshal(frame, &msg); err != nil || msg.Type != "progress" {
		return
	}
	var data comfyProgressData
	if err := json.Unmarshal(msg.Data, &data); err != nil || data.PromptID == "" {
		return
	}
	c.mu.Lock()
	if c.generateProgressByJob == nil {
		c.generateProgressByJob = make(map[string]generateProgress)
	}
	c.generateProgressByJob[data.PromptID] = generateProgress{Value: data.Value, Max: data.Max}
	c.mu.Unlock()
}
