package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fastJobTimings shortens every wait the job checks have, restoring them
// when the test ends.
func fastJobTimings(t *testing.T) {
	t.Helper()
	p, d, w, cp, co := chatJobPollInterval, chatJobDeadline, chatJobDisconnectWait, chatJobCancelPoll, chatJobCancelObserve
	chatJobPollInterval, chatJobDeadline, chatJobDisconnectWait = time.Millisecond, 2*time.Second, 5*time.Millisecond
	chatJobCancelPoll, chatJobCancelObserve = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() {
		chatJobPollInterval, chatJobDeadline, chatJobDisconnectWait, chatJobCancelPoll, chatJobCancelObserve = p, d, w, cp, co
	})
}

func newClientFor(t *testing.T, srv *httptest.Server) *client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{base: srv.URL, host: "fake", http: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
}

// jobFake is a small in-memory chat server: sessions by cookie, jobs owned
// by the user that started them, pinned chats with the server-side save, and
// /chat/options. Knobs let a test force each failure the checks look for.
type jobFake struct {
	mu   sync.Mutex
	jobs map[string]*fakeJob
	next int
	// chats: id -> saved chat (owner = "u")
	chats map[string]map[string]any

	postStatus   int  // override POST /chat's status (503 -> skip)
	jobError     bool // finished jobs are errors
	jobGPU       bool // ... with the gpu_mode_unavailable shape
	runningPolls int  // GET polls that answer running first
	noLocation   bool
	leakKey      bool // /chat/options carries an extra key
	noSave       bool // never persist the assistant message
	noBusy       bool // never answer 409
	foreignOK    bool // foreign users can poll jobs
	ceiling      *int
	cancelStays  bool // a cancelled job turns done again
	noAnswer     bool
	emptyFlag    bool // finished jobs also carry empty_answer: true
	keepSampling bool // PATCH does not clear thinking/sampling
	noClamp      bool // above-ceiling max_tokens is a 400
	// thinking is the "thinking" array finished jobs carry (nil = omitted);
	// noThinkingSwitch makes /chat/options report thinking unsupported;
	// answerOverride replaces the PONG answer.
	thinking         []map[string]any
	noThinkingSwitch bool
	// toolResults is the "tool_results" array finished jobs carry (nil =
	// omitted). dropExtras: the server never stores tool_results/thinking on
	// the saved assistant message; patchDropsExtras: PATCH wipes them (an old
	// server); postWipesExtras: a turn's job-start save wipes them.
	toolResults                                   []map[string]any
	dropExtras, patchDropsExtras, postWipesExtras bool
	answerOverride                                string
	// followUpEmpty/followUpFails make a multi-message (history) request
	// answer empty / end in error.
	followUpEmpty, followUpFails bool
	// livePartial makes every still-"running" GET /chat/jobs/{id} response
	// also carry a non-empty tool_results (so checkChatJobLivePartial has
	// something to observe before the job reaches a terminal state).
	livePartial bool
}

type fakeJob struct {
	owner, chatID, reqID, status string
	polls                        int
	answer                       string
	fail                         bool
	history                      []map[string]string
}

func newJobFake() *jobFake {
	return &jobFake{jobs: map[string]*fakeJob{}, chats: map[string]map[string]any{}}
}

func userOf(r *http.Request) string {
	c, err := r.Cookie("who")
	if err != nil {
		return ""
	}
	return c.Value
}

// writeJSONBody writes a JSON-encoded fake-server response. Shared by every
// jobFake route handler.
func writeJSONBody(w http.ResponseWriter, code int, v any) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *jobFake) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/login", f.handleLogin)
	mux.HandleFunc("/chat", f.handleChatPost)
	mux.HandleFunc("/chat/jobs", f.handleChatJobsList)
	mux.HandleFunc("/chat/jobs/", f.handleChatJobByID)
	mux.HandleFunc(pathChatOptions, f.handleChatOptions)
	mux.HandleFunc(pathAccountChats, f.handleAccountChatsCollection)
	mux.HandleFunc(pathAccountChats+"/", f.handleAccountChatByID)
	return mux
}

// handleLogin is the fake server's /login route: it just sets the "who"
// cookie every other route reads via userOf.
func (f *jobFake) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username string }
	_ = json.NewDecoder(r.Body).Decode(&in)
	http.SetCookie(w, &http.Cookie{Name: "who", Value: in.Username, Path: "/"})
	_, _ = w.Write([]byte(`{}`))
}

// chatPostRequest is the decoded body of a POST /chat request.
type chatPostRequest struct {
	Messages  []map[string]string `json:"messages"`
	ChatID    string              `json:"chat_id"`
	RequestID string              `json:"request_id"`
	Sampling  map[string]float64  `json:"sampling"`
}

// validateChatPostRequest checks the out-of-range/malformed input rules a
// real POST /chat enforces, writing the matching 400 and returning false if
// any fire. Extracted from the /chat handler to keep its cognitive
// complexity down.
func (f *jobFake) validateChatPostRequest(w http.ResponseWriter, in chatPostRequest) bool {
	if t, ok := in.Sampling["temperature"]; ok && t > 2 {
		http.Error(w, "sampling: temperature must be between 0 and 2", http.StatusBadRequest)
		return false
	}
	if p, ok := in.Sampling["top_p"]; ok && p <= 0 {
		http.Error(w, "sampling: top_p must be greater than 0 and at most 1", http.StatusBadRequest)
		return false
	}
	if strings.ContainsAny(in.RequestID, " !") {
		http.Error(w, "request_id may only contain letters", http.StatusBadRequest)
		return false
	}
	if m, ok := in.Sampling["max_tokens"]; ok && f.noClamp && f.ceiling != nil && int(m) > *f.ceiling {
		http.Error(w, "too big", http.StatusBadRequest)
		return false
	}
	if len(in.Messages) > 0 && len(in.Messages[0]["content"]) > 32000 {
		http.Error(w, "too long", http.StatusBadRequest)
		return false
	}
	return true
}

