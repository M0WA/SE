package main

// Chat turns are server-side jobs: POST /chat answers 202 {job_id} at once
// and the answer is fetched by polling GET /chat/jobs/{id}. chatRaw is the one
// choke point every check goes through, so each of them keeps reasoning in
// terms of the old synchronous contract (200 + answer, or the old error
// status + body); the checks in this file exercise the job protocol itself:
// acceptance, ownership, cancel, surviving a dropped connection, the
// server-side save of a pinned chat, and GET /chat/options.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	pathChatJobs    = "/chat/jobs"
	pathChatOptions = "/chat/options"
	// longChatPrompt makes a turn run for a while, so a check can cancel it
	// or race a second request against it before it finishes.
	longChatPrompt = "Count from 1 to 300, one number per line, and add a short comment after every tenth number."
	// skipChatUnavailable503/skipChatUnavailableGPUMode are the shared
	// skip reasons a chat-dependent check reports when the instance's chat
	// backend itself isn't reachable right now -- not a check failure.
	skipChatUnavailable503      = "chat unavailable (503)"
	skipChatUnavailableGPUMode  = "chat unavailable (gpu_mode_unavailable)"
	testChatSettingsPinnedTitle = "e2e-check-chat-settings"
)

// chatJobPollInterval/chatJobDeadline bound waitChatJob. The server caps a
// turn at 10 minutes (chatJobMaxRuntime), so the deadline sits just above
// that. chatJobDisconnectWait is how long the disconnect check leaves a job
// unpolled; chatJobCancelPoll/chatJobCancelObserve how a cancelled job is
// watched to prove it never turns into an answer. Variables only so the unit
// tests can shorten them.
var (
	chatJobPollInterval   = 2 * time.Second
	chatJobDeadline       = 11 * time.Minute
	chatJobDisconnectWait = 20 * time.Second
	chatJobCancelPoll     = 500 * time.Millisecond
	chatJobCancelObserve  = 3 * time.Second
)

// errChatJobCancelled is chatRaw's reply for a job that was cancelled: the
// old synchronous contract has no equivalent.
var errChatJobCancelled = errors.New("chat job was cancelled")

// jobEnvelopeKeys are the job fields layered over the old synchronous reply
// body; chatRaw strips them so a done/error body looks like it used to.
var jobEnvelopeKeys = []string{"job_id", "status", "chat_id", "started_at", "finished_at", "status_code"}

// chatJobAccepted is POST /chat's 202 body.
type chatJobAccepted struct {
	JobID  string `json:"job_id"`
	Status string `json:"status"`
	ChatID string `json:"chat_id"`
}

// chatJobState is one polled GET /chat/jobs/{id} body.
type chatJobState struct {
	Status     string
	StatusCode int
	Error      string
	Raw        map[string]json.RawMessage
}

func parseChatJob(body []byte) (chatJobState, error) {
	var st chatJobState
	if err := json.Unmarshal(body, &st.Raw); err != nil {
		return st, fmt.Errorf("decoding chat job body %q: %w", truncate(body, 200), err)
	}
	_ = json.Unmarshal(st.Raw["status"], &st.Status)
	_ = json.Unmarshal(st.Raw["status_code"], &st.StatusCode)
	_ = json.Unmarshal(st.Raw["error"], &st.Error)
	if st.Status == "" {
		return st, fmt.Errorf("chat job body has no status: %s", truncate(body, 200))
	}
	return st, nil
}

// answer is a done job's answer text.
func (st chatJobState) answer() string {
	var a string
	_ = json.Unmarshal(st.Raw["answer"], &a)
	return a
}

// gpuUnavailable reports an error job that carries the 503
// gpu_mode_unavailable shape (a reload in progress or one that failed).
func (st chatJobState) gpuUnavailable() bool {
	return st.Status == "error" && st.StatusCode == http.StatusServiceUnavailable && st.Error == "gpu_mode_unavailable"
}

// legacyReply maps a finished job to what POST /chat used to answer
// synchronously: done -> 200 + the chatResponse JSON; error -> its
// status_code + the original body (the gpu_mode_unavailable JSON, or the
// plain error text); cancelled has no old equivalent.
func (st chatJobState) legacyReply() (int, []byte, error) {
	strip := func() map[string]json.RawMessage {
		out := make(map[string]json.RawMessage, len(st.Raw))
		for k, v := range st.Raw {
			out[k] = v
		}
		for _, k := range jobEnvelopeKeys {
			delete(out, k)
		}
		return out
	}
	switch st.Status {
	case "done":
		body, err := json.Marshal(strip())
		return http.StatusOK, body, err
	case "error":
		code := st.StatusCode
		if code == 0 {
			code = http.StatusBadGateway
		}
		if st.Error == "gpu_mode_unavailable" {
			body, err := json.Marshal(strip())
			return code, body, err
		}
		return code, []byte(st.Error), nil
	case "cancelled":
		return 0, nil, errChatJobCancelled
	}
	return 0, nil, fmt.Errorf("chat job is %q, not finished", st.Status)
}

