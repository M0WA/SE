package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) (*RelayClient, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := NewRelayClient(RelayConfig{
		BaseURL:    srv.URL,
		ServerID:   "server-1",
		Token:      "secret-token",
		HTTPClient: srv.Client(),
	})
	return client, srv
}

func TestNewRelayClient_TrimsTrailingSlash(t *testing.T) {
	c := NewRelayClient(RelayConfig{BaseURL: "https://example.test/", ServerID: "s", Token: "t", HTTPClient: http.DefaultClient})
	if c.cfg.BaseURL != "https://example.test" {
		t.Errorf("BaseURL = %q", c.cfg.BaseURL)
	}
}

func TestNextJob_NoContent(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Path; got != "/mcp-relay/server-1/next-job" {
			t.Errorf("path = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret-token" {
			t.Errorf("Authorization = %q", got)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	job, err := client.NextJob(context.Background())
	if err != nil {
		t.Fatalf("NextJob: %v", err)
	}
	if job != nil {
		t.Errorf("expected nil job on 204, got %+v", job)
	}
}

func TestNextJob_OK(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(relayNextJobWire{JobID: "j1", ToolName: "run_shell", ArgumentsJSON: `{"command":"ls"}`})
	})

	job, err := client.NextJob(context.Background())
	if err != nil {
		t.Fatalf("NextJob: %v", err)
	}
	if job == nil || job.ID != "j1" || job.Tool != "run_shell" {
		t.Errorf("got job %+v", job)
	}
	if string(job.Args) != `{"command":"ls"}` {
		t.Errorf("Args = %s", job.Args)
	}
}

func TestNextJob_OK_EmptyArguments(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(relayNextJobWire{JobID: "j2", ToolName: "read_file"})
	})

	job, err := client.NextJob(context.Background())
	if err != nil {
		t.Fatalf("NextJob: %v", err)
	}
	if job == nil || string(job.Args) != "{}" {
		t.Errorf("got job %+v, want empty ArgumentsJSON to default to {}", job)
	}
}

func TestNextJob_UnexpectedStatus(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	})

	_, err := client.NextJob(context.Background())
	if err == nil {
		t.Fatal("expected error for unexpected status")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error = %v, want it to mention 500", err)
	}
}

func TestNextJob_BadJSON(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("not json"))
	})

	_, err := client.NextJob(context.Background())
	if err == nil {
		t.Fatal("expected error decoding invalid JSON")
	}
}

func TestNextJob_TransportError(t *testing.T) {
	client := NewRelayClient(RelayConfig{
		BaseURL:    "http://127.0.0.1:0", // nothing listens here
		ServerID:   "s",
		Token:      "t",
		HTTPClient: http.DefaultClient,
	})
	_, err := client.NextJob(context.Background())
	if err == nil {
		t.Fatal("expected transport error")
	}
}

func TestNextJob_BadRequestURL(t *testing.T) {
	client := NewRelayClient(RelayConfig{
		BaseURL:    "://not-a-url",
		ServerID:   "s",
		Token:      "t",
		HTTPClient: http.DefaultClient,
	})
	_, err := client.NextJob(context.Background())
	if err == nil {
		t.Fatal("expected error building request against an invalid URL")
	}
}

func TestPostResult_Success(t *testing.T) {
	var gotBody relayResultWire
	var gotAuth, gotPath string
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	})

	err := client.PostResult(context.Background(), JobResult{ID: "j1", Output: json.RawMessage(`{"ok":true}`)})
	if err != nil {
		t.Fatalf("PostResult: %v", err)
	}
	if gotPath != "/mcp-relay/server-1/jobs/j1/result" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer secret-token" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotBody.Output != `{"ok":true}` || gotBody.IsError {
		t.Errorf("posted body = %+v", gotBody)
	}
}

func TestPostResult_Error(t *testing.T) {
	var gotBody relayResultWire
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	})

	err := client.PostResult(context.Background(), JobResult{ID: "j1", Error: "boom"})
	if err != nil {
		t.Fatalf("PostResult: %v", err)
	}
	if gotBody.Output != "boom" || !gotBody.IsError {
		t.Errorf("posted body = %+v", gotBody)
	}
}

func TestPostResult_UnexpectedStatus(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	})
	err := client.PostResult(context.Background(), JobResult{ID: "j1"})
	if err == nil {
		t.Fatal("expected error for unexpected status")
	}
}

func TestPostResult_TransportError(t *testing.T) {
	client := NewRelayClient(RelayConfig{
		BaseURL:    "http://127.0.0.1:0",
		ServerID:   "s",
		Token:      "t",
		HTTPClient: http.DefaultClient,
	})
	err := client.PostResult(context.Background(), JobResult{ID: "j1"})
	if err == nil {
		t.Fatal("expected transport error")
	}
}

func TestPostResult_BadRequestURL(t *testing.T) {
	client := NewRelayClient(RelayConfig{
		BaseURL:    "://not-a-url",
		ServerID:   "s",
		Token:      "t",
		HTTPClient: http.DefaultClient,
	})
	err := client.PostResult(context.Background(), JobResult{ID: "j1"})
	if err == nil {
		t.Fatal("expected error building request against an invalid URL")
	}
}
