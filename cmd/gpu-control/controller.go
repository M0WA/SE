package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Mode is one of the two GPU workloads this control service switches
// between. ModeUnknown is the honest starting value before the first
// DetectInitialMode probe (or after a restart mid-switch, which this
// process never persists across).
type Mode string

const (
	ModeChat    Mode = "chat"
	ModeVision  Mode = "vision"
	ModeUnknown Mode = "unknown"
)

// Status is the wire shape GET/POST /gpu/api/mode both return. Target/
// Since/ExpiresAt are only meaningful while InProgress.
type Status struct {
	Mode       Mode      `json:"mode"`
	Target     Mode      `json:"target,omitempty"`
	InProgress bool      `json:"in_progress"`
	Since      time.Time `json:"since,omitempty"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	// ChatModel is the selected (or, during a model switch, the target)
	// chat model id. Omitted when no chat model registry is configured.
	ChatModel string `json:"chat_model,omitempty"`
}

// ChatModelEntry maps a served chat model id (the vLLM served name, equal to
// the admin "Model" field) to the systemd unit that runs it. Only the operator's env config ever defines these;
// a request merely selects an id.
type ChatModelEntry struct {
	ID   string
	Unit string
}

// ErrUnknownChatModel is returned by SwitchChatModel for an id that is
// not in the registry.
var ErrUnknownChatModel = errors.New("unknown chat model")

// ErrChatModelNotConfigured is returned by SwitchChatModel when no
// registry is configured.
var ErrChatModelNotConfigured = errors.New("chat model switching not configured")

// unitRunner starts/stops/queries a fixed set of systemd units -- an
// interface so tests never shell out to a real systemctl. realUnitRunner
// is the only production implementation. Unit names are always compile-
// time constants passed in by the caller, never taken from an HTTP
// request -- see this package's own doc comment on why.
type unitRunner interface {
	Start(ctx context.Context, unit string) error
	Stop(ctx context.Context, unit string) error
	IsActive(ctx context.Context, unit string) bool
	// State returns systemctl's own is-active state word ("active",
	// "activating", "deactivating", "inactive", "failed", ...), or ""
	// when it cannot be determined (systemctl itself did not run).
	State(ctx context.Context, unit string) string
}

// realUnitRunner shells out to systemctl with a fixed argv, never a
// shell -- the only thing an HTTP request can ever select is which of
// two hardcoded transitions to run, never a unit name or arbitrary
// command.
type realUnitRunner struct {
	pathOnce sync.Once
	path     string
	pathErr  error
}

// systemctlPath resolves "systemctl"'s absolute path once (via
// exec.LookPath) and caches it, mirroring internal/adapters/dockersandbox's
// own dockerPath() pattern -- a fixed, resolved path rather than a bare
// command name repeated at every call site (a bare name is technically
// PATH-order-dependent; go:S4036 flags exactly this). Falls back to the
// literal "systemctl" if LookPath itself fails, so a misconfigured PATH
// still surfaces as the same "executable file not found" error a bare
// exec.Command("systemctl", ...) would already give, not a new failure
// mode.
func (r *realUnitRunner) systemctlPath() string {
	r.pathOnce.Do(func() {
		r.path, r.pathErr = exec.LookPath("systemctl")
	})
	if r.pathErr != nil {
		return "systemctl"
	}
	return r.path
}

func (r *realUnitRunner) Start(ctx context.Context, unit string) error {
	return exec.CommandContext(ctx, r.systemctlPath(), "start", "--", unit).Run()
}

func (r *realUnitRunner) Stop(ctx context.Context, unit string) error {
	return exec.CommandContext(ctx, r.systemctlPath(), "stop", "--", unit).Run()
}

// IsActive swallows a systemctl invocation error into false ("not
// confirmed active") rather than propagating it -- used only for the
// best-effort startup mode probe, where "can't tell" and "not active"
// should behave the same (fall back to ModeUnknown).
func (r *realUnitRunner) IsActive(ctx context.Context, unit string) bool {
	return exec.CommandContext(ctx, r.systemctlPath(), "is-active", "--quiet", "--", unit).Run() == nil
}

// State returns the word `systemctl is-active` prints. is-active exits
// non-zero for every state but "active" (including "activating"), so the
// exit code is deliberately ignored and only stdout is read -- a state
// word is only trusted when systemctl actually ran and printed one.
func (r *realUnitRunner) State(ctx context.Context, unit string) string {
	out, err := exec.CommandContext(ctx, r.systemctlPath(), "is-active", "--", unit).Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return ""
		}
	}
	return strings.TrimSpace(string(out))
}

// unitDead reports whether a systemd is-active state word means the unit
// is not going to become ready on its own. Only "failed" and "inactive"
// count: "activating" and "active" are alive, and so is "deactivating"
// (a Restart=on-failure unit passes through it while its children exit
// and then re-enters "activating (auto-restart)"). "" (unknown) is
// deliberately treated as alive so a systemctl hiccup never aborts a
// healthy slow load.
func unitDead(state string) bool {
	return state == "failed" || state == "inactive"
}

// readinessChecker reports whether a service's own HTTP endpoint is
// responding yet -- an interface so tests never make a real HTTP call.
// readinessChecker's bearerToken is sent as an Authorization: Bearer
// header when non-empty -- vLLM's own /v1/models requires its own
// --api-key regardless of this service's separate GPU_CONTROL_TOKEN, so
// polling it unauthenticated gets a permanent 401, never a 2xx (a real
// incident: the switch-to-chat readiness wait ran out its full timeout
// this way even though the chat model was actually healthy and serving
// requests within seconds). ComfyUI's own readiness endpoint needs no
// token, so callers pass "" for that one.
type readinessChecker interface {
	Ready(ctx context.Context, url, bearerToken string) bool
}

// httpReadinessChecker is the only production implementation: a bare
// GET (plus an optional bearer token), any 2xx counts as ready.
type httpReadinessChecker struct {
	client *http.Client
}

func (h httpReadinessChecker) Ready(ctx context.Context, url, bearerToken string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// ControllerConfig is NewController's fixed wiring -- every field is a
// compile-time constant or admin/env-configured value, never anything an
// HTTP request supplies.
type ControllerConfig struct {
	// ChatUnit is the single chat unit used when ChatModels is empty
	// (switching not configured).
	ChatUnit string
	// ChatModels is the registry; the first entry is the fallback
	// selection. State persists the selection; may be nil.
	ChatModels    []ChatModelEntry
	State         stateStore
	ComfyUnit     string
	ComfyReadyURL string
	VLLMReadyURL  string
	VLLMAPIKey    string
	SwitchTimeout time.Duration
	PollInterval  time.Duration
}

// Controller owns the single, global GPU mode state machine. One process
// per GPU host, so a single in-memory mutex-guarded struct is enough --
// nothing here is persisted to disk; a restart starts at ModeUnknown
// until DetectInitialMode resolves it.
type Controller struct {
	mu sync.Mutex

	mode       Mode
	target     Mode
	inProgress bool
	since      time.Time
	detail     string

	// targetModel is non-empty only while a chat model switch (as opposed
	// to a chat<->vision mode switch) is in flight. selectedModel is the
	// chat model whose unit is (or will be, after a vision->chat switch)
	// running. Both guarded by mu.
	targetModel   string
	selectedModel string

	// knownGenerateJobs is every promptID Generate has successfully
	// submitted to the CURRENT ComfyUI process -- reset (see runSwitch)
	// each time a switch into ModeVision completes, since that starts a
	// fresh ComfyUI process with its own, empty /history. GenerateResult
	// uses this to tell "genuinely still queued, just not in /history
	// yet" apart from "this job belongs to a ComfyUI process that has
	// since restarted and will never resolve" -- see generate.go's own
	// doc comment on GenerateResult for the tradeoff this doesn't cover
	// (this package's own process restarting independently of ComfyUI).
	knownGenerateJobs map[string]struct{}

	// comfyClientID is a fixed, random id generated once in NewController
	// and reused for every /prompt submission this process ever makes
	// (see Generate) and for the one persistent GET /ws?clientId=...
	// connection runComfyProgressWatcher holds open to ComfyUI (see
	// comfy_progress.go) -- never security-sensitive, only a demux key
	// between this process and its own local ComfyUI, so ComfyUI routes
	// every one of this process's own jobs' "progress" messages to that
	// one socket, keyed apart from each other by each message's own
	// prompt_id field.
	comfyClientID string
	// generateProgressByJob is cmd/gpu-control's own in-memory cache of
	// the latest observed ComfyUI sampling-step progress per promptID,
	// guarded by mu (the same lock knownGenerateJobs already uses, not a
	// second one -- see comfy_progress.go's own doc comment for the
	// concurrency/cleanup argument). Reset wholesale alongside
	// knownGenerateJobs on every successful switch into ModeVision (see
	// runSwitch), and per-entry once GenerateResult observes a job reach
	// a terminal status -- both bound its growth the same way
	// knownGenerateJobs' own growth is already bounded.
	generateProgressByJob map[string]generateProgress

	units unitRunner
	ready readinessChecker
	now   func() time.Time

	// genHTTP is Generate/GenerateResult's own HTTP client for calling
	// ComfyUI's /prompt and /history endpoints directly (distinct from
	// ready, which only ever does a bare GET) -- nil outside a test uses
	// generateHTTPClient's own default.
	genHTTP *http.Client

	// chatUnit is the legacy single chat unit, used only while
	// chatModels is empty.
	chatUnit      string
	chatModels    []ChatModelEntry
	state         stateStore
	comfyUnit     string
	comfyReadyURL string
	vllmReadyURL  string
	vllmAPIKey    string
	switchTimeout time.Duration
	pollInterval  time.Duration
	// deadGrace is how long after a start waitReady ignores a dead unit
	// state (0 = defaultDeadGrace, negative = no grace).
	deadGrace time.Duration
}

// NewController wires a Controller against real systemctl calls and real
// HTTP readiness checks -- the only production constructor. Tests build
// a Controller literal directly so they can inject fakes.
func NewController(cfg ControllerConfig) *Controller {
	c := &Controller{
		mode:                  ModeUnknown,
		units:                 &realUnitRunner{},
		ready:                 httpReadinessChecker{client: &http.Client{Timeout: 5 * time.Second}},
		now:                   time.Now,
		chatUnit:              cfg.ChatUnit,
		chatModels:            cfg.ChatModels,
		state:                 cfg.State,
		comfyUnit:             cfg.ComfyUnit,
		comfyReadyURL:         cfg.ComfyReadyURL,
		vllmReadyURL:          cfg.VLLMReadyURL,
		vllmAPIKey:            cfg.VLLMAPIKey,
		switchTimeout:         cfg.SwitchTimeout,
		pollInterval:          cfg.PollInterval,
		comfyClientID:         newComfyClientID(),
		generateProgressByJob: make(map[string]generateProgress),
	}
	c.loadSelection()
	// runComfyProgressWatcher is only ever started here, for a real,
	// NewController-built Controller -- never for a test-built Controller{}
	// literal (this file's own stated test convention), so a unit test
	// constructing one directly never accidentally opens a real network
	// connection. It's a genuine fire-and-forget background goroutine
	// (this codebase's own documented pattern): it must outlive any
	// individual request, reconnecting for as long as the process runs,
	// so it's handed context.Background() rather than any
	// request-scoped context.
	go c.runComfyProgressWatcher(context.Background())
	return c
}

// loadSelection sets selectedModel from the persisted state, falling
// back to the registry's first entry on any problem (never fatal).
func (c *Controller) loadSelection() {
	if len(c.chatModels) == 0 {
		return
	}
	c.selectedModel = c.chatModels[0].ID
	if c.state == nil {
		return
	}
	id, err := c.state.Load()
	switch {
	case err != nil:
		log.Printf("gpu-control: loading chat model state, using default %q: %v", c.selectedModel, err)
	case id == "":
	case c.hasModel(id):
		c.selectedModel = id
	default:
		log.Printf("gpu-control: persisted chat model %q not in registry, using default %q", id, c.selectedModel)
	}
}

func (c *Controller) hasModel(id string) bool {
	for _, m := range c.chatModels {
		if m.ID == id {
			return true
		}
	}
	return false
}

// chatUnitFor returns the unit for a registry id (the legacy single
// chat unit when the registry is empty or the id is unknown).
func (c *Controller) chatUnitFor(id string) string {
	for _, m := range c.chatModels {
		if m.ID == id {
			return m.Unit
		}
	}
	return c.chatUnit
}

// chatEntries is every chat unit this controller may have running: the
// registry, or the single legacy unit when no registry is configured.
func (c *Controller) chatEntries() []ChatModelEntry {
	if len(c.chatModels) > 0 {
		return c.chatModels
	}
	return []ChatModelEntry{{Unit: c.chatUnit}}
}

// DetectInitialMode probes which units are actually active and sets the
// starting mode (and selected chat model) accordingly -- called once at
// startup so a gpu-control restart doesn't report "unknown" when a chat
// unit is already the running, healthy default (the common case). Falls
// back to ModeUnknown if nothing, or chat and ComfyUI together (an
// inconsistent state), is confirmed active. If several chat units are
// active, all but the persisted/default one are stopped.
func (c *Controller) DetectInitialMode(ctx context.Context) {
	var active []ChatModelEntry
	for _, e := range c.chatEntries() {
		if c.units.IsActive(ctx, e.Unit) {
			active = append(active, e)
		}
	}
	comfyActive := c.units.IsActive(ctx, c.comfyUnit)

	if len(active) > 1 && !comfyActive {
		active = c.stopExtraChatUnits(ctx, active)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case len(active) == 1 && !comfyActive:
		c.mode = ModeChat
		if active[0].ID != "" {
			c.selectedModel = active[0].ID
		}
	case len(active) == 0 && comfyActive:
		c.mode = ModeVision
	default:
		c.mode = ModeUnknown
	}
}

// stopExtraChatUnits stops every active chat unit except the
// persisted/default one (or the first active if that one isn't active)
// and returns what is still running, so only one backend survives.
func (c *Controller) stopExtraChatUnits(ctx context.Context, active []ChatModelEntry) []ChatModelEntry {
	c.mu.Lock()
	keep := active[0]
	for _, e := range active {
		if e.ID == c.selectedModel {
			keep = e
		}
	}
	c.mu.Unlock()
	log.Printf("gpu-control: %d chat units active at startup, keeping only %s", len(active), keep.Unit)
	remaining := []ChatModelEntry{keep}
	for _, e := range active {
		if e == keep {
			continue
		}
		if err := c.units.Stop(ctx, e.Unit); err != nil {
			log.Printf("gpu-control: stopping extra chat unit %s: %v", e.Unit, err)
			remaining = append(remaining, e)
		}
	}
	return remaining
}

// Status returns the current mode/switch state.
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusLocked()
}

func (c *Controller) statusLocked() Status {
	st := Status{Mode: c.mode, InProgress: c.inProgress, Detail: c.detail, ChatModel: c.selectedModel}
	if c.inProgress {
		if c.targetModel != "" {
			st.ChatModel = c.targetModel
		}
		st.Target = c.target
		st.Since = c.since
		st.ExpiresAt = c.since.Add(c.effectiveTimeout())
	}
	return st
}

// Switch begins moving to target in the background and returns
// immediately: 200 if already there and idle, 202 if a switch was just
// started (or one to the same target was already running), 409 if a
// switch to a *different* target is already in flight. The actual work
// runs on a detached context.Background() goroutine -- this repo's
// fire-and-forget convention -- so an HTTP client disconnecting never
// leaves the GPU half-switched.
func (c *Controller) Switch(target Mode) (Status, int, error) {
	c.mu.Lock()
	if c.mode == target && !c.inProgress {
		st := c.statusLocked()
		c.mu.Unlock()
		return st, http.StatusOK, nil
	}
	if c.inProgress {
		st := c.statusLocked()
		if c.target != target || c.targetModel != "" {
			c.mu.Unlock()
			return st, http.StatusConflict, fmt.Errorf("a switch to %s is already in progress", c.busyWhat())
		}
		c.mu.Unlock()
		return st, http.StatusAccepted, nil
	}
	c.inProgress = true
	c.target = target
	c.since = c.now()
	c.detail = "starting switch"
	st := c.statusLocked()
	c.mu.Unlock()

	go c.runSwitch(target)

	return st, http.StatusAccepted, nil
}

// busyWhat describes the in-flight switch for a 409 message. Caller
// holds c.mu.
func (c *Controller) busyWhat() string {
	if c.targetModel != "" {
		return "chat model " + c.targetModel
	}
	return string(c.target)
}

func (c *Controller) setDetail(d string) {
	c.mu.Lock()
	c.detail = d
	c.mu.Unlock()
}

func (c *Controller) effectiveTimeout() time.Duration {
	if c.switchTimeout > 0 {
		return c.switchTimeout
	}
	return defaultSwitchTimeout
}

func (c *Controller) runSwitch(target Mode) {
	ctx, cancel := context.WithTimeout(context.Background(), c.effectiveTimeout())
	defer cancel()

	var err error
	switch target {
	case ModeVision:
		err = c.switchToVision(ctx)
	case ModeChat:
		err = c.switchToChat(ctx)
	default:
		err = fmt.Errorf("unknown target mode %q", target)
	}

	c.mu.Lock()
	c.inProgress = false
	if err != nil {
		c.detail = "switch failed: " + err.Error()
		c.mode = ModeUnknown
	} else {
		c.mode = target
		c.detail = ""
		if target == ModeVision {
			c.knownGenerateJobs = make(map[string]struct{})
			c.generateProgressByJob = make(map[string]generateProgress)
		}
	}
	c.mu.Unlock()
}

// switchToVision stops the chat model (freeing most of the GPU's VRAM --
// vllm-embed.service is deliberately never touched here, so search/
// indexing keeps working the whole time) then starts ComfyUI and waits
// for it to answer.
func (c *Controller) switchToVision(ctx context.Context) error {
	c.setDetail("stopping chat model")
	// Stop every registry unit, not just the selected one, so nothing
	// chat-side can be left holding VRAM.
	for _, e := range c.chatEntries() {
		if err := c.units.Stop(ctx, e.Unit); err != nil {
			return fmt.Errorf("stopping %s: %w", e.Unit, err)
		}
	}
	c.setDetail("starting ComfyUI")
	if err := c.units.Start(ctx, c.comfyUnit); err != nil {
		return fmt.Errorf("starting %s: %w", c.comfyUnit, err)
	}
	c.setDetail("waiting for ComfyUI to become ready")
	if err := c.waitReady(ctx, c.comfyReadyURL, "", c.comfyUnit); err != nil {
		return fmt.Errorf("ComfyUI did not become ready: %w", err)
	}
	return nil
}

// switchToChat is switchToVision's mirror image -- always ends with the
// chat model, never ComfyUI, left running (comfyui.service itself stays
// systemd-disabled throughout, so a host reboot can never race it against
// vllm-chat.service on its own).
func (c *Controller) switchToChat(ctx context.Context) error {
	c.setDetail("stopping ComfyUI")
	if err := c.units.Stop(ctx, c.comfyUnit); err != nil {
		return fmt.Errorf("stopping %s: %w", c.comfyUnit, err)
	}
	c.mu.Lock()
	unit := c.chatUnitFor(c.selectedModel)
	c.mu.Unlock()
	// Never trust that no other chat backend is left running (a failed
	// rollback, a failed stop at startup): only one may hold the port/VRAM.
	if err := c.stopChatExcept(ctx, unit); err != nil {
		return err
	}
	c.setDetail("starting chat model")
	if err := c.units.Start(ctx, unit); err != nil {
		return fmt.Errorf("starting %s: %w", unit, err)
	}
	c.setDetail("waiting for the chat model to become ready")
	if err := c.waitReady(ctx, c.vllmReadyURL, c.vllmAPIKey, unit); err != nil {
		return fmt.Errorf("chat model did not become ready: %w", err)
	}
	return nil
}

// stopChatExcept stops every chat unit in the registry other than keep,
// so at most one chat backend can be running once keep starts.
func (c *Controller) stopChatExcept(ctx context.Context, keep string) error {
	for _, e := range c.chatEntries() {
		if e.Unit == keep {
			continue
		}
		if err := c.units.Stop(ctx, e.Unit); err != nil {
			return fmt.Errorf("stopping %s: %w", e.Unit, err)
		}
	}
	return nil
}

func (c *Controller) effectivePollInterval() time.Duration {
	if c.pollInterval > 0 {
		return c.pollInterval
	}
	return defaultPollInterval
}

func (c *Controller) effectiveDeadGrace() time.Duration {
	switch {
	case c.deadGrace < 0:
		return 0
	case c.deadGrace == 0:
		return defaultDeadGrace
	}
	return c.deadGrace
}

// waitReady polls url (with an optional bearer token) until it answers
// 2xx or ctx is done (the caller's own switch-timeout deadline). When
// unit is non-empty it also fails fast: once the grace period since the
// call has passed, deadPolls consecutive polls that find the unit
// failed/inactive (a crashed vLLM) return an error instead
// of waiting out the full timeout. The error is nil when ready.
func (c *Controller) waitReady(ctx context.Context, url, bearerToken, unit string) error {
	if c.ready.Ready(ctx, url, bearerToken) {
		return nil
	}
	start := time.Now()
	grace := c.effectiveDeadGrace()
	dead := 0
	ticker := time.NewTicker(c.effectivePollInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("not ready within %s", c.effectiveTimeout())
		case <-ticker.C:
			if c.ready.Ready(ctx, url, bearerToken) {
				return nil
			}
			if unit == "" || time.Since(start) < grace {
				continue
			}
			state := c.units.State(ctx, unit)
			if !unitDead(state) {
				dead = 0
				continue
			}
			dead++
			if dead >= deadPolls {
				return fmt.Errorf("%s is %s (exited before becoming ready)", unit, state)
			}
		}
	}
}

// SwitchChatModel begins reloading the chat backend to model id in the
// background. From ModeUnknown (nothing trustworthy running) it always
// starts a full chat mode switch to id, even when id is already selected.
// Codes: 400 unknown id, 404 no registry, 409 any other
// switch in flight, 200 nothing to do (already selected) or selection
// recorded while in vision mode (the unit starts on the next
// vision->chat switch), 202 switch started. Only one chat unit ever
// runs: the old one is stopped before the new one starts.
func (c *Controller) SwitchChatModel(id string) (Status, int, error) {
	c.mu.Lock()
	if len(c.chatModels) == 0 {
		st := c.statusLocked()
		c.mu.Unlock()
		return st, http.StatusNotFound, ErrChatModelNotConfigured
	}
	if !c.hasModel(id) {
		st := c.statusLocked()
		c.mu.Unlock()
		return st, http.StatusBadRequest, fmt.Errorf("%w %q", ErrUnknownChatModel, id)
	}
	if c.inProgress {
		st := c.statusLocked()
		err := fmt.Errorf("a switch to %s is already in progress", c.busyWhat())
		c.mu.Unlock()
		return st, http.StatusConflict, err
	}
	if c.mode == ModeVision {
		c.selectedModel = id
		c.detail = ""
		c.mu.Unlock()
		saveErr := c.persist(id)
		st := c.Status()
		if saveErr != nil {
			st.Detail = saveErr.Error()
		}
		return st, http.StatusOK, nil
	}
	if c.mode == ModeUnknown {
		// Dead end otherwise (failed rollback, restart mid-switch): select
		// id and run a full chat mode switch, which stops every other
		// chat unit and ComfyUI before starting id's unit.
		c.selectedModel = id
		c.inProgress = true
		c.target = ModeChat
		c.targetModel = ""
		c.since = c.now()
		c.detail = "recovering chat backend as " + id
		st := c.statusLocked()
		c.mu.Unlock()
		if saveErr := c.persist(id); saveErr != nil {
			c.setDetail(saveErr.Error())
		}
		go c.runSwitch(ModeChat)
		return st, http.StatusAccepted, nil
	}
	if id == c.selectedModel {
		st := c.statusLocked()
		c.mu.Unlock()
		return st, http.StatusOK, nil
	}
	old := c.selectedModel
	c.inProgress = true
	c.target = ModeChat
	c.targetModel = id
	c.since = c.now()
	c.detail = "switching chat model to " + id
	st := c.statusLocked()
	c.mu.Unlock()

	go c.runChatModelSwitch(old, id)

	return st, http.StatusAccepted, nil
}

// persist saves the selected id; failures are returned, never fatal.
func (c *Controller) persist(id string) error {
	if c.state == nil {
		return nil
	}
	if err := c.state.Save(id); err != nil {
		log.Printf("gpu-control: persisting chat model %q: %v", id, err)
		return fmt.Errorf("saving chat model state: %w", err)
	}
	return nil
}

// runChatModelSwitch stops the old unit (waiting for the stop, so its
// VRAM is free), starts the new one and waits for readiness. On any
// failure it rolls back to the old model.
func (c *Controller) runChatModelSwitch(oldID, newID string) {
	oldUnit, newUnit := c.chatUnitFor(oldID), c.chatUnitFor(newID)
	ctx, cancel := context.WithTimeout(context.Background(), c.effectiveTimeout())
	err := c.doChatModelSwitch(ctx, oldUnit, newUnit, newID)
	cancel()

	if err == nil {
		// Persist before clearing in_progress so a poller that sees the
		// switch finish also sees its final detail.
		detail := ""
		if saveErr := c.persist(newID); saveErr != nil {
			detail = saveErr.Error()
		}
		c.mu.Lock()
		c.selectedModel = newID
		c.mode = ModeChat
		c.inProgress = false
		c.targetModel = ""
		c.detail = detail
		c.mu.Unlock()
		return
	}

	rbCtx, rbCancel := context.WithTimeout(context.Background(), c.effectiveTimeout())
	defer rbCancel()
	rbErr := c.rollbackChatModel(rbCtx, oldUnit, newUnit)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.inProgress = false
	c.targetModel = ""
	if rbErr == nil {
		c.mode = ModeChat
		c.detail = fmt.Sprintf("switch to %s failed: %v; restored %s", newID, err, oldID)
		return
	}
	c.mode = ModeUnknown
	c.detail = fmt.Sprintf("switch to %s failed: %v; rollback to %s failed: %v", newID, err, oldID, rbErr)
}

func (c *Controller) doChatModelSwitch(ctx context.Context, oldUnit, newUnit, newID string) error {
	c.setDetail("stopping previous chat model")
	if err := c.units.Stop(ctx, oldUnit); err != nil {
		return fmt.Errorf("stopping %s: %w", oldUnit, err)
	}
	c.setDetail("starting " + newID)
	if err := c.units.Start(ctx, newUnit); err != nil {
		return fmt.Errorf("starting %s: %w", newUnit, err)
	}
	c.setDetail("waiting for " + newID + " to become ready")
	if err := c.waitReady(ctx, c.vllmReadyURL, c.vllmAPIKey, newUnit); err != nil {
		return fmt.Errorf("%s did not become ready: %w", newID, err)
	}
	return nil
}

func (c *Controller) rollbackChatModel(ctx context.Context, oldUnit, newUnit string) error {
	c.setDetail("rolling back to previous chat model")
	if err := c.units.Stop(ctx, newUnit); err != nil {
		return fmt.Errorf("stopping %s: %w", newUnit, err)
	}
	if err := c.units.Start(ctx, oldUnit); err != nil {
		return fmt.Errorf("starting %s: %w", oldUnit, err)
	}
	if err := c.waitReady(ctx, c.vllmReadyURL, c.vllmAPIKey, oldUnit); err != nil {
		return fmt.Errorf("%s did not become ready: %w", oldUnit, err)
	}
	return nil
}