// chatPostDedupeOrBusy answers an in-flight request_id replay with its
// existing job, or a running job on the same chat_id with chat_busy, and
// reports whether it wrote a response. Caller holds f.mu. Extracted from the
// /chat handler to keep its cognitive complexity down.
func (f *jobFake) chatPostDedupeOrBusy(w http.ResponseWriter, who string, in chatPostRequest) bool {
	if in.RequestID != "" {
		for id, j := range f.jobs {
			if j.owner == who && j.reqID == in.RequestID {
				w.Header().Set("Location", "/chat/jobs/"+id)
				writeJSONBody(w, http.StatusAccepted, map[string]any{"job_id": id, "status": "running", "chat_id": j.chatID})
				return true
			}
		}
	}
	if in.ChatID != "" && !f.noBusy {
		for id, j := range f.jobs {
			if j.owner == who && j.chatID == in.ChatID && j.status == "running" {
				writeJSONBody(w, http.StatusConflict, map[string]any{"error": "chat_busy", "job_id": id})
				return true
			}
		}
	}
	return false
}

// startChatPostJob creates and stores the new running fakeJob for a POST
// /chat call, applying the fake's answer/failure knobs. Caller holds f.mu.
// Extracted from the /chat handler to keep its cognitive complexity down.
func (f *jobFake) startChatPostJob(who string, in chatPostRequest) (id string, j *fakeJob) {
	f.next++
	id = "j" + string(rune('a'+f.next))
	j = &fakeJob{owner: who, chatID: in.ChatID, reqID: in.RequestID, status: "running", answer: "PONG", history: nil}
	if f.noAnswer {
		j.answer = ""
	}
	if f.answerOverride != "" {
		j.answer = f.answerOverride
	}
	if len(in.Messages) > 1 {
		j.fail = f.followUpFails
		if f.followUpEmpty {
			j.answer = ""
		}
	}
	f.jobs[id] = j
	return id, j
}

// mergeChatPostHistory folds a POST /chat turn's messages into chatID's
// saved history, carrying over thinking/tool_results from the old entries
// that still match (unless postWipesExtras forces the real server's wipe
// bug). Caller holds f.mu. Extracted from the /chat handler to keep its
// cognitive complexity down.
func (f *jobFake) mergeChatPostHistory(chatID string, in chatPostRequest) {
	if chatID == "" {
		return
	}
	c, ok := f.chats[chatID]
	if !ok {
		return
	}
	h := anyHistory(in.Messages)
	old, _ := c["history"].([]map[string]any)
	for i := range h {
		if i < len(old) && old[i]["content"] == h[i]["content"] && !f.postWipesExtras {
			for _, k := range []string{"thinking", "tool_results"} {
				if v, ok := old[i][k]; ok {
					h[i][k] = v
				}
			}
		}
	}
	c["history"] = h
}

