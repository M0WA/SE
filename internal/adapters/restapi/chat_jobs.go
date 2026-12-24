package restapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Chat jobs: POST /chat no longer holds its HTTP request open for a whole
// turn. It creates a job here, answers 202 at once, and the turn runs on a
// detached context (never the request's -- see runChatJob) while the page
// polls GET /chat/jobs/{id}. A phone that drops the connection for a few
// seconds, or reloads, therefore loses nothing.
//
// The store is in-memory and process-local (like fileTokenStore/
// agentTokenStore): a cmd/search restart drops every job (the page then sees
// 404 and says so), and a multi-instance search deployment would need sticky
// routing or a shared store -- only one search-server exists today. There is
// no background goroutine: expired jobs are swept on every access, so an idle
// server holds its last finished jobs (bounded by the caps below) until the
// next request.
const (
	// chatJobTTL is how long a FINISHED job (and its answer) stays pollable.
	chatJobTTL = 30 * time.Minute
	// chatJobMaxRuntime is the hard cap for one whole turn (all tool rounds
	// and completions). It equals fileTokenTTL: the per-turn file token
	// minted when the job starts would not outlive a longer turn
	// (agentTokenTTL is 15m). Previously nginx cut a turn off at 300 s.
	chatJobMaxRuntime = 10 * time.Minute
	// chatJobStuckGrace is how long past chatJobMaxRuntime a still-"running"
	// job is believed before the sweep force-finishes it (a goroutine that
	// ignored its context), so it cannot hold a running slot forever.
	chatJobStuckGrace = time.Minute

	chatJobsMaxRunningPerUser  = 3
	chatJobsMaxRunningGlobal   = 32
	chatJobsMaxFinishedPerUser = 20
	// chatJobsMaxTotal bounds the whole store; the oldest FINISHED jobs are
	// evicted first, running jobs never are.
	chatJobsMaxTotal = 500
)

// Job states, as they appear in the GET /chat/jobs/{id} "status" field.
const (
	chatJobRunning   = "running"
	chatJobDone      = "done"
	chatJobError     = "error"
	chatJobCancelled = "cancelled"
)

// Admission errors returned by chatJobStore.create. errChatJobChatBusy is
// carried inside a *chatBusyError so the 409 can name the running job.
var (
	errChatJobUserBusy   = errors.New("too many chat turns in progress (max 3 per user); wait for one to finish or stop it")
	errChatJobGlobalBusy = errors.New("the server is busy with other chat turns; try again shortly")
)

// chatBusyError reports that the owner already has a running job for the
// same pinned chat.
type chatBusyError struct{ jobID string }

func (e *chatBusyError) Error() string { return "a chat turn is already running for this chat" }

// chatJobFailure is a finished-with-error job's outcome: the HTTP-status
// equivalent plus the body fields (always "error", plus the gpu_mode_unavailable
// extras where relevant) merged into the poll response.
type chatJobFailure struct {
	statusCode int
	fields     map[string]any
}

// chatJob is one turn. All fields except the immutable ones (id, owner,
// chatID, requestID, startedAt, ctx, cancel) are guarded by chatJobStore.mu.
type chatJob struct {
	id, owner, chatID, requestID string
	startedAt                    time.Time
	// ctx is the turn's detached, deadline-bound context; cancel releases it.
	ctx    context.Context
	cancel context.CancelFunc

	status          string
	finishedAt      time.Time
	cancelRequested bool
	result          *chatResponse
	fail            *chatJobFailure
	// partial is the most recent in-progress snapshot of tool results/
	// thinking/token usage (see setPartial), set while the job is still
	// running so a poll can show them as they happen instead of only once
	// the job reaches a terminal state. Left nil until the turn's first
	// progress callback fires.
	partial *chatResponse
	// pendingApproval, when non-nil, is a tool call currently awaiting an
	// explicit approve/deny decision (see application.ChatOptions.
	// OnApprovalNeeded and setPendingApproval) -- at most one at a time,
	// since runToolCalls runs each turn's calls one at a time in order,
	// never concurrently.
	pendingApproval *pendingApproval
}

