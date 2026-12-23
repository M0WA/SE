package dockersandbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDockerRule tells TestHelperDockerProcess how to behave for one matched invocation of the
// fake "docker" binary newFakeDockerRunner builds -- see that function's own doc comment for why
// a real Docker daemon is never needed to exercise sandbox.go's actual argv/flag-assembly logic.
type fakeDockerRule struct {
	// Match is a substring looked for in the invocation's space-joined argv (e.g. "image
	// inspect", "volume create", or a marker unique to one of the two containers a single Run
	// call can spawn, like "pip install" vs. the code's own bare "python3 <path>" argv). Rules
	// are tried in order; the first whose Match is empty or contained in the joined argv wins.
	// An invocation matching no rule at all defaults to a clean, silent, zero-exit success (most
	// tests don't care about the bookkeeping calls -- "docker rm -f", "docker volume rm -f").
	Match    string
	ExitCode int
	Stdout   string
	Stderr   string
	// SleepMS, when non-zero, blocks this long before exiting -- long enough that a real, short
	// context.WithTimeout genuinely fires and kills this process via exec.CommandContext's own
	// cancellation, the same way a real stuck "docker run" would. Lets a timeout test exercise
	// the real context-cancellation code path, not a simulated TimedOut flag.
	SleepMS int
}

const (
	fakeDockerHelperEnv = "SE_FAKE_DOCKER_HELPER"
	fakeDockerRulesEnv  = "SE_FAKE_DOCKER_RULES"
	fakeDockerLogEnv    = "SE_FAKE_DOCKER_LOG"
)

// TestHelperDockerProcess is not a real test -- re-executed as a subprocess (via a tiny generated
// shell wrapper, see newFakeDockerRunner) by every fake-docker test in this package. Mirrors
// internal/adapters/mcpclient/client_test.go's own TestHelperMCPServer, which in turn mirrors
// os/exec's standard library "TestHelperProcess" pattern: the only realistic way to exercise code
// built around exec.Command without either a real external binary or a bespoke mocking
// abstraction. A normal `go test` run never sets fakeDockerHelperEnv, so this returns immediately
// and costs nothing.
func TestHelperDockerProcess(t *testing.T) {
	if os.Getenv(fakeDockerHelperEnv) != "1" {
		return
	}

	args := os.Args
	for len(args) > 0 {
		if args[0] == "--" {
			args = args[1:]
			break
		}
		args = args[1:]
	}

	if logPath := os.Getenv(fakeDockerLogEnv); logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			line, _ := json.Marshal(args)
			_, _ = f.Write(append(line, '\n'))
			_ = f.Close()
		}
	}

	var rules []fakeDockerRule
	_ = json.Unmarshal([]byte(os.Getenv(fakeDockerRulesEnv)), &rules)

	joined := strings.Join(args, " ")
	for _, rule := range rules {
		if rule.Match == "" || strings.Contains(joined, rule.Match) {
			if rule.SleepMS > 0 {
				time.Sleep(time.Duration(rule.SleepMS) * time.Millisecond)
			}
			os.Stdout.WriteString(rule.Stdout)
			os.Stderr.WriteString(rule.Stderr)
			os.Exit(rule.ExitCode)
		}
	}
	os.Exit(0)
}

// newFakeDockerRunner returns a Runner whose resolved "docker" binary (Runner.dockerBin, set
// directly here since this test file lives in package dockersandbox itself) is a tiny generated
// shell wrapper that re-execs this test binary into TestHelperDockerProcess above. Every
// invocation's argv is matched against rules (first match wins; see fakeDockerRule) to decide its
// exit code/stdout/stderr, and -- when logPath is non-empty -- appended to that file, one JSON
// array of args per line, in call order. That log is this seam's actual payoff: it lets a test
// assert on the real argv docker.go's Run/runContainer/provisionImage/ensureImage construct
// (flags, mounts, env, tmpfs size, network toggling, install-vs-run dispatch) without a real
// Docker daemon anywhere.
func newFakeDockerRunner(t *testing.T, limits Limits, rules []fakeDockerRule, logPath string) *Runner {
	t.Helper()
	rulesJSON, err := json.Marshal(rules)
	if err != nil {
		t.Fatalf("marshaling fake docker rules: %v", err)
	}
	t.Setenv(fakeDockerHelperEnv, "1")
	t.Setenv(fakeDockerRulesEnv, string(rulesJSON))
	t.Setenv(fakeDockerLogEnv, logPath)

	wrapper := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\nexec " + shellQuote(os.Args[0]) + " -test.run=TestHelperDockerProcess -- \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatalf("writing fake docker wrapper: %v", err)
	}

	r := New(limits)
	r.dockerOnce.Do(func() {}) // pre-fire: dockerPath must return wrapper, never run its own LookPath.
	r.dockerBin = wrapper
	return r
}

// shellQuote wraps s in single quotes for safe use inside the fake docker wrapper's "exec" line,
// escaping any embedded single quote the standard POSIX-sh way.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// readFakeDockerLog parses logPath (as written by TestHelperDockerProcess above) into one []string
// per logged invocation, in call order. A log that was never created (no invocation reached the
// fake docker at all) is reported as zero calls, not an error.
func readFakeDockerLog(t *testing.T, path string) [][]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("reading fake docker log: %v", err)
	}
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("parsing fake docker log line %q: %v", line, err)
		}
		calls = append(calls, args)
	}
	return calls
}

// callsContaining returns the joined-argv strings of every logged call whose joined argv contains
// substr -- a small helper so assertions below read as "the install call" or "the code call"
// instead of raw index arithmetic.
func callsContaining(calls [][]string, substr string) []string {
	var out []string
	for _, args := range calls {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, substr) {
			out = append(out, joined)
		}
	}
	return out
}