func (f *jobFake) handleChatPost(w http.ResponseWriter, r *http.Request) {
	who := userOf(r)
	if who == "" {
		http.Error(w, "auth", http.StatusUnauthorized)
		return
	}
	var in chatPostRequest
	_ = json.NewDecoder(r.Body).Decode(&in)
	if !f.validateChatPostRequest(w, in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.postStatus != 0 {
		http.Error(w, "x", f.postStatus)
		return
	}
	if f.chatPostDedupeOrBusy(w, who, in) {
		return
	}
	id, _ := f.startChatPostJob(who, in)
	f.mergeChatPostHistory(in.ChatID, in)
	if !f.noLocation {
		w.Header().Set("Location", "/chat/jobs/"+id)
	}
	resp := map[string]any{"job_id": id, "status": "running"}
	if in.ChatID != "" {
		resp["chat_id"] = in.ChatID
	}
	writeJSONBody(w, http.StatusAccepted, resp)
}

func (f *jobFake) handleChatJobsList(w http.ResponseWriter, r *http.Request) {
	who := userOf(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	list := []map[string]any{}
	for id, j := range f.jobs {
		if j.owner == who || f.foreignOK {
			list = append(list, map[string]any{"job_id": id, "status": j.status})
		}
	}
	writeJSONBody(w, http.StatusOK, list)
}

// finishChatJobIfDue advances j past "running" once it has been polled more
// than runningPolls times, saving the assistant turn on its chat when the
// job finishes successfully. Caller holds f.mu. Extracted from the
// /chat/jobs/{id} handler to keep its cognitive complexity down.
func (f *jobFake) finishChatJobIfDue(j *fakeJob) {
	if !(j.status == "running" && j.polls > f.runningPolls) {
		return
	}
	if f.jobError || j.fail {
		j.status = "error"
		return
	}
	j.status = "done"
	if j.chatID == "" || f.noSave {
		return
	}
	c, ok := f.chats[j.chatID]
	if !ok {
		return
	}
	h, _ := c["history"].([]map[string]any)
	msg := map[string]any{"role": "assistant", "content": j.answer}
	if !f.dropExtras && f.toolResults != nil {
		msg["tool_results"] = f.toolResults
	}
	if !f.dropExtras && f.thinking != nil {
		msg["thinking"] = f.thinking
	}
	c["history"] = append(h, msg)
	// Mirror the real server: a completed turn also updates the pinned
	// chat's own token_usage (see TestCheckChatJobPinnedPersistence's
	// token_usage assertion).
	c["token_usage"] = map[string]any{"history_tokens": 1}
}

// writeChatJobStatus writes the GET /chat/jobs/{id} response matching j's
// current terminal or running status. Extracted from the /chat/jobs/{id}
// handler to keep its cognitive complexity down.
func (f *jobFake) writeChatJobStatus(w http.ResponseWriter, id string, j *fakeJob) {
	switch j.status {
	case "running":
		resp := map[string]any{"job_id": id, "status": "running", "elapsed_seconds": 1}
		if f.livePartial {
			resp["tool_results"] = []map[string]any{{"name": "demo", "result": "partial"}}
		}
		writeJSONBody(w, http.StatusOK, resp)
	case "done":
		done := map[string]any{
			"job_id": id, "status": "done", "started_at": "t", "finished_at": "t",
			"answer": j.answer, "token_usage": map[string]any{"history_tokens": 1},
		}
		if f.thinking != nil {
			done["thinking"] = f.thinking
		}
		if f.toolResults != nil {
			done["tool_results"] = f.toolResults
		}
		if f.emptyFlag {
			done["empty_answer"] = true
		}
		writeJSONBody(w, http.StatusOK, done)
	case "error":
		if f.jobGPU {
			writeJSONBody(w, http.StatusOK, map[string]any{
				"job_id": id, "status": "error", "status_code": 503, "error": "gpu_mode_unavailable", "mode": "chat", "in_progress": true,
			})
			return
		}
		writeJSONBody(w, http.StatusOK, map[string]any{"job_id": id, "status": "error", "status_code": 502, "error": "upstream exploded"})
	default:
		writeJSONBody(w, http.StatusOK, map[string]any{"job_id": id, "status": j.status})
	}
}

func (f *jobFake) handleChatJobByID(w http.ResponseWriter, r *http.Request) {
	who := userOf(r)
	if who == "" {
		http.Error(w, "auth", http.StatusUnauthorized)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/chat/jobs/")
	f.mu.Lock()
	defer f.mu.Unlock()
	j, ok := f.jobs[id]
	if !ok || (j.owner != who && !f.foreignOK) {
		http.Error(w, "chat job not found", http.StatusNotFound)
		return
	}
	if r.Method == http.MethodDelete {
		if j.status == "running" {
			j.status = "cancelled"
		}
		writeJSONBody(w, http.StatusOK, map[string]any{"job_id": id, "status": j.status})
		return
	}
	j.polls++
	f.finishChatJobIfDue(j)
	if j.status == "cancelled" && f.cancelStays && j.polls > 1 {
		j.status = "done"
	}
	f.writeChatJobStatus(w, id, j)
}

func (f *jobFake) handleChatOptions(w http.ResponseWriter, r *http.Request) {
	if userOf(r) == "" {
		http.Error(w, "auth", http.StatusUnauthorized)
		return
	}
	body := map[string]any{
		"thinking": map[string]any{"supported": !f.noThinkingSwitch, "default": false},
		"sampling": map[string]any{
			"temperature": nil, "top_p": nil, "top_k": nil, "max_tokens": f.ceiling, "max_tokens_ceiling": f.ceiling,
			"ranges": map[string]any{"temperature": map[string]any{}, "top_p": map[string]any{}, "top_k": map[string]any{}, "max_tokens": map[string]any{}},
		},
	}
	if f.leakKey {
		body["model"] = "secret-model"
	}
	writeJSONBody(w, http.StatusOK, body)
}

func (f *jobFake) handleAccountChatsCollection(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method == http.MethodGet {
		list := []map[string]any{}
		for id, c := range f.chats {
			cc := map[string]any{"id": id}
			for k, v := range c {
				cc[k] = v
			}
			list = append(list, cc)
		}
		writeJSONBody(w, http.StatusOK, list)
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	if s, ok := in["sampling"].(map[string]any); ok {
		if t, ok := s["temperature"].(float64); ok && t > 2 {
			http.Error(w, "sampling: bad", http.StatusBadRequest)
			return
		}
	}
	id := "c" + string(rune('a'+len(f.chats)))
	f.chats[id] = storeChat(in)
	writeJSONBody(w, http.StatusCreated, map[string]any{"id": id})
}

// patchAccountChat applies a PATCH /account/chats/{id} body to the fake's
// stored chat, honoring the dropExtras/keepSampling knobs. Caller holds
// f.mu. Extracted from the /account/chats/{id} handler to keep its
// cognitive complexity down.
func (f *jobFake) patchAccountChat(id string, in map[string]any) {
	old := f.chats[id]
	f.chats[id] = storeChat(in)
	if f.patchDropsExtras {
		for _, m := range f.chats[id]["history"].([]map[string]any) {
			delete(m, "thinking")
			delete(m, "tool_results")
		}
	}
	if f.keepSampling {
		f.chats[id]["thinking"], f.chats[id]["sampling"] = old["thinking"], old["sampling"]
	}
}

func (f *jobFake) handleAccountChatByID(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.TrimPrefix(r.URL.Path, pathAccountChats+"/")
	switch r.Method {
	case http.MethodDelete:
		delete(f.chats, id)
		_, _ = w.Write([]byte(`{"ok":true}`))
	case http.MethodPatch:
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		if s, ok := in["sampling"].(map[string]any); ok {
			if t, ok := s["temperature"].(float64); ok && t > 2 {
				http.Error(w, "sampling: bad", http.StatusBadRequest)
				return
			}
		}
		f.patchAccountChat(id, in)
		writeJSONBody(w, http.StatusOK, map[string]any{"id": id})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func storeChat(in map[string]any) map[string]any {
	c := map[string]any{"title": in["title"], "thinking": in["thinking"], "sampling": in["sampling"]}
	hist, _ := in["history"].([]any)
	out := []map[string]any{}
	for _, h := range hist {
		if m, ok := h.(map[string]any); ok {
			out = append(out, m)
		}
	}
	c["history"] = out
	return c
}

func anyHistory(msgs []map[string]string) []map[string]any {
	out := []map[string]any{}
	for _, m := range msgs {
		e := map[string]any{}
		for k, v := range m {
			e[k] = v
		}
		out = append(out, e)
	}
	return out
}

func newJobClient(t *testing.T, f *jobFake) *client {
	t.Helper()
	fastJobTimings(t)
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	c := newClientFor(t, srv)
	if err := c.checkLogin("admin", "x")(); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestChatRawMapsDoneToTheOldSynchronousReply(t *testing.T) {
	c := newJobClient(t, newJobFake())
	status, body, err := c.chatRaw(map[string]any{"messages": pingMessages()})
	if err != nil || status != http.StatusOK {
		t.Fatalf("status %d err %v", status, err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range jobEnvelopeKeys {
		if _, ok := m[k]; ok {
			t.Fatalf("job envelope key %q leaked into the legacy body %s", k, body)
		}
	}
	if string(m["answer"]) != `"PONG"` {
		t.Fatalf("body = %s", body)
	}
}

func TestChatRawPollsUntilDone(t *testing.T) {
	f := newJobFake()
	f.runningPolls = 3
	c := newJobClient(t, f)
	status, _, err := c.chatRaw(map[string]any{"messages": pingMessages()})
	if err != nil || status != http.StatusOK {
		t.Fatalf("status %d err %v", status, err)
	}
	for _, j := range f.jobs {
		if j.polls != 4 {
			t.Fatalf("polls = %d, want 4", j.polls)
		}
	}
}

func TestChatRawMapsJobErrors(t *testing.T) {
	t.Run("upstream error", func(t *testing.T) {
		f := newJobFake()
		f.jobError = true
		status, body, err := newJobClient(t, f).chatRaw(map[string]any{"messages": pingMessages()})
		if err != nil || status != http.StatusBadGateway || string(body) != "upstream exploded" {
			t.Fatalf("status %d body %q err %v", status, body, err)
		}
	})
	t.Run("gpu_mode_unavailable keeps its JSON shape", func(t *testing.T) {
		f := newJobFake()
		f.jobError, f.jobGPU = true, true
		status, body, err := newJobClient(t, f).chatRaw(map[string]any{"messages": pingMessages()})
		if err != nil || status != http.StatusServiceUnavailable || !strings.Contains(string(body), `"gpu_mode_unavailable"`) || !strings.Contains(string(body), `"in_progress":true`) {
			t.Fatalf("status %d body %q err %v", status, body, err)
		}
		if strings.Contains(string(body), "job_id") || strings.Contains(string(body), "status_code") {
			t.Fatalf("envelope leaked: %s", body)
		}
	})
}

func TestChatRawPassesThroughNon202Replies(t *testing.T) {
	for _, code := range []int{http.StatusServiceUnavailable, http.StatusBadRequest, http.StatusTooManyRequests} {
		f := newJobFake()
		f.postStatus = code
		status, _, err := newJobClient(t, f).chatRaw(map[string]any{"messages": pingMessages()})
		if err != nil || status != code {
			t.Fatalf("code %d: got %d err %v", code, status, err)
		}
	}
}

func TestChatRawCancelled(t *testing.T) {
	f := newJobFake()
	f.runningPolls = 1000
	c := newJobClient(t, f)
	go func() {
		for i := 0; i < 1000; i++ {
			f.mu.Lock()
			for _, j := range f.jobs {
				j.status = "cancelled"
			}
			f.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
	}()
	_, _, err := c.chatRaw(map[string]any{"messages": pingMessages()})
	if !errors.Is(err, errChatJobCancelled) {
		t.Fatalf("err = %v", err)
	}
}

func TestChatRawNotFoundAndDeadline(t *testing.T) {
	t.Run("job vanishes (404)", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls = 1000
		c := newJobClient(t, f)
		go func() {
			time.Sleep(5 * time.Millisecond)
			f.mu.Lock()
			f.jobs = map[string]*fakeJob{}
			f.mu.Unlock()
		}()
		_, _, err := c.chatRaw(map[string]any{"messages": pingMessages()})
		if err == nil || !strings.Contains(err.Error(), "404") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls = 1 << 30
		c := newJobClient(t, f)
		chatJobDeadline = 20 * time.Millisecond
		_, _, err := c.chatRaw(map[string]any{"messages": pingMessages()})
		if err == nil || !strings.Contains(err.Error(), "still running") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("202 without a job id", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{}`))
		}))
		defer srv.Close()
		_, _, err := newClientFor(t, srv).chatRaw(map[string]any{})
		if err == nil || !strings.Contains(err.Error(), "without a job_id") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("network error", func(t *testing.T) {
		c := &client{base: "http://127.0.0.1:1", http: &http.Client{}}
		if _, _, err := c.chatRaw(map[string]any{}); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestParseChatJobAndLegacyReply(t *testing.T) {
	if _, err := parseChatJob([]byte(`x`)); err == nil {
		t.Fatal("bad JSON must fail")
	}
	if _, err := parseChatJob([]byte(`{}`)); err == nil {
		t.Fatal("a body with no status must fail")
	}
	st, err := parseChatJob([]byte(`{"status":"error","status_code":0,"error":"boom"}`))
	if err != nil {
		t.Fatal(err)
	}
	if code, body, err := st.legacyReply(); err != nil || code != http.StatusBadGateway || string(body) != "boom" {
		t.Fatalf("got %d %q %v (a missing status_code defaults to 502)", code, body, err)
	}
	running, _ := parseChatJob([]byte(`{"status":"running"}`))
	if _, _, err := running.legacyReply(); err == nil {
		t.Fatal("a running job has no legacy reply")
	}
}

func TestStartChatJobAndCancelHelpers(t *testing.T) {
	t.Run("503 is a skip", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = http.StatusServiceUnavailable
		_, err := newJobClient(t, f).startChatJob(map[string]any{"messages": pingMessages()})
		if !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("other status is an error", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = http.StatusBadRequest
		_, err := newJobClient(t, f).startChatJob(map[string]any{"messages": pingMessages()})
		if err == nil || errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("cancel of an unknown job is an error", func(t *testing.T) {
		if _, err := newJobClient(t, newJobFake()).cancelChatJob("nope"); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestCheckChatJobAccepted(t *testing.T) {
	t.Run("passes", func(t *testing.T) {
		if err := newJobClient(t, newJobFake()).checkChatJobAccepted(); err != nil {
			t.Fatal(err)
		}
	})
	for name, tc := range map[string]struct {
		set  func(*jobFake)
		want string
		skip bool
	}{
		"503 skips":         {func(f *jobFake) { f.postStatus = 503 }, "", true},
		"other status":      {func(f *jobFake) { f.postStatus = 500 }, "expected 202", false},
		"missing Location":  {func(f *jobFake) { f.noLocation = true }, "Location", false},
		"gpu job error":     {func(f *jobFake) { f.jobError, f.jobGPU = true, true }, "", true},
		"upstream error":    {func(f *jobFake) { f.jobError = true }, "expected the job to end done", false},
		"empty answer":      {func(f *jobFake) { f.noAnswer = true }, "empty answer", false},
		"foreign poll leak": {func(f *jobFake) {}, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newJobFake()
			tc.set(f)
			err := newJobClient(t, f).checkChatJobAccepted()
			switch {
			case tc.skip:
				if !errors.Is(err, errSkip) {
					t.Fatalf("err = %v, want a skip", err)
				}
			case tc.want == "":
				if err != nil {
					t.Fatal(err)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want %q", err, tc.want)
				}
			}
		})
	}
}

func TestCheckChatJobForeignUser404(t *testing.T) {
	t.Run("skips without a test user", func(t *testing.T) {
		if err := newJobClient(t, newJobFake()).checkChatJobForeignUser404("", "")(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("passes", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls = 1 << 30
		if err := newJobClient(t, f).checkChatJobForeignUser404("tester", "pw")(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a leaky server fails", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls = 1 << 30
		f.foreignOK = true
		err := newJobClient(t, f).checkChatJobForeignUser404("tester", "pw")()
		if err == nil || !strings.Contains(err.Error(), "expected 404") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("503 skips", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = 503
		if err := newJobClient(t, f).checkChatJobForeignUser404("tester", "pw")(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCheckChatJobCancel(t *testing.T) {
	t.Run("passes", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls = 1 << 30
		if err := newJobClient(t, f).checkChatJobCancel(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a cancelled job that comes back fails", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls = 1 << 30
		f.cancelStays = true
		err := newJobClient(t, f).checkChatJobCancel()
		if err == nil || !strings.Contains(err.Error(), "must stay cancelled") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("503 skips", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = 503
		if err := newJobClient(t, f).checkChatJobCancel(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCheckChatJobSurvivesDisconnect(t *testing.T) {
	t.Run("passes", func(t *testing.T) {
		if err := newJobClient(t, newJobFake()).checkChatJobSurvivesDisconnect(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("503 skips", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = 503
		if err := newJobClient(t, f).checkChatJobSurvivesDisconnect(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("other status fails", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = 500
		err := newJobClient(t, f).checkChatJobSurvivesDisconnect()
		if err == nil || errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("empty answer fails", func(t *testing.T) {
		f := newJobFake()
		f.noAnswer = true
		if err := newJobClient(t, f).checkChatJobSurvivesDisconnect(); err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("gpu skips", func(t *testing.T) {
		f := newJobFake()
		f.jobError, f.jobGPU = true, true
		if err := newJobClient(t, f).checkChatJobSurvivesDisconnect(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("connection refused", func(t *testing.T) {
		c := &client{base: "http://127.0.0.1:1", http: &http.Client{}}
		if err := c.checkChatJobSurvivesDisconnect(); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestCheckChatJobPinnedPersistence(t *testing.T) {
	t.Run("passes", func(t *testing.T) {
		f := newJobFake()
		if err := newJobClient(t, f).checkChatJobPinnedPersistence(); err != nil {
			t.Fatal(err)
		}
		if len(f.chats) != 0 {
			t.Fatal("the scratch pinned chat must be deleted afterwards")
		}
	})
	t.Run("a server that does not save fails", func(t *testing.T) {
		f := newJobFake()
		f.noSave = true
		err := newJobClient(t, f).checkChatJobPinnedPersistence()
		if err == nil || !strings.Contains(err.Error(), "assistant's answer") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("no 409 fails", func(t *testing.T) {
		f := newJobFake()
		f.noBusy = true
		f.runningPolls = 1 << 30
		err := newJobClient(t, f).checkChatJobPinnedPersistence()
		if err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("503 skips", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = 503
		if err := newJobClient(t, f).checkChatJobPinnedPersistence(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("gpu job error skips", func(t *testing.T) {
		f := newJobFake()
		f.jobError, f.jobGPU = true, true
		if err := newJobClient(t, f).checkChatJobPinnedPersistence(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a failed job fails", func(t *testing.T) {
		f := newJobFake()
		f.jobError = true
		err := newJobClient(t, f).checkChatJobPinnedPersistence()
		if err == nil || !strings.Contains(err.Error(), "end done") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCheckChatOptionsContract(t *testing.T) {
	t.Run("passes", func(t *testing.T) {
		if err := newJobClient(t, newJobFake()).checkChatOptionsContract(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("with a ceiling, clamps", func(t *testing.T) {
		f := newJobFake()
		n := 4096
		f.ceiling = &n
		if err := newJobClient(t, f).checkChatOptionsContract(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a ceiling rejected instead of clamped fails", func(t *testing.T) {
		f := newJobFake()
		n := 4096
		f.ceiling, f.noClamp = &n, true
		err := newJobClient(t, f).checkChatOptionsContract()
		if err == nil || !strings.Contains(err.Error(), "must be clamped") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a leaked key fails", func(t *testing.T) {
		f := newJobFake()
		f.leakKey = true
		err := newJobClient(t, f).checkChatOptionsContract()
		if err == nil || !strings.Contains(err.Error(), "unexpected key") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("503 skips", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = 503
		if err := newJobClient(t, f).checkChatOptionsContract(); err == nil {
			t.Fatal("the 400 validation request is answered before the 503, but the thinking turn is a skip")
		} else if !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("options not available skips", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 503) }))
		defer srv.Close()
		if err := newClientFor(t, srv).checkChatOptionsContract(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("other status fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) }))
		defer srv.Close()
		if err := newClientFor(t, srv).checkChatOptionsContract(); err == nil || errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestExactKeysAndLastHistoryEntry(t *testing.T) {
	m := map[string]json.RawMessage{"a": nil, "b": nil}
	if err := exactKeys("x", m, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := exactKeys("x", m, []string{"a"}); err == nil || !strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("err = %v", err)
	}
	if err := exactKeys("x", m, []string{"a", "b", "c"}); err == nil || !strings.Contains(err.Error(), "no \"c\"") {
		t.Fatalf("err = %v", err)
	}
	if r, c := lastHistoryEntry(&pinnedChatResponse{}); r != "" || c != "" {
		t.Fatalf("empty history -> %q %q", r, c)
	}
}

func TestCheckAccountChatSettingsRoundTrip(t *testing.T) {
	t.Run("passes", func(t *testing.T) {
		f := newJobFake()
		if err := newJobClient(t, f).checkAccountChatSettingsRoundTrip(); err != nil {
			t.Fatal(err)
		}
		if len(f.chats) != 0 {
			t.Fatal("scratch chat must be deleted")
		}
	})
	t.Run("PATCH that does not clear fails", func(t *testing.T) {
		f := newJobFake()
		f.keepSampling = true
		err := newJobClient(t, f).checkAccountChatSettingsRoundTrip()
		if err == nil || !strings.Contains(err.Error(), "must clear both") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCheckChatThinkingResult(t *testing.T) {
	t.Run("no thinking array: follow-up still checked, then skips with a clear reason", func(t *testing.T) {
		err := newJobClient(t, newJobFake()).checkChatThinkingResult()
		if !errors.Is(err, errSkip) || !strings.Contains(err.Error(), "returned no reasoning") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("no thinking array and a failing follow-up fails rather than skips", func(t *testing.T) {
		f := newJobFake()
		f.followUpFails = true
		err := newJobClient(t, f).checkChatThinkingResult()
		if err == nil || errors.Is(err, errSkip) || !strings.Contains(err.Error(), "follow-up turn") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("an empty follow-up answer fails", func(t *testing.T) {
		f := newJobFake()
		f.thinking = []map[string]any{{"round": 1, "text": "hmm"}}
		f.followUpEmpty = true
		err := newJobClient(t, f).checkChatThinkingResult()
		if err == nil || !strings.Contains(err.Error(), "follow-up turn got an empty answer") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("well-formed blocks pass", func(t *testing.T) {
		f := newJobFake()
		f.thinking = []map[string]any{{"round": 1, "text": "hmm"}, {"round": 3, "text": "ok"}}
		if err := newJobClient(t, f).checkChatThinkingResult(); err != nil {
			t.Fatal(err)
		}
	})
	checkChatThinkingResultInvalidBlockCases(t)
	t.Run("a model without the switch skips", func(t *testing.T) {
		f := newJobFake()
		f.noThinkingSwitch = true
		if err := newJobClient(t, f).checkChatThinkingResult(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	checkChatThinkingResultOptionsStatusCases(t)
	t.Run("a broken options body fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("not json")) }))
		defer srv.Close()
		if err := newClientFor(t, srv).checkChatThinkingResult(); err == nil || errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("an unreachable server fails", func(t *testing.T) {
		c := newJobClient(t, newJobFake())
		c.base = "http://127.0.0.1:1"
		if err := c.checkChatThinkingResult(); err == nil || errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a failing turn fails", func(t *testing.T) {
		f := newJobFake()
		f.jobError = true
		if err := newJobClient(t, f).checkChatThinkingResult(); err == nil {
			t.Fatal("want an error")
		}
	})
}

// checkChatThinkingResultInvalidBlockCases runs every malformed-thinking-block
// subtest of TestCheckChatThinkingResult (a bad round number, blank text, a
// thinking block leaking verbatim into the answer, and an empty answer).
// Extracted from TestCheckChatThinkingResult to keep its cognitive complexity
// down.
func checkChatThinkingResultInvalidBlockCases(t *testing.T) {
	t.Helper()
	for name, tc := range map[string]struct {
		f    func(*jobFake)
		want string
	}{
		"round zero":        {func(f *jobFake) { f.thinking = []map[string]any{{"round": 0, "text": "x"}} }, "round = 0"},
		"rounds not rising": {func(f *jobFake) { f.thinking = []map[string]any{{"round": 2, "text": "x"}, {"round": 2, "text": "y"}} }, "round = 2"},
		"blank text":        {func(f *jobFake) { f.thinking = []map[string]any{{"round": 1, "text": "  "}} }, "has no text"},
		"leaked into answer": {func(f *jobFake) {
			long := strings.Repeat("deep thought ", 5)
			f.answerOverride = "the answer is " + long
			f.thinking = []map[string]any{{"round": 1, "text": long}}
		}, "appears verbatim"},
		"empty answer": {func(f *jobFake) { f.noAnswer = true }, "empty answer"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newJobFake()
			tc.f(f)
			err := newJobClient(t, f).checkChatThinkingResult()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// checkChatThinkingResultOptionsStatusCases runs the GET /chat/options status
// subtests of TestCheckChatThinkingResult (503 skips, 500 fails). Extracted
// from TestCheckChatThinkingResult to keep its cognitive complexity down.
func checkChatThinkingResultOptionsStatusCases(t *testing.T) {
	t.Helper()
	for name, status := range map[string]int{"options 503 skips": 503, "options 500 fails": 500} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", status) }))
			defer srv.Close()
			err := newClientFor(t, srv).checkChatThinkingResult()
			if err == nil || errors.Is(err, errSkip) != (status == 503) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestCheckChatJobLivePartial(t *testing.T) {
	t.Run("passes", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls, f.livePartial = 1, true
		if err := newJobClient(t, f).checkChatJobLivePartial(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("finishes before any running poll: skips", func(t *testing.T) {
		if err := newJobClient(t, newJobFake()).checkChatJobLivePartial(); !errors.Is(err, errSkip) ||
			!strings.Contains(err.Error(), "finished before any running poll") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("running but never partial: skips", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls = 1
		err := newJobClient(t, f).checkChatJobLivePartial()
		if !errors.Is(err, errSkip) || !strings.Contains(err.Error(), "never showed partial") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("gpu skips", func(t *testing.T) {
		f := newJobFake()
		f.jobError, f.jobGPU = true, true
		if err := newJobClient(t, f).checkChatJobLivePartial(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("still running at the deadline fails", func(t *testing.T) {
		f := newJobFake()
		f.runningPolls = 1 << 30
		err := newJobClient(t, f).checkChatJobLivePartial()
		if err == nil || errors.Is(err, errSkip) || !strings.Contains(err.Error(), "still running after") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("503 skips", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = 503
		if err := newJobClient(t, f).checkChatJobLivePartial(); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestChatOnce_EmptyAnswerFlag: a done job whose result carries empty_answer
// true fails every chat check with the clearer retry message, while a plain
// empty answer (no flag) keeps each check's own "empty answer" error.
func TestChatOnce_EmptyAnswerFlag(t *testing.T) {
	f := newJobFake()
	f.noAnswer, f.emptyFlag = true, true
	err := newJobClient(t, f).checkPlainChat()
	if err == nil || !strings.Contains(err.Error(), "model returned an empty answer after a retry (empty_answer=true)") {
		t.Fatalf("err = %v", err)
	}
	f = newJobFake()
	f.noAnswer = true
	err = newJobClient(t, f).checkPlainChat()
	if err == nil || !strings.Contains(err.Error(), "got an empty answer") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckChatExtrasPersistAcrossReload(t *testing.T) {
	tools := []map[string]any{{"tool_name": "get_datetime", "output": "2026", "round": 1}}
	thinking := []map[string]any{{"round": 1, "text": "hmm"}, {"round": 2, "text": "ok"}}
	checkChatExtrasPersistAcrossReloadHappyCases(t, tools, thinking)
	checkChatExtrasPersistAcrossReloadFailureCases(t, tools)
	checkChatExtrasPersistAcrossReloadSkipCases(t)
}

// checkChatExtrasPersistAcrossReloadHappyCases runs the passing subtests of
// TestCheckChatExtrasPersistAcrossReload (full extras, and tool results
// alone). Extracted from TestCheckChatExtrasPersistAcrossReload to keep its
// cognitive complexity down.
func checkChatExtrasPersistAcrossReloadHappyCases(t *testing.T, tools, thinking []map[string]any) {
	t.Helper()
	t.Run("passes with tool results and thinking", func(t *testing.T) {
		f := newJobFake()
		f.toolResults, f.thinking = tools, thinking
		if err := newJobClient(t, f).checkChatExtrasPersistAcrossReload(); err != nil {
			t.Fatal(err)
		}
		if len(f.chats) != 0 {
			t.Fatal("the scratch pinned chat must be deleted afterwards")
		}
	})
	t.Run("passes with tool results only", func(t *testing.T) {
		f := newJobFake()
		f.toolResults = tools
		if err := newJobClient(t, f).checkChatExtrasPersistAcrossReload(); err != nil {
			t.Fatal(err)
		}
	})
}

// checkChatExtrasPersistAcrossReloadFailureCases runs the subtests proving
// every way a server can fail to preserve a turn's extras is caught (no tool
// call, dropped/wiped/stale tool_results or thinking, a failing follow-up).
// Extracted from TestCheckChatExtrasPersistAcrossReload to keep its
// cognitive complexity down.
func checkChatExtrasPersistAcrossReloadFailureCases(t *testing.T, tools []map[string]any) {
	t.Helper()
	run := func(f *jobFake) error { return newJobClient(t, f).checkChatExtrasPersistAcrossReload() }
	t.Run("no tool call fails", func(t *testing.T) {
		err := run(newJobFake())
		if err == nil || !strings.Contains(err.Error(), "datetime tool") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a server that does not save the extras fails", func(t *testing.T) {
		f := newJobFake()
		f.toolResults, f.dropExtras = tools, true
		err := run(f)
		if err == nil || !strings.Contains(err.Error(), "saved tool_results") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("missing thinking blocks fail", func(t *testing.T) {
		err := checkSavedExtras(map[string]any{"tool_results": []any{map[string]any{"tool_name": "get_datetime", "round": float64(1)}}}, []toolResult{{ToolName: "get_datetime", Round: 1}}, []thinkingBlock{{Round: 1, Text: "x"}})
		if err == nil || !strings.Contains(err.Error(), "thinking blocks") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a PATCH that wipes the extras fails", func(t *testing.T) {
		f := newJobFake()
		f.toolResults, f.patchDropsExtras = tools, true
		err := run(f)
		if err == nil || !strings.Contains(err.Error(), "resync") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a follow-up turn that wipes the extras fails", func(t *testing.T) {
		f := newJobFake()
		f.toolResults, f.postWipesExtras = tools, true
		err := run(f)
		if err == nil || !strings.Contains(err.Error(), "after the follow-up turn") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a failing follow-up turn fails", func(t *testing.T) {
		f := newJobFake()
		f.toolResults, f.followUpFails = tools, true
		err := run(f)
		if err == nil || !strings.Contains(err.Error(), "follow-up turn did not answer") {
			t.Fatalf("err = %v", err)
		}
	})
}

// checkChatExtrasPersistAcrossReloadSkipCases runs the subtests for a
// not-configured/GPU-unavailable backend (skip) versus a real job failure
// (fail). Extracted from TestCheckChatExtrasPersistAcrossReload to keep its
// cognitive complexity down.
func checkChatExtrasPersistAcrossReloadSkipCases(t *testing.T) {
	t.Helper()
	run := func(f *jobFake) error { return newJobClient(t, f).checkChatExtrasPersistAcrossReload() }
	t.Run("503 skips", func(t *testing.T) {
		f := newJobFake()
		f.postStatus = 503
		if err := run(f); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("gpu job error skips", func(t *testing.T) {
		f := newJobFake()
		f.jobError, f.jobGPU = true, true
		if err := run(f); !errors.Is(err, errSkip) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a failed job fails", func(t *testing.T) {
		f := newJobFake()
		f.jobError = true
		err := run(f)
		if err == nil || !strings.Contains(err.Error(), "end done") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCheckSavedExtras(t *testing.T) {
	stored := func(names ...string) map[string]any {
		var tr []any
		for _, n := range names {
			tr = append(tr, map[string]any{"tool_name": n, "round": float64(1)})
		}
		return map[string]any{"tool_results": tr}
	}
	if err := checkSavedExtras(stored("a"), []toolResult{{ToolName: "b"}}, nil); err == nil || !strings.Contains(err.Error(), "tool_name") {
		t.Errorf("wrong name: %v", err)
	}
	// More than 50 results: the newest 50 are saved.
	var many []toolResult
	var names []string
	for i := 0; i < 55; i++ {
		many = append(many, toolResult{ToolName: "t"})
		names = append(names, "t")
	}
	if err := checkSavedExtras(stored(names[:50]...), many, nil); err != nil {
		t.Errorf("cap: %v", err)
	}
	msg := stored("a")
	msg["thinking"] = []any{map[string]any{"round": float64(2), "text": "x"}}
	if err := checkSavedExtras(msg, []toolResult{{ToolName: "a"}}, []thinkingBlock{{Round: 1, Text: "x"}}); err == nil || !strings.Contains(err.Error(), "round") {
		t.Errorf("wrong round: %v", err)
	}
	msg["thinking"] = []any{map[string]any{"round": float64(1), "text": "  "}}
	if err := checkSavedExtras(msg, []toolResult{{ToolName: "a"}}, []thinkingBlock{{Round: 1, Text: "x"}}); err == nil || !strings.Contains(err.Error(), "no text") {
		t.Errorf("blank text: %v", err)
	}
	var blocks []thinkingBlock
	var stBlocks []any
	for i := 1; i <= 25; i++ {
		blocks = append(blocks, thinkingBlock{Round: i, Text: "x"})
		if i > 5 {
			stBlocks = append(stBlocks, map[string]any{"round": float64(i), "text": "x"})
		}
	}
	msg["thinking"] = stBlocks
	if err := checkSavedExtras(msg, []toolResult{{ToolName: "a"}}, blocks); err != nil {
		t.Errorf("thinking cap: %v", err)
	}
}