// pendingApproval is one tool call blocked on a human decision.
// decision is buffered 1: whichever of a POST /chat/jobs/{id}/approve
// call or runChatJob's own timeout fires first sends to (or just gives up
// on) it without the other blocking.
type pendingApproval struct {
	serverName, toolName, description string
	decision                          chan bool
}

// chatJobView is an immutable snapshot of a chatJob, safe to use without the
// store lock (result and fail are never mutated once set).
type chatJobView struct {
	id, chatID, status string
	startedAt          time.Time
	finishedAt         time.Time
	result             *chatResponse
	fail               *chatJobFailure
	// partial mirrors chatJob.partial -- see its own doc comment.
	partial *chatResponse
	// pendingApproval mirrors chatJob.pendingApproval -- see its own doc
	// comment. A snapshot pointer like result/fail/partial: the struct it
	// points to is never mutated after creation (resolving it replaces
	// chatJob.pendingApproval with nil instead), so sharing the pointer
	// with a caller holding no lock is safe.
	pendingApproval *pendingApproval
	now             time.Time
}

func (j *chatJob) view(now time.Time) chatJobView {
	return chatJobView{
		id: j.id, chatID: j.chatID, status: j.status, startedAt: j.startedAt, finishedAt: j.finishedAt,
		result: j.result, fail: j.fail, partial: j.partial, pendingApproval: j.pendingApproval, now: now,
	}
}

// chatJobOutcome is what finish records.
type chatJobOutcome struct {
	status string
	result *chatResponse
	fail   *chatJobFailure
}

type chatJobStore struct {
	mu   sync.Mutex
	jobs map[string]*chatJob
	// byRequest indexes (owner, request_id) -> job id for POST de-duplication.
	byRequest map[string]string
	now       func() time.Time
}

func newChatJobStore() *chatJobStore {
	return &chatJobStore{jobs: make(map[string]*chatJob), byRequest: make(map[string]string), now: time.Now}
}

func requestKey(owner, requestID string) string { return owner + "\x00" + requestID }

// removeLocked deletes j from both indexes and releases its context.
func (s *chatJobStore) removeLocked(j *chatJob) {
	delete(s.jobs, j.id)
	if j.requestID != "" {
		delete(s.byRequest, requestKey(j.owner, j.requestID))
	}
	j.cancel()
}

// finishLocked moves a running job to a terminal state; a no-op on one that
// already is (so a DELETE-then-Chat-returns can never flip cancelled to done).
func (s *chatJobStore) finishLocked(j *chatJob, o chatJobOutcome, now time.Time) bool {
	if j.status != chatJobRunning {
		return false
	}
	j.status, j.result, j.fail, j.finishedAt = o.status, o.result, o.fail, now
	j.cancel()
	return true
}

// expireAndFinishStuckLocked force-finishes any running job stuck past
// chatJobMaxRuntime+chatJobStuckGrace and removes any finished job past
// chatJobTTL, returning the survivors grouped by owner -- extracted out of
// sweepLocked to keep that function's own cognitive complexity down.
func (s *chatJobStore) expireAndFinishStuckLocked(now time.Time) map[string][]*chatJob {
	finishedByOwner := make(map[string][]*chatJob)
	for _, j := range s.jobs {
		if j.status == chatJobRunning {
			if now.Sub(j.startedAt) > chatJobMaxRuntime+chatJobStuckGrace {
				s.finishLocked(j, chatJobOutcome{status: chatJobError, fail: chatJobTimeoutFailure()}, now)
			}
			continue
		}
		if now.Sub(j.finishedAt) > chatJobTTL {
			s.removeLocked(j)
			continue
		}
		finishedByOwner[j.owner] = append(finishedByOwner[j.owner], j)
	}
	return finishedByOwner
}

