package main

// All-models orchestration: by default (-all-models) every model-dependent
// check runs once for EACH configured chat model, not just whichever one
// happens to be active. The instance has ONE global active chat model that
// an admin picks via PUT /admin/api/chat-active-model (cmd/admin's
// ActiveChatModelService); on a GPU deployment that makes the GPU host stop
// the current vLLM backend and load the new one, so this is real,
// disruptive work -- the originally active model is therefore ALWAYS
// restored afterwards (deferred, so a failure or panic mid-run still
// restores it) and the restore is verified by polling.
//
// Which checks are model-dependent lives in main(): every check that sends
// a chat turn or makes the model call a tool (chat ping, web_search/
// web_fetch, datetime, files, sandbox, agents, mcp-agent, vision) runs per
// model; auth, admin CRUD, search, validation and account checks never
// reach the model and run once.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
)

// exitFunc ends the process after a signal-triggered restore; a variable so
// the test can observe it instead of dying.
var exitFunc = os.Exit

// skipModelDiscoveryFailed is discoverModels' shared failure message,
// whatever step along the way actually failed.
const skipModelDiscoveryFailed = "model discovery failed"

// tally is a pass/fail/skip count, summed across every group of checks.
type tally struct{ passed, failed, skipped int }

func (t *tally) add(o tally) {
	t.passed += o.passed
	t.failed += o.failed
	t.skipped += o.skipped
}

func (t tally) sum() int { return t.passed + t.failed + t.skipped }

func runTally(checks []check) tally {
	p, f, s := runChecks(checks)
	return tally{p, f, s}
}

// labelChecks returns checks with the model's label prefixed to each name
// ("[Qwen3.6 27B Heretic] mcp-web tool: web_fetch"), so the output groups
// per model. An empty label (a single run against the active model) leaves
// the names as they are.
func labelChecks(label string, checks []check) []check {
	if label == "" {
		return checks
	}
	out := make([]check, len(checks))
	for i, chk := range checks {
		out[i] = check{name: "[" + label + "] " + chk.name, run: chk.run}
	}
	return out
}

// modelTarget is one chat model the per-model checks run against.
type modelTarget struct {
	// ID is the chat-models row id PUT /admin/api/chat-active-model takes --
	// a real row id, including the one flagged IsDefault (see
	// domain.ChatModel.IsDefault); there is no more unlisted "" sentinel
	// target, since every model, default included, is now an ordinary row.
	ID string
	// Label is shown in every check name of this model's group.
	Label string
	// Upstream is the model id sent to the chat endpoint (and, on a GPU
	// deployment, the key of gpu-control's GPU_CONTROL_CHAT_MODELS).
	Upstream string
}

// modelPlan is what discoverModels decided to run.
type modelPlan struct {
	// Switching is false for a single run against the currently active model
	// (-all-models=false, or model switching is unavailable); Note says why.
	Switching bool
	Targets   []modelTarget
	// OriginalID is the active model id before the run (restored at the end).
	OriginalID string
	Note       string
}

// summary is the one log line printed before the per-model checks start.
func (p modelPlan) summary() string {
	if !p.Switching {
		return "all-models: single run against the currently active chat model (" + p.Note + ")"
	}
	labels := make([]string, len(p.Targets))
	original := p.OriginalID
	for i, t := range p.Targets {
		labels[i] = t.Label
		if t.ID == p.OriginalID {
			original = t.Label
		}
	}
	if original == "" {
		// A legacy "" active-model id (from before every model became its
		// own row -- see domain.ChatModel's own doc comment on the
		// chat_endpoint migration) never matches a real target's ID above,
		// but still always resolves to whichever row is flagged IsDefault.
		original = "whichever row is flagged Default"
	}
	return fmt.Sprintf("all-models: running the model-dependent checks against %d chat model(s): %s; the originally active model (%s) is restored at the end",
		len(p.Targets), strings.Join(labels, ", "), original)
}