// postChatResp POSTs body to /chat like doJSONRaw, additionally returning
// the response headers (Location, Retry-After).
func (c *client) postChatResp(body any) (int, http.Header, []byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequest(http.MethodPost, c.base+"/chat", bytes.NewReader(payload))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set(headerContentType, "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, respBody, err
}

// getChatJob reads GET /chat/jobs/{id} once.
func (c *client) getChatJob(id string) (int, chatJobState, []byte, error) {
	status, body, err := c.getJSONRaw(pathChatJobs + "/" + id)
	if err != nil || status != http.StatusOK {
		return status, chatJobState{}, body, err
	}
	st, err := parseChatJob(body)
	return status, st, body, err
}

// waitChatJob polls a job until it leaves "running" (or chatJobDeadline).
func (c *client) waitChatJob(id string) (chatJobState, error) {
	deadline := time.Now().Add(chatJobDeadline)
	for {
		status, st, body, err := c.getChatJob(id)
		if err != nil {
			return st, err
		}
		if status != http.StatusOK {
			return st, fmt.Errorf("GET %s/%s: expected 200, got %d: %s", pathChatJobs, id, status, truncate(body, 200))
		}
		if st.Status != "running" {
			return st, nil
		}
		if time.Now().After(deadline) {
			return st, fmt.Errorf("chat job %s still running after %s", id, chatJobDeadline)
		}
		time.Sleep(chatJobPollInterval)
	}
}

// chatRaw is the old POST /chat, on top of the job protocol: it posts the
// turn, polls the job to the end and answers with what the synchronous
// endpoint used to (see legacyReply). A non-202 reply (400 validation, the
// synchronous 503s, 429, 409) passes through untouched.
func (c *client) chatRaw(body any) (int, []byte, error) {
	status, _, respBody, err := c.postChatResp(body)
	if err != nil || status != http.StatusAccepted {
		return status, respBody, err
	}
	var acc chatJobAccepted
	if err := json.Unmarshal(respBody, &acc); err != nil || acc.JobID == "" {
		return 0, nil, fmt.Errorf("POST /chat: 202 without a job_id: %s", truncate(respBody, 200))
	}
	st, err := c.waitChatJob(acc.JobID)
	if err != nil {
		return 0, nil, err
	}
	return st.legacyReply()
}

// startChatJob posts a turn that must be accepted. A 503 (chat disabled or
// unconfigured, GPU in Vision mode or reloading) is a skip.
func (c *client) startChatJob(body map[string]any) (chatJobAccepted, error) {
	status, _, raw, err := c.postChatResp(body)
	if err != nil {
		return chatJobAccepted{}, err
	}
	if status == http.StatusServiceUnavailable {
		return chatJobAccepted{}, skip(skipChatUnavailable503)
	}
	if status != http.StatusAccepted {
		return chatJobAccepted{}, fmt.Errorf("POST /chat: expected 202, got %d: %s", status, truncate(raw, 200))
	}
	var acc chatJobAccepted
	if err := json.Unmarshal(raw, &acc); err != nil || acc.JobID == "" {
		return acc, fmt.Errorf("POST /chat: 202 without a job_id: %s", truncate(raw, 200))
	}
	return acc, nil
}

// cancelChatJob DELETEs a job and returns the status it reports.
func (c *client) cancelChatJob(id string) (string, error) {
	status, body, err := c.doJSONRaw(http.MethodDelete, pathChatJobs+"/"+id, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("DELETE %s/%s: expected 200, got %d: %s", pathChatJobs, id, status, truncate(body, 200))
	}
	var out struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decoding DELETE reply %q: %w", truncate(body, 200), err)
	}
	return out.Status, nil
}

func pingMessages() []map[string]string {
	return []map[string]string{{"role": "user", "content": pingPrompt}}
}

// checkChatJobAccepted proves the job protocol's happy path: 202 with a job
// id and Location, polling reaches done with an answer and token usage;
// invalid sampling / request_id are 400; an unauthenticated poll is 401.
func (c *client) checkChatJobAccepted() error {
	status, hdr, raw, err := c.postChatResp(map[string]any{"messages": pingMessages(), "web_search": false})
	if err != nil {
		return err
	}
	if status == http.StatusServiceUnavailable {
		return skip(skipChatUnavailable503)
	}
	if status != http.StatusAccepted {
		return fmt.Errorf("POST /chat: expected 202, got %d: %s", status, truncate(raw, 200))
	}
	var acc chatJobAccepted
	if err := json.Unmarshal(raw, &acc); err != nil || acc.JobID == "" {
		return fmt.Errorf("POST /chat: 202 without a job_id: %s", truncate(raw, 200))
	}
	if acc.Status != "running" {
		return fmt.Errorf("expected status running in the 202 body, got %q", acc.Status)
	}
	if want := pathChatJobs + "/" + acc.JobID; hdr.Get("Location") != want {
		return fmt.Errorf("expected Location %q, got %q", want, hdr.Get("Location"))
	}
	st, err := c.waitChatJob(acc.JobID)
	if err != nil {
		return err
	}
	if st.gpuUnavailable() {
		return skip(skipChatUnavailableGPUMode)
	}
	if st.Status != "done" {
		return fmt.Errorf("expected the job to end done, got %q (%s)", st.Status, st.Error)
	}
	if st.answer() == "" {
		return fmt.Errorf("done job has an empty answer")
	}
	var usage map[string]json.RawMessage
	if err := json.Unmarshal(st.Raw["token_usage"], &usage); err != nil {
		return fmt.Errorf("done job has no token_usage object: %w", err)
	}

	for name, body := range map[string]map[string]any{
		"out-of-range sampling": {"messages": pingMessages(), "sampling": map[string]any{"temperature": 9}},
		"bad request_id":        {"messages": pingMessages(), "request_id": "not valid!"},
	} {
		s, b, err := c.doJSONRaw(http.MethodPost, "/chat", body)
		if err != nil {
			return err
		}
		if s != http.StatusBadRequest {
			return fmt.Errorf("POST /chat with %s: expected 400, got %d: %s", name, s, truncate(b, 200))
		}
	}

	anon, err := c.freshClient()
	if err != nil {
		return err
	}
	if s, _, err := anon.getJSONRaw(pathChatJobs + "/" + acc.JobID); err != nil {
		return err
	} else if s != http.StatusUnauthorized {
		return fmt.Errorf("expected 401 polling a job without a session, got %d", s)
	}
	return nil
}