// enforcePerOwnerFinishedCapLocked removes a finished owner's oldest jobs
// past chatJobsMaxFinishedPerUser -- extracted out of sweepLocked.
func (s *chatJobStore) enforcePerOwnerFinishedCapLocked(finishedByOwner map[string][]*chatJob) {
	for _, own := range finishedByOwner {
		sortOldestFirst(own)
		for len(own) > chatJobsMaxFinishedPerUser {
			s.removeLocked(own[0])
			own = own[1:]
		}
	}
}

// sweepLocked drops expired finished jobs, force-finishes stuck running ones,
// then enforces the per-owner finished cap and the total cap (oldest finished
// first). Called on every create/get/list.
func (s *chatJobStore) sweepLocked(now time.Time) {
	finishedByOwner := s.expireAndFinishStuckLocked(now)
	s.enforcePerOwnerFinishedCapLocked(finishedByOwner)
	if len(s.jobs) <= chatJobsMaxTotal {
		return
	}
	var finished []*chatJob
	for _, j := range s.jobs {
		if j.status != chatJobRunning {
			finished = append(finished, j)
		}
	}
	sortOldestFirst(finished)
	for _, j := range finished {
		if len(s.jobs) <= chatJobsMaxTotal {
			break
		}
		s.removeLocked(j)
	}
}

func sortOldestFirst(jobs []*chatJob) {
	sort.Slice(jobs, func(a, b int) bool {
		if !jobs[a].finishedAt.Equal(jobs[b].finishedAt) {
			return jobs[a].finishedAt.Before(jobs[b].finishedAt)
		}
		return jobs[a].startedAt.Before(jobs[b].startedAt)
	})
}

// create admits a new running job for owner (chatID is "" unless the turn
// belongs to one of the owner's pinned chats). When requestID is non-empty
// and owner already created a job with it (still in the store), that job is
// returned with isNew=false instead. Errors: *chatBusyError (same owner,
// same chatID already running), errChatJobUserBusy, errChatJobGlobalBusy.
// The job's context is detached from any request: it is bound only by
// chatJobMaxRuntime and the job's own cancel.
// checkAdmissionLocked reports why a new job for (owner, chatID) can't be
// admitted right now (nil means it can): the same owner+chatID already has
// a running job, or either the per-owner or the global running-job cap is
// already at its limit. Extracted out of create to keep that function's
// own cognitive complexity down.
func (s *chatJobStore) checkAdmissionLocked(owner, chatID string) error {
	runningForOwner, running := 0, 0
	for _, j := range s.jobs {
		if j.status != chatJobRunning {
			continue
		}
		running++
		if j.owner == owner {
			runningForOwner++
			if chatID != "" && j.chatID == chatID {
				return &chatBusyError{jobID: j.id}
			}
		}
	}
	if runningForOwner >= chatJobsMaxRunningPerUser {
		return errChatJobUserBusy
	}
	if running >= chatJobsMaxRunningGlobal {
		return errChatJobGlobalBusy
	}
	return nil
}

func (s *chatJobStore) create(owner, chatID, requestID string) (job *chatJob, isNew bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	if requestID != "" {
		if id, ok := s.byRequest[requestKey(owner, requestID)]; ok {
			if j, ok := s.jobs[id]; ok {
				return j, false, nil
			}
		}
	}
	if err := s.checkAdmissionLocked(owner, chatID); err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatJobMaxRuntime)
	j := &chatJob{
		id: randomToken(), owner: owner, chatID: chatID, requestID: requestID,
		startedAt: now, ctx: ctx, cancel: cancel, status: chatJobRunning,
	}
	s.jobs[j.id] = j
	if requestID != "" {
		s.byRequest[requestKey(owner, requestID)] = j.id
	}
	return j, true, nil
}

// get returns owner's job id; a foreign, unknown or expired id is not found.
func (s *chatJobStore) get(owner, id string) (chatJobView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	j, ok := s.jobs[id]
	if !ok || j.owner != owner {
		return chatJobView{}, false
	}
	return j.view(now), true
}