// modelLabel names a chat-models row in the output: its admin name (or its
// upstream id when the name is blank), with " (default)" appended for the
// one row flagged IsDefault -- same labeling convention as the admin UI's
// own chatModelLabel (admin_chat_settings.js).
func modelLabel(m adminChatModel) string {
	label := m.Name
	if label == "" {
		label = m.Model
	}
	if m.IsDefault {
		label += " (default)"
	}
	return label
}

// discoverModels decides which chat models to run against. With all=false
// it makes no request at all. Otherwise (as admin): GET /vision/api/mode
// (404 = GPU mode is not enabled, so there is no model switching), GET
// /admin/api/chat-active-model (404/503 = unavailable or chat is not
// configured) and GET /admin/api/chat-models. Targets are every ENABLED
// row, in position order -- there is no more separate built-in "Default"
// entry to special-case or dedupe against: the one row flagged IsDefault is
// an ordinary row like any other (see domain.ChatModel.IsDefault), and
// chat-models' own uniqueness rule already guarantees no two rows share an
// upstream model id, so there is nothing left to skip. "Unavailable" is a
// plain single-run plan and no error; only an unexpected response is an
// error, and its plan is still the single-run fallback so the run can
// continue.
func (c *client) discoverModels(all bool) (modelPlan, error) {
	if !all {
		return modelPlan{Note: "-all-models=false"}, nil
	}
	single := func(note string) modelPlan { return modelPlan{Note: note} }

	status, body, err := c.getJSONRaw(pathVisionMode)
	if err != nil {
		return single(skipModelDiscoveryFailed), fmt.Errorf("GET %s: %w", pathVisionMode, err)
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return single("GPU mode is not enabled, so chat models cannot be switched"), nil
	default:
		return single(skipModelDiscoveryFailed), fmt.Errorf("GET %s: unexpected status %d: %s", pathVisionMode, status, truncate(body, 200))
	}

	st, code, body, err := c.readActiveModel()
	if err != nil {
		return single(skipModelDiscoveryFailed), err
	}
	switch code {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusServiceUnavailable:
		return single("chat model switching is not available (" + http.StatusText(code) + " from " + pathAdminActiveModel + ")"), nil
	default:
		return single(skipModelDiscoveryFailed), fmt.Errorf("GET %s: unexpected status %d: %s", pathAdminActiveModel, code, truncate(body, 200))
	}
	if st.InProgress {
		// A switch someone else started: let it settle, so OriginalID is
		// what is really active. Its outcome (last_error) is not ours to judge.
		if st, err = c.waitNotInProgress(); err != nil {
			return single(skipModelDiscoveryFailed), err
		}
	}

	var rows []adminChatModel
	if _, err := c.getJSON(pathAdminChatModels, &rows); err != nil {
		return single(skipModelDiscoveryFailed), err
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Position < rows[j].Position })

	var targets []modelTarget
	for _, m := range rows {
		if !m.Enabled {
			continue
		}
		targets = append(targets, modelTarget{ID: m.ID, Label: modelLabel(m), Upstream: m.Model})
	}
	if len(targets) == 0 {
		return single("no chat models are configured"), nil
	}
	return modelPlan{Switching: true, Targets: targets, OriginalID: st.ActiveModelID}, nil
}

// readActiveModel is getActiveModel that also returns the status code (and
// raw body) instead of treating any status as a decodable success.
func (c *client) readActiveModel() (st activeModelStatus, code int, body []byte, err error) {
	code, body, err = c.getJSONRaw(pathAdminActiveModel)
	if err != nil {
		return st, code, body, err
	}
	if code == http.StatusOK {
		if err := json.Unmarshal(body, &st); err != nil {
			return st, code, body, err
		}
	}
	return st, code, body, nil
}

