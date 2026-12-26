package restapi

import (
	"context"
	"errors"
	"sync"
	"time"
)

// relayBroker bridges mcp-relay's two sides: the chat-service/mcpclient-
// facing MCP handler (EnqueueJob + WaitResult, see mcp_relay.go's
// handleMCPRelay/buildRelayMCPServer) and the host-agent-facing long-poll
// endpoints (NextJob + SubmitResult, see handleMCPRelayNextJob/
// handleMCPRelayResult) -- in-memory/process-local, mutex-guarded, same
// style as chatJobStore: no new DB table, no persistence across a
// restart. An in-flight job simply times out on whichever side is still
// waiting if the process restarts mid-call, same as any other request
// losing its backend mid-flight.
type relayBroker struct {
	mu      sync.Mutex
	servers map[string]*relayServerState
}

// relayServerState is one serverID's broker state. queue is UNBUFFERED on
// purpose (see EnqueueJob): a send only succeeds once a host-agent is
// blocked inside NextJob waiting for one -- there is never a job
// queued-but-abandoned for a host that isn't actually there. EnqueueJob
// waits up to relayEnqueueGraceTimeout for that handoff rather than
// requiring it at the exact instant the call arrives: the host-agent's own
// poll loop (cmd/local-mcp-agent) re-issues NextJob immediately after each
// 204, but that re-issue is still a real HTTP round trip, not an
// instantaneous one -- a tool call landing in that ordinary gap used to
// fail outright with errRelayNoAgentConnected even though the agent was,
// in every practical sense, still connected.
type relayServerState struct {
	queue    chan *relayJob
	inFlight map[string]*relayJob
}

// relayJob is one tool call queued for a host-agent to execute.
type relayJob struct {
	id, serverID, toolName, argumentsJSON string
	resultCh                              chan relayJobResult // buffered 1
}

type relayJobResult struct {
	output  string
	isError bool
}

func newRelayBroker() *relayBroker {
	return &relayBroker{servers: map[string]*relayServerState{}}
}

func (b *relayBroker) stateFor(serverID string) *relayServerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.servers[serverID]
	if !ok {
		st = &relayServerState{queue: make(chan *relayJob), inFlight: map[string]*relayJob{}}
		b.servers[serverID] = st
	}
	return st
}

// errRelayNoAgentConnected is EnqueueJob's "no host showed up within the
// grace period" error: no host was long-polling NextJob for this serverID
// by the time relayEnqueueGraceTimeout elapsed, so there's no point waiting
// the full tool-call timeout out before reporting that.
var errRelayNoAgentConnected = errors.New("no agent is currently connected for this server")

// EnqueueJob queues one tool call for serverID's host-agent. Succeeds as
// soon as a host is blocked in NextJob (see relayServerState.queue's own
// doc comment on why this isn't required to be the exact instant this is
// called); otherwise returns errRelayNoAgentConnected once
// relayEnqueueGraceTimeout elapses with nobody listening, rather than
// queuing something that may never be picked up.
func (b *relayBroker) EnqueueJob(serverID, toolName, argumentsJSON string) (*relayJob, error) {
	st := b.stateFor(serverID)
	job := &relayJob{id: randomToken(), serverID: serverID, toolName: toolName, argumentsJSON: argumentsJSON, resultCh: make(chan relayJobResult, 1)}
	select {
	case st.queue <- job:
		b.mu.Lock()
		st.inFlight[job.id] = job
		b.mu.Unlock()
		return job, nil
	case <-time.After(relayEnqueueGraceTimeout):
		return nil, errRelayNoAgentConnected
	}
}

// NextJob blocks until a job is enqueued for serverID or ctx ends
// (bounded by the caller -- see relayNextJobTimeout), reporting ok=false
// on timeout/cancellation so the host-agent's long-poll loop just retries.
func (b *relayBroker) NextJob(ctx context.Context, serverID string) (*relayJob, bool) {
	st := b.stateFor(serverID)
	select {
	case job := <-st.queue:
		return job, true
	case <-ctx.Done():
		return nil, false
	}
}

// SubmitResult delivers a host-agent's result for (serverID, jobID) to
// whichever goroutine is waiting in WaitResult, removing it from
// inFlight. Reports false for an unknown (already-delivered, already
// timed-out, or never-existed) pair -- harmless either way: the
// host-agent has nothing useful to retry here, the job it was executing
// is simply gone from this side already.
func (b *relayBroker) SubmitResult(serverID, jobID, output string, isError bool) bool {
	b.mu.Lock()
	st, ok := b.servers[serverID]
	var job *relayJob
	if ok {
		job, ok = st.inFlight[jobID]
		if ok {
			delete(st.inFlight, jobID)
		}
	}
	b.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case job.resultCh <- relayJobResult{output: output, isError: isError}:
	default:
	}
	return true
}

// WaitResult blocks for job's result until ctx ends (bounded by the
// caller -- see relayToolCallTimeout). timedOut=true on expiry, having
// already removed job from inFlight so a late, racing SubmitResult is
// harmlessly dropped instead of leaking memory forever.
func (b *relayBroker) WaitResult(ctx context.Context, job *relayJob) (output string, isError, timedOut bool) {
	select {
	case r := <-job.resultCh:
		return r.output, r.isError, false
	case <-ctx.Done():
		b.mu.Lock()
		if st, ok := b.servers[job.serverID]; ok {
			delete(st.inFlight, job.id)
		}
		b.mu.Unlock()
		return "", false, true
	}
}