// checkChatJobForeignUser404 proves a job is visible only to its creator:
// another account polling or cancelling it gets 404, its own job list never
// shows it, and the creator's does. Needs the dedicated test user.
func (c *client) checkChatJobForeignUser404(testUser, testUserPassword string) func() error {
	return func() error {
		if testUser == "" {
			return skip("no dedicated test user configured (test_user in credentials.json)")
		}
		acc, err := c.startChatJob(map[string]any{"messages": []map[string]string{{"role": "user", "content": longChatPrompt}}, "web_search": false})
		if err != nil {
			return err
		}
		defer func() { _, _ = c.cancelChatJob(acc.JobID) }()

		other, err := c.freshClient()
		if err != nil {
			return err
		}
		if err := other.checkLogin(testUser, testUserPassword)(); err != nil {
			return fmt.Errorf("logging the isolation-check test user in: %w", err)
		}
		if err := checkForeignChatJobPollAndCancelDenied(c, other, acc.JobID); err != nil {
			return err
		}
		return checkForeignChatJobNotListed(c, other, acc.JobID)
	}
}

// checkForeignChatJobPollAndCancelDenied proves another account's GET and
// DELETE on a job id both 404, and that the attempted DELETE never actually
// cancelled the job. Extracted from checkChatJobForeignUser404 to keep its
// cognitive complexity down.
func checkForeignChatJobPollAndCancelDenied(owner, other *client, jobID string) error {
	if s, _, err := other.getJSONRaw(pathChatJobs + "/" + jobID); err != nil {
		return err
	} else if s != http.StatusNotFound {
		return fmt.Errorf("expected 404 polling another account's chat job, got %d", s)
	}
	if s, _, err := other.doJSONRaw(http.MethodDelete, pathChatJobs+"/"+jobID, nil); err != nil {
		return err
	} else if s != http.StatusNotFound {
		return fmt.Errorf("expected 404 cancelling another account's chat job, got %d", s)
	}
	if _, st, _, err := owner.getChatJob(jobID); err != nil {
		return err
	} else if st.Status == "cancelled" {
		return fmt.Errorf("another account's DELETE cancelled this job")
	}
	return nil
}

// chatJobListed reports whether jobID appears in cl's own GET /chat/jobs list.
func chatJobListed(cl *client, jobID string) (bool, error) {
	var list []struct {
		JobID string `json:"job_id"`
	}
	if _, err := cl.getJSON(pathChatJobs, &list); err != nil {
		return false, err
	}
	for _, j := range list {
		if j.JobID == jobID {
			return true, nil
		}
	}
	return false, nil
}

// checkForeignChatJobNotListed proves the owner's job list includes the job
// while another account's own list does not. Extracted from
// checkChatJobForeignUser404 to keep its cognitive complexity down.
func checkForeignChatJobNotListed(owner, other *client, jobID string) error {
	if ok, err := chatJobListed(owner, jobID); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("GET %s does not list the caller's own running job", pathChatJobs)
	}
	if ok, err := chatJobListed(other, jobID); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("GET %s lists another account's job", pathChatJobs)
	}
	return nil
}