// list returns owner's jobs still in the store, newest first, optionally
// restricted to one chatID.
func (s *chatJobStore) list(owner, chatID string) []chatJobView {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	var jobs []*chatJob
	for _, j := range s.jobs {
		if j.owner == owner && (chatID == "" || j.chatID == chatID) {
			jobs = append(jobs, j)
		}
	}
	sort.Slice(jobs, func(a, b int) bool { return jobs[a].startedAt.After(jobs[b].startedAt) })
	out := make([]chatJobView, len(jobs))
	for i, j := range jobs {
		out[i] = j.view(now)
	}
	return out
}

// requestCancel cancels owner's running job: it is marked cancelled at once
// (so a poll right after the DELETE already sees it) and its context is
// cancelled, which aborts the upstream completion and kills stdio MCP
// servers. An already-finished job is returned unchanged (idempotent).
func (s *chatJobStore) requestCancel(owner, id string) (chatJobView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	j, ok := s.jobs[id]
	if !ok || j.owner != owner {
		return chatJobView{}, false
	}
	if j.status == chatJobRunning {
		j.cancelRequested = true
		s.finishLocked(j, chatJobOutcome{status: chatJobCancelled}, now)
	}
	return j.view(now), true
}

// finish records o for j unless j already reached a terminal state; it
// reports whether this call was the one that finished it.
func (s *chatJobStore) finish(j *chatJob, o chatJobOutcome) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishLocked(j, o, s.now())
}

// setPartial records an in-progress snapshot of j's tool results/thinking/
// token usage so far, so a concurrent poll can render them while the turn is
// still running. A no-op once j has reached a terminal state (same
// still-running guard as finishLocked, just without flipping the status) --
// a late progress callback racing a cancel/finish must never resurrect a
// job's displayed state after it's done.
func (s *chatJobStore) setPartial(j *chatJob, partial *chatResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.status == chatJobRunning {
		j.partial = partial
	}
}

// setPendingApproval records a new pending approval on j and returns it, or
// nil if j has already reached a terminal state (same still-running guard
// as setPartial) -- a job that finished/was cancelled in the gap between
// the tool-calling loop checking and this call has nothing left to approve
// into. The caller (runChatJob's OnApprovalNeeded closure) blocks on the
// returned value's decision channel.
func (s *chatJobStore) setPendingApproval(j *chatJob, serverName, toolName, description string) *pendingApproval {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.status != chatJobRunning {
		return nil
	}
	p := &pendingApproval{serverName: serverName, toolName: toolName, description: description, decision: make(chan bool, 1)}
	j.pendingApproval = p
	return p
}

// clearPendingApproval drops j's current pending approval unconditionally
// -- called by runChatJob once it stops waiting on it for any reason
// (resolved, timed out, or the turn's own context ended), so a later poll
// or approve attempt never sees a stale one. A no-op if there is none.
func (s *chatJobStore) clearPendingApproval(j *chatJob) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.pendingApproval = nil
}

// resolvePendingApproval delivers approved to owner's job id's current
// pending approval and clears it. found is false for an unknown/foreign/
// expired id (-> 404 at the HTTP layer); resolved is false when the job
// exists but has no pending approval right now -- already resolved, timed
// out, or there never was one (-> 409). The non-blocking send tolerates a
// racing timeout in runChatJob that already stopped listening.
func (s *chatJobStore) resolvePendingApproval(owner, id string, approved bool) (resolved, found bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	j, ok := s.jobs[id]
	if !ok || j.owner != owner {
		return false, false
	}
	if j.pendingApproval == nil {
		return false, true
	}
	select {
	case j.pendingApproval.decision <- approved:
	default:
	}
	j.pendingApproval = nil
	return true, true
}

// cancelWasRequested reports whether DELETE cancelled j.
func (s *chatJobStore) cancelWasRequested(j *chatJob) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return j.cancelRequested
}

// isRunning reports whether j has not reached a terminal state.
func (s *chatJobStore) isRunning(j *chatJob) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return j.status == chatJobRunning
}

func chatJobTimeoutFailure() *chatJobFailure {
	return &chatJobFailure{statusCode: http.StatusGatewayTimeout, fields: map[string]any{"error": "chat turn exceeded the maximum run time"}}
}