// runForModels runs perModel once per target of plan, passing the label its
// checks are prefixed with. For each target it first activates the model
// (as admin, via adminLogin) and fails just that model -- one failed check,
// perModel skipped -- when the switch does not complete, then moves on to the
// next. Whatever happens (a failed switch, a panic in perModel), the
// originally active model is restored and verified before returning. A plan
// that does not switch runs perModel("") once, against the active model.
func (c *client) runForModels(plan modelPlan, adminLogin func() error, perModel func(label string) tally) (total tally) {
	if !plan.Switching {
		return perModel("")
	}
	// A Ctrl-C/SIGTERM mid-run would otherwise skip the deferred restore and
	// leave the shared instance on a test model, so a signal restores the
	// original model first and only then exits. Registered first, so these
	// defers run last: signals stay swallowed (the channel just buffers)
	// while the normal restore below runs.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	done := make(chan struct{})
	go func() {
		select {
		case sig := <-sigs:
			fmt.Printf("\n%v received: restoring the originally active chat model before exiting\n", sig)
			t := c.restoreActiveModel(plan.OriginalID, adminLogin)
			code := 130
			if t.failed > 0 {
				code = 1
			}
			exitFunc(code)
		case <-done:
		}
	}()
	defer func() { total.add(c.restoreActiveModel(plan.OriginalID, adminLogin)) }()
	defer close(done)

	for _, target := range plan.Targets {
		target := target
		switched := runTally(labelChecks(target.Label, []check{
			{"activate chat model", func() error { return c.activateModel(target, adminLogin) }},
		}))
		total.add(switched)
		if switched.failed > 0 {
			continue
		}
		// Every target is a real row now, the IsDefault one included (see
		// modelTarget's own doc comment), so this guard check runs
		// unconditionally -- there is no more "" sentinel target to skip it for.
		total.add(runTally(labelChecks(target.Label, []check{
			{"admin: active allow-list row cannot be deleted/disabled (409)", c.checkActiveRowGuarded(target.ID)},
		})))
		total.add(perModel(target.Label))
	}
	return total
}

// activateModel makes target the active chat model (PUT, then poll until
// the reload is done) and verifies the recorded state, what the GPU host
// serves, and that a chat turn is answered again.
func (c *client) activateModel(target modelTarget, adminLogin func() error) error {
	if err := adminLogin(); err != nil {
		return fmt.Errorf("admin login: %w", err)
	}
	// A switch an earlier (timed-out) activation left running would make
	// this PUT a 409; let it settle first. Its outcome is not judged here.
	_, _ = c.waitNotInProgress()
	if err := c.activateAndWait(target.ID); err != nil {
		return fmt.Errorf("activating %q: %w", target.Label, err)
	}
	st, err := c.getActiveModel()
	if err != nil {
		return err
	}
	// last_error is judged by activateAndWait for a reload this call started;
	// a no-op PUT (already active) can still show a stale one from earlier.
	if st.InProgress || st.ActiveModelID != target.ID {
		return fmt.Errorf("expected active_model_id %q, idle, after the switch, got %+v", target.ID, st)
	}
	if st.ServingModel != "" && st.ServingModel != target.Upstream {
		return fmt.Errorf("expected the GPU host to serve %q, it serves %q", target.Upstream, st.ServingModel)
	}
	if err := c.chatTurnUntilServed(); err != nil {
		return fmt.Errorf("chat after activating %q: %w", target.Label, err)
	}
	return nil
}

// restoreActiveModel puts the originally active model back and verifies it:
// PUT, wait out a reload, poll until the status reports that id idle, then
// require a chat turn to be answered. Reported as one check; a failure is a
// failed run (the instance would otherwise be left on a test model).
func (c *client) restoreActiveModel(originalID string, adminLogin func() error) tally {
	return runTally([]check{{"restore the originally active chat model", func() error {
		if err := adminLogin(); err != nil {
			return fmt.Errorf("admin login: %w", err)
		}
		// An activation that timed out may still be reloading, and the PUT
		// below would then be a 409 and strand the instance on that model.
		_, _ = c.waitNotInProgress()
		if err := c.activateAndWait(originalID); err != nil {
			return fmt.Errorf("restoring active model %q: %w", originalID, err)
		}
		st, err := c.getActiveModel()
		if err != nil {
			return err
		}
		if st.InProgress || st.ActiveModelID != originalID {
			return fmt.Errorf("restore not complete: expected active_model_id %q idle, got %+v", originalID, st)
		}
		if err := c.chatTurnUntilServed(); err != nil {
			return fmt.Errorf("chat after restoring the original model: %w", err)
		}
		return nil
	}}})
}