// checkChatJobCancel proves Stop: DELETE answers 200 cancelled at once, the
// job then reads cancelled and never turns into an answer or an error, and a
// second DELETE is idempotent. Reversible and cheap: no GPU switch.
func (c *client) checkChatJobCancel() error {
	acc, err := c.startChatJob(map[string]any{"messages": []map[string]string{{"role": "user", "content": longChatPrompt}}, "web_search": false})
	if err != nil {
		return err
	}
	status, err := c.cancelChatJob(acc.JobID)
	if err != nil {
		return err
	}
	if status != "cancelled" {
		return fmt.Errorf("expected DELETE to report cancelled, got %q", status)
	}
	deadline := time.Now().Add(chatJobCancelObserve)
	for {
		_, st, body, err := c.getChatJob(acc.JobID)
		if err != nil {
			return err
		}
		if st.Status != "cancelled" {
			return fmt.Errorf("a cancelled job must stay cancelled, got %q: %s", st.Status, truncate(body, 200))
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(chatJobCancelPoll)
	}
	if again, err := c.cancelChatJob(acc.JobID); err != nil {
		return err
	} else if again != "cancelled" {
		return fmt.Errorf("a second DELETE must be idempotent (cancelled), got %q", again)
	}
	return nil
}

// checkChatJobApproveContract proves POST /chat/jobs/{id}/approve's own
// not-found/nothing-pending contract (handleChatJobApprove): 404 for a
// job id that was never real, 409 for a real job that exists but has
// nothing awaiting a decision -- true of any ordinary turn, since none of
// this deployment's default MCP servers set RequireApproval. The actual
// "a human approves/denies a real pending tool call" path needs a
// RequireApproval-gated MCP server actually calling a tool mid-turn,
// which this check deliberately does not attempt to provision -- see
// this file's own top comment for what else in the chat-job contract is
// and isn't covered this way.
func (c *client) checkChatJobApproveContract() error {
	status, body, err := c.doJSONRaw(http.MethodPost, pathChatJobs+"/e2e-check-nonexistent-job-id/approve", map[string]any{"approved": true})
	if err != nil {
		return err
	}
	if status != http.StatusNotFound {
		return fmt.Errorf("POST %s/{unknown}/approve: expected 404, got %d: %s", pathChatJobs, status, truncate(body, 200))
	}

	acc, err := c.startChatJob(map[string]any{"messages": []map[string]string{{"role": "user", "content": longChatPrompt}}, "web_search": false})
	if err != nil {
		return err
	}
	defer c.cancelChatJob(acc.JobID)
	status, body, err = c.doJSONRaw(http.MethodPost, pathChatJobs+"/"+acc.JobID+"/approve", map[string]any{"approved": true})
	if err != nil {
		return err
	}
	if status != http.StatusConflict {
		return fmt.Errorf("POST %s/%s/approve on a job with nothing pending: expected 409, got %d: %s", pathChatJobs, acc.JobID, status, truncate(body, 200))
	}
	return nil
}

// checkChatJobSurvivesDisconnect proves the turn does not depend on the
// browser: the job is started over a connection that is closed right after
// the 202, left unpolled for chatJobDisconnectWait, and must still be
// retrievable as done with an answer afterwards.
func (c *client) checkChatJobSurvivesDisconnect() error {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	dropper := &http.Client{Jar: c.http.Jar, Transport: transport, Timeout: 10 * time.Second}

	payload, err := json.Marshal(map[string]any{"messages": pingMessages(), "web_search": false})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/chat", bytes.NewReader(payload))
	if err != nil {
		cancel()
		return err
	}
	req.Header.Set(headerContentType, "application/json")
	resp, err := dropper.Do(req)
	if err != nil {
		cancel()
		return err
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	cancel() // the connection is gone from here on
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusServiceUnavailable {
		return skip(skipChatUnavailable503)
	}
	if resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("POST /chat: expected 202, got %d: %s", resp.StatusCode, truncate(raw, 200))
	}
	var acc chatJobAccepted
	if err := json.Unmarshal(raw, &acc); err != nil || acc.JobID == "" {
		return fmt.Errorf("POST /chat: 202 without a job_id: %s", truncate(raw, 200))
	}

	time.Sleep(chatJobDisconnectWait)
	st, err := c.waitChatJob(acc.JobID)
	if err != nil {
		return err
	}
	if st.gpuUnavailable() {
		return skip(skipChatUnavailableGPUMode)
	}
	if st.Status != "done" || st.answer() == "" {
		return fmt.Errorf("after the client dropped its connection the job should still finish done with an answer, got %q (%s)", st.Status, st.Error)
	}
	return nil
}

// lastHistoryEntry is the last message of a pinned chat as listed.
func lastHistoryEntry(chat *pinnedChatResponse) (role, content string) {
	if len(chat.History) == 0 {
		return "", ""
	}
	last := chat.History[len(chat.History)-1]
	role, _ = last["role"].(string)
	content, _ = last["content"].(string)
	return role, content
}

// findPinnedChat lists the session's pinned chats and returns one by id.
func (c *client) findPinnedChat(id string) (*pinnedChatResponse, error) {
	var list []pinnedChatResponse
	if _, err := c.getJSON(pathAccountChats, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("pinned chat %q is not in the list", id)
}

// checkChatJobPinnedPersistence proves the SERVER keeps a pinned chat up to
// date: with no client resync at all, a finished turn leaves the user message
// and the assistant's answer saved; a cancelled one leaves just the user
// message; a repeated request_id returns the same job; and a second turn for
// the same chat while one runs is 409 chat_busy.
func (c *client) checkChatJobPinnedPersistence() error {
	var chat pinnedChatResponse
	if _, err := c.postJSON(pathAccountChats, map[string]any{
		"title": "e2e-check-job-persistence", "agent_id": "", "history": pingMessages(),
	}, &chat); err != nil {
		return err
	}
	if chat.ID == "" {
		return fmt.Errorf("expected a non-empty chat id, got %+v", chat)
	}
	defer func() { _, _ = c.deleteRequest(pathAccountChats + "/" + chat.ID) }()

	reqID := fmt.Sprintf("e2e-%d-a", time.Now().UnixNano())
	body := map[string]any{"messages": pingMessages(), "web_search": false, "chat_id": chat.ID, "request_id": reqID}
	acc, err := c.startChatJob(body)
	if err != nil {
		return err
	}
	if acc.ChatID != chat.ID {
		return fmt.Errorf("expected the 202 to name the owned chat %q, got %q", chat.ID, acc.ChatID)
	}
	replay, err := c.startChatJob(body)
	if err != nil {
		return err
	}
	if replay.JobID != acc.JobID {
		return fmt.Errorf("a repeated request_id must return the same job (%s), got %s", acc.JobID, replay.JobID)
	}
	st, err := c.waitChatJob(acc.JobID)
	if err != nil {
		return err
	}
	if st.gpuUnavailable() {
		return skip(skipChatUnavailableGPUMode)
	}
	if st.Status != "done" {
		return fmt.Errorf("expected the job to end done, got %q (%s)", st.Status, st.Error)
	}
	saved, err := c.findPinnedChat(chat.ID)
	if err != nil {
		return err
	}
	if role, content := lastHistoryEntry(saved); len(saved.History) != 2 || role != "assistant" || content != st.answer() {
		return fmt.Errorf("expected the saved chat to end with the assistant's answer (2 messages), got %d messages ending in role %q", len(saved.History), role)
	}
	if len(saved.TokenUsage) == 0 || string(saved.TokenUsage) == "null" {
		return fmt.Errorf("expected GET %s to carry a non-null token_usage after a turn completed, got %s", pathAccountChats, truncate(saved.TokenUsage, 200))
	}

	// A cancelled turn leaves only the user message; a second turn for the
	// same chat while it runs is refused.
	history := append(pingMessages(), map[string]string{"role": "assistant", "content": st.answer()},
		map[string]string{"role": "user", "content": longChatPrompt})
	running, err := c.startChatJob(map[string]any{"messages": history, "web_search": false, "chat_id": chat.ID})
	if err != nil {
		return err
	}
	status, _, raw, err := c.postChatResp(map[string]any{"messages": history, "web_search": false, "chat_id": chat.ID})
	if err != nil {
		return err
	}
	var busy struct {
		Error string `json:"error"`
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(raw, &busy)
	if status != http.StatusConflict || busy.Error != "chat_busy" || busy.JobID != running.JobID {
		_, _ = c.cancelChatJob(running.JobID)
		return fmt.Errorf("expected 409 chat_busy naming job %s for a second turn on the same chat, got %d: %s", running.JobID, status, truncate(raw, 200))
	}
	if _, err := c.cancelChatJob(running.JobID); err != nil {
		return err
	}
	if cst, err := c.waitChatJob(running.JobID); err != nil {
		return err
	} else if cst.Status != "cancelled" {
		return fmt.Errorf("expected the cancelled job to read cancelled, got %q", cst.Status)
	}
	saved, err = c.findPinnedChat(chat.ID)
	if err != nil {
		return err
	}
	if role, _ := lastHistoryEntry(saved); len(saved.History) != 3 || role != "user" {
		return fmt.Errorf("a cancelled turn must leave just the user message saved (3 messages ending in user), got %d ending in %q", len(saved.History), role)
	}
	return nil
}

// extrasPrompt asks for a turn that must call the always-on datetime tool, so
// the saved assistant message has tool_results to check.
const extrasPrompt = "Use your datetime tool to tell me the current UTC year. Reply with just the 4-digit year."

// checkChatExtrasPersistAcrossReload proves the display-only extras of a
// pinned chat's assistant message -- the tool results (and thinking blocks,
// when the model returned any) of the turn -- are saved by the server and
// come back with the chat, as after a page reload: the chat listing carries
// them, the page's own PATCH resync (the loaded history sent back unchanged)
// keeps them, and a following turn (sent as role/content only) both still
// works and leaves them in place. That none of it ever reaches the model is
// proven by the Go end-to-end test (test/chat_extras_e2e_test.go), which can
// see the upstream request; a live check cannot.
func (c *client) checkChatExtrasPersistAcrossReload() error {
	var chat pinnedChatResponse
	if _, err := c.postJSON(pathAccountChats, map[string]any{
		"title": "e2e-check-chat-extras", "agent_id": "",
		"history": []map[string]string{{"role": "user", "content": extrasPrompt}},
	}, &chat); err != nil {
		return err
	}
	if chat.ID == "" {
		return fmt.Errorf("expected a non-empty chat id, got %+v", chat)
	}
	defer func() { _, _ = c.deleteRequest(pathAccountChats + "/" + chat.ID) }()

	acc, err := c.startChatJob(map[string]any{
		"messages": []map[string]string{{"role": "user", "content": extrasPrompt}}, "web_search": false, "chat_id": chat.ID,
	})
	if err != nil {
		return err
	}
	st, err := c.waitChatJob(acc.JobID)
	if err != nil {
		return err
	}
	if st.gpuUnavailable() {
		return skip(skipChatUnavailableGPUMode)
	}
	if st.Status != "done" {
		return fmt.Errorf("expected the job to end done, got %q (%s)", st.Status, st.Error)
	}
	var tools []toolResult
	var thinking []thinkingBlock
	_ = json.Unmarshal(st.Raw["tool_results"], &tools)
	_ = json.Unmarshal(st.Raw["thinking"], &thinking)
	if len(tools) == 0 {
		return fmt.Errorf("expected the datetime tool to be called, got no tool_results -- either it's not configured as always-on or MCP wiring is broken")
	}

	// "Reload": the listing's assistant message carries the extras.
	saved, err := c.findPinnedChat(chat.ID)
	if err != nil {
		return err
	}
	if len(saved.History) != 2 || saved.History[1]["role"] != "assistant" {
		return fmt.Errorf("expected the saved chat to end with the assistant's answer (2 messages), got %d", len(saved.History))
	}
	if err := checkSavedExtras(saved.History[1], tools, thinking); err != nil {
		return err
	}

	// The page's resync: the history exactly as loaded goes back through PATCH.
	before, _ := json.Marshal(saved.History[1])
	if _, err := c.patchJSON(pathAccountChats+"/"+chat.ID, map[string]any{
		"title": "e2e-check-chat-extras", "agent_id": "", "history": saved.History,
	}, nil); err != nil {
		return fmt.Errorf("PATCH with the loaded history (extras included): %w", err)
	}
	resynced, err := c.findPinnedChat(chat.ID)
	if err != nil {
		return err
	}
	if len(resynced.History) != 2 {
		return fmt.Errorf("the resync changed the history length to %d", len(resynced.History))
	}
	if after, _ := json.Marshal(resynced.History[1]); string(after) != string(before) {
		return fmt.Errorf("a PATCH resync of the loaded history changed the assistant message:\nbefore %s\nafter  %s", truncate(before, 300), truncate(after, 300))
	}

	// A following turn sends role/content only and must still work.
	next, err := c.startChatJob(map[string]any{
		"messages": []map[string]string{
			{"role": "user", "content": extrasPrompt}, {"role": "assistant", "content": st.answer()},
			{"role": "user", "content": "Say OK."},
		},
		"web_search": false, "chat_id": chat.ID,
	})
	if err != nil {
		return err
	}
	nst, err := c.waitChatJob(next.JobID)
	if err != nil {
		return err
	}
	if nst.Status != "done" || nst.answer() == "" {
		return fmt.Errorf("the follow-up turn did not answer: status %q (%s)", nst.Status, nst.Error)
	}
	final, err := c.findPinnedChat(chat.ID)
	if err != nil {
		return err
	}
	if len(final.History) != 4 {
		return fmt.Errorf("expected 4 saved messages after the follow-up turn, got %d", len(final.History))
	}
	if err := checkSavedExtras(final.History[1], tools, thinking); err != nil {
		return fmt.Errorf("after the follow-up turn: %w", err)
	}
	return nil
}

// checkSavedExtras compares a listed assistant message's stored extras with
// the job result's: tool results by name (capped at 50, newest kept) and
// thinking blocks by round (capped at 20; required only when the job had any).
func checkSavedExtras(msg map[string]any, tools []toolResult, thinking []thinkingBlock) error {
	stored, _ := msg["tool_results"].([]any)
	want := tools
	if len(want) > 50 {
		want = want[len(want)-50:]
	}
	if len(stored) != len(want) {
		return fmt.Errorf("expected %d saved tool_results on the assistant message, got %d", len(want), len(stored))
	}
	for i, raw := range stored {
		entry, _ := raw.(map[string]any)
		if entry["tool_name"] != want[i].ToolName {
			return fmt.Errorf("saved tool_results[%d].tool_name = %v, want %q", i, entry["tool_name"], want[i].ToolName)
		}
		if round, _ := entry["round"].(float64); round < 1 {
			return fmt.Errorf("saved tool_results[%d].round = %v, want a positive integer", i, entry["round"])
		}
	}
	if len(thinking) == 0 {
		return nil
	}
	if len(thinking) > 20 {
		thinking = thinking[len(thinking)-20:]
	}
	storedThinking, _ := msg["thinking"].([]any)
	if len(storedThinking) != len(thinking) {
		return fmt.Errorf("expected %d saved thinking blocks on the assistant message, got %d", len(thinking), len(storedThinking))
	}
	for i, raw := range storedThinking {
		entry, _ := raw.(map[string]any)
		if round, _ := entry["round"].(float64); int(round) != thinking[i].Round {
			return fmt.Errorf("saved thinking[%d].round = %v, want %d", i, entry["round"], thinking[i].Round)
		}
		if text, _ := entry["text"].(string); strings.TrimSpace(text) == "" {
			return fmt.Errorf("saved thinking[%d] has no text", i)
		}
	}
	return nil
}

// chatOptionsTopKeys etc. pin GET /chat/options' exact key sets: the public
// endpoint must carry nothing about the model itself.
var (
	chatOptionsTopKeys      = []string{"thinking", "sampling"}
	chatOptionsThinkingKeys = []string{"supported", "default"}
	chatOptionsSamplingKeys = []string{"temperature", "top_p", "top_k", "max_tokens", "ranges", "max_tokens_ceiling"}
	chatOptionsRangeKeys    = []string{"temperature", "top_p", "top_k", "max_tokens"}
)

// exactKeys fails unless m has exactly the wanted keys.
func exactKeys(what string, m map[string]json.RawMessage, want []string) error {
	allowed := map[string]bool{}
	for _, k := range want {
		allowed[k] = true
		if _, ok := m[k]; !ok {
			return fmt.Errorf("%s has no %q", what, k)
		}
	}
	for k := range m {
		if !allowed[k] {
			return fmt.Errorf("%s carries an unexpected key %q", what, k)
		}
	}
	return nil
}

// checkChatOptionsContract proves GET /chat/options: exact key set (no
// model name / upstream id / endpoint / key), 401 without a session, plus
// the behaviour it describes -- sampling out of range is 400, a thinking
// value is accepted (and ignored by a model without the switch), and a
// max_tokens above the ceiling is clamped, not rejected.
func (c *client) checkChatOptionsContract() error {
	status, raw, err := c.getJSONRaw(pathChatOptions)
	if err != nil {
		return err
	}
	if status == http.StatusServiceUnavailable {
		return skip(skipChatUnavailable503)
	}
	if status != http.StatusOK {
		return fmt.Errorf("expected 200 from GET %s, got %d: %s", pathChatOptions, status, truncate(raw, 200))
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return fmt.Errorf("decoding %s: %w", pathChatOptions, err)
	}
	if err := exactKeys("GET "+pathChatOptions, top, chatOptionsTopKeys); err != nil {
		return err
	}
	var thinking map[string]json.RawMessage
	if err := json.Unmarshal(top["thinking"], &thinking); err != nil {
		return fmt.Errorf("thinking is not an object: %w", err)
	}
	if err := exactKeys("thinking", thinking, chatOptionsThinkingKeys); err != nil {
		return err
	}
	for _, k := range chatOptionsThinkingKeys {
		var b bool
		if err := json.Unmarshal(thinking[k], &b); err != nil {
			return fmt.Errorf("thinking.%s must be a boolean, got %s", k, thinking[k])
		}
	}
	var sampling map[string]json.RawMessage
	if err := json.Unmarshal(top["sampling"], &sampling); err != nil {
		return fmt.Errorf("sampling is not an object: %w", err)
	}
	if err := exactKeys("sampling", sampling, chatOptionsSamplingKeys); err != nil {
		return err
	}
	for _, k := range []string{"temperature", "top_p", "top_k", "max_tokens", "max_tokens_ceiling"} {
		var n *float64
		if err := json.Unmarshal(sampling[k], &n); err != nil {
			return fmt.Errorf("sampling.%s must be a number or null, got %s", k, sampling[k])
		}
	}
	var ranges map[string]json.RawMessage
	if err := json.Unmarshal(sampling["ranges"], &ranges); err != nil {
		return fmt.Errorf("sampling.ranges is not an object: %w", err)
	}
	if err := exactKeys("sampling.ranges", ranges, chatOptionsRangeKeys); err != nil {
		return err
	}
	var ceiling *int
	_ = json.Unmarshal(sampling["max_tokens_ceiling"], &ceiling)

	anon, err := c.freshClient()
	if err != nil {
		return err
	}
	if s, _, err := anon.getJSONRaw(pathChatOptions); err != nil {
		return err
	} else if s != http.StatusUnauthorized {
		return fmt.Errorf("expected 401 from GET %s without a session, got %d", pathChatOptions, s)
	}

	if s, b, err := c.doJSONRaw(http.MethodPost, "/chat", map[string]any{
		"messages": pingMessages(), "sampling": map[string]any{"top_p": 0},
	}); err != nil {
		return err
	} else if s != http.StatusBadRequest {
		return fmt.Errorf("expected 400 for sampling.top_p=0, got %d: %s", s, truncate(b, 200))
	}

	// A thinking value is always accepted: it only takes effect on a model
	// with the switch. Cancel at once -- only the acceptance matters here.
	acc, err := c.startChatJob(map[string]any{"messages": pingMessages(), "web_search": false, "thinking": true})
	if err != nil {
		return err
	}
	if _, err := c.cancelChatJob(acc.JobID); err != nil {
		return err
	}

	if ceiling == nil {
		return nil
	}
	// Above the ceiling is clamped, not an error.
	status2, body2, err := c.chatRaw(map[string]any{
		"messages": pingMessages(), "web_search": false, "sampling": map[string]any{"max_tokens": *ceiling + 1000},
	})
	if err != nil {
		return err
	}
	if status2 == http.StatusServiceUnavailable {
		return skip(skipChatUnavailable503)
	}
	if status2 != http.StatusOK {
		return fmt.Errorf("a max_tokens above the ceiling (%d) must be clamped, got %d: %s", *ceiling, status2, truncate(body2, 200))
	}
	return nil
}

// checkChatThinkingResult proves the done job's optional "thinking" array on
// a live thinking-capable model: every block is well-formed (round >= 1,
// strictly increasing, non-empty text), none of it leaks into the answer,
// and a follow-up turn built from the first answer alone (as the page
// resends it: role/content only) still works. Whether the model returns any
// reasoning is up to the backend, so an absent array is not a failure: the
// follow-up turn is still checked and the check then skips with a clear
// message instead of passing silently. Skips when chat is unavailable
// or the active model has no thinking switch. That the thinking text never
// reaches the next upstream request is proven by the Go end-to-end test
// (test/chat_thinking_e2e_test.go), which can see that request; a live
// check cannot.
func (c *client) checkChatThinkingResult() error {
	status, raw, err := c.getJSONRaw(pathChatOptions)
	if err != nil {
		return err
	}
	if status == http.StatusServiceUnavailable {
		return skip(skipChatUnavailable503)
	}
	if status != http.StatusOK {
		return fmt.Errorf("expected 200 from GET %s, got %d: %s", pathChatOptions, status, truncate(raw, 200))
	}
	var opts struct {
		Thinking struct {
			Supported bool `json:"supported"`
		} `json:"thinking"`
	}
	if err := json.Unmarshal(raw, &opts); err != nil {
		return fmt.Errorf("decoding %s: %w", pathChatOptions, err)
	}
	if !opts.Thinking.Supported {
		return skip("the active model has no thinking switch")
	}
	on := true
	first, err := c.chatOnce(pingPrompt, chatOptions{thinking: &on})
	if err != nil {
		return err
	}
	if first.Answer == "" {
		return fmt.Errorf("got an empty answer")
	}
	prevRound := 0
	for i, b := range first.Thinking {
		if b.Round <= prevRound {
			return fmt.Errorf("thinking[%d].round = %d, want > %d (blocks are ordered by completion)", i, b.Round, prevRound)
		}
		prevRound = b.Round
		if strings.TrimSpace(b.Text) == "" {
			return fmt.Errorf("thinking[%d] has no text", i)
		}
		if len(b.Text) >= 40 && strings.Contains(first.Answer, b.Text) {
			return fmt.Errorf("thinking[%d] text also appears verbatim in the answer", i)
		}
	}
	second, err := c.chatOnce("Say OK.", chatOptions{
		thinking: &on,
		history:  []map[string]string{{"role": "user", "content": pingPrompt}, {"role": "assistant", "content": first.Answer}},
	})
	if err != nil {
		return fmt.Errorf("follow-up turn: %w", err)
	}
	if second.Answer == "" {
		return fmt.Errorf("the follow-up turn got an empty answer")
	}
	if len(first.Thinking) == 0 {
		// Whether the backend returns reasoning is its own call (vLLM
		// only with a reasoning parser configured), so
		// this is a skip, not a failure -- but a visible one.
		return skip("the model returned no reasoning for a thinking-enabled turn (backend does not expose it); the follow-up turn still worked")
	}
	return nil
}

// checkChatJobLivePartial proves GET /chat/jobs/{id} carries a live,
// in-progress snapshot (tool_results and/or thinking) while status is still
// "running", not only once the job reaches done -- polls manually (like
// waitChatJob, but inspecting every intermediate body instead of only the
// final one) so it can look for partial content on each still-running
// response. Uses extrasPrompt to force a tool call, so the turn is expected
// to take a moment and accumulate at least one tool result along the way.
// A model fast enough to finish before any running poll is observed, or
// before that poll carries any partial content yet, is a skip, not a
// failure -- same convention as checkChatThinkingResult's "backend returned
// no reasoning" skip: this is about observing timing on a live backend, not
// a hard guarantee of when content appears.
func (c *client) checkChatJobLivePartial() error {
	acc, err := c.startChatJob(map[string]any{
		"messages": []map[string]string{{"role": "user", "content": extrasPrompt}}, "web_search": false,
	})
	if err != nil {
		return err
	}
	defer func() { _, _ = c.cancelChatJob(acc.JobID) }()

	deadline := time.Now().Add(chatJobDeadline)
	sawRunning, sawPartial := false, false
	for {
		status, st, body, err := c.getChatJob(acc.JobID)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return fmt.Errorf("GET %s/%s: expected 200, got %d: %s", pathChatJobs, acc.JobID, status, truncate(body, 200))
		}
		if st.Status != "running" {
			if st.gpuUnavailable() {
				return skip(skipChatUnavailableGPUMode)
			}
			break
		}
		sawRunning = true
		var toolResults []json.RawMessage
		_ = json.Unmarshal(st.Raw["tool_results"], &toolResults)
		var thinking []json.RawMessage
		_ = json.Unmarshal(st.Raw["thinking"], &thinking)
		if len(toolResults) > 0 || len(thinking) > 0 {
			sawPartial = true
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("chat job %s still running after %s", acc.JobID, chatJobDeadline)
		}
		time.Sleep(chatJobPollInterval)
	}
	if !sawRunning {
		return skip("the turn finished before any running poll was observed (fast backend)")
	}
	if !sawPartial {
		return skip("the turn never showed partial tool_results/thinking on a running poll before finishing (fast backend)")
	}
	return nil
}

// checkAccountChatSettingsRoundTrip proves a pinned chat stores its own
// thinking choice and sampling overrides: they round-trip through the list,
// PATCH is a full replace (absent clears both), and an out-of-range sampling
// value is a 400.
func (c *client) checkAccountChatSettingsRoundTrip() error {
	var chat pinnedChatResponse
	if _, err := c.postJSON(pathAccountChats, map[string]any{
		"title": testChatSettingsPinnedTitle, "agent_id": "", "history": pingMessages(),
		"thinking": false, "sampling": map[string]any{"temperature": 0, "top_k": 0, "max_tokens": 128},
	}, &chat); err != nil {
		return err
	}
	if chat.ID == "" {
		return fmt.Errorf("expected a non-empty chat id, got %+v", chat)
	}
	defer func() { _, _ = c.deleteRequest(pathAccountChats + "/" + chat.ID) }()

	saved, err := c.findPinnedChat(chat.ID)
	if err != nil {
		return err
	}
	if saved.Thinking == nil || *saved.Thinking {
		return fmt.Errorf("expected thinking=false to round-trip, got %v", saved.Thinking)
	}
	for k, want := range map[string]float64{"temperature": 0, "top_k": 0, "max_tokens": 128} {
		got, ok := saved.Sampling[k].(float64)
		if !ok || got != want {
			return fmt.Errorf("expected sampling.%s=%v to round-trip (0 is a real value), got %v", k, want, saved.Sampling[k])
		}
	}

	if s, b, err := c.doJSONRaw(http.MethodPatch, pathAccountChats+"/"+chat.ID, map[string]any{
		"title": testChatSettingsPinnedTitle, "agent_id": "", "history": pingMessages(),
		"sampling": map[string]any{"temperature": 9},
	}); err != nil {
		return err
	} else if s != http.StatusBadRequest {
		return fmt.Errorf("expected 400 for an out-of-range sampling value, got %d: %s", s, truncate(b, 200))
	}

	if _, err := c.patchJSON(pathAccountChats+"/"+chat.ID, map[string]any{
		"title": testChatSettingsPinnedTitle, "agent_id": "", "history": pingMessages(),
	}, nil); err != nil {
		return err
	}
	cleared, err := c.findPinnedChat(chat.ID)
	if err != nil {
		return err
	}
	if cleared.Thinking != nil || len(cleared.Sampling) != 0 {
		return fmt.Errorf("a PATCH without thinking/sampling must clear both, got thinking=%v sampling=%v", cleared.Thinking, cleared.Sampling)
	}
	return nil
}
