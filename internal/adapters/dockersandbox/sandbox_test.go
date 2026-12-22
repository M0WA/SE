package dockersandbox

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// requireDockerTests skips real-Docker-dependent tests unless
// SE_DOCKER_TESTS=1 is set (same convention as browserfetcher's
// requireBrowserTests) -- these spawn real containers, and not every
// dev/CI environment has a usable Docker daemon.
func requireDockerTests(t *testing.T) {
	t.Helper()
	if os.Getenv("SE_DOCKER_TESTS") == "" {
		t.Skip("skipping: set SE_DOCKER_TESTS=1 to run real-Docker sandbox tests (pulls python:3-slim/golang:1-alpine on first run)")
	}
}

func TestRun_Python_CapturesStdoutAndStderr(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code:     "import sys\nprint('out line')\nprint('err line', file=sys.stderr)\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("expected a clean exit, got %+v", res)
	}
	if strings.TrimSpace(res.Stdout) != "out line" {
		t.Errorf("expected stdout %q, got %q", "out line", res.Stdout)
	}
	if strings.TrimSpace(res.Stderr) != "err line" {
		t.Errorf("expected stderr %q, got %q", "err line", res.Stderr)
	}
}

func TestRun_Python_NonZeroExitCodeSurfaced(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "import sys\nsys.exit(7)\n"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 7 {
		t.Errorf("expected exit code 7, got %+v", res)
	}
}

func TestRun_Go_CapturesStdout(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	code := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello from go\")\n}\n"
	res, err := r.Run(context.Background(), RunOptions{Language: Go, Code: code})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("expected a clean exit, got %+v", res)
	}
	if strings.TrimSpace(res.Stdout) != "hello from go" {
		t.Errorf("expected stdout %q, got %q", "hello from go", res.Stdout)
	}
}

// TestRun_MissingImageIsPulledWithoutContaminatingOutput regression-tests a
// real CI bug: without ensureImage, `docker run` auto-pulls a missing image
// and its progress log leaks into stderr, and pull time eats into
// Limits.Timeout -- reproduced by force-removing the image first.
func TestRun_MissingImageIsPulledWithoutContaminatingOutput(t *testing.T) {
	requireDockerTests(t)
	const image = "python:3-slim"
	if err := exec.Command("docker", "rmi", "-f", image).Run(); err != nil {
		t.Logf("docker rmi %s (best-effort, ignoring result): %v", image, err)
	}
	r := New(Limits{Timeout: 30 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "print('out line')"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.TimedOut {
		t.Fatalf("expected the pull to be covered by imagePullTimeout, not Limits.Timeout, got %+v", res)
	}
	if strings.TrimSpace(res.Stdout) != "out line" {
		t.Errorf("expected stdout %q, got %q", "out line", res.Stdout)
	}
	if res.Stderr != "" {
		t.Errorf("expected no pull-progress noise in stderr, got %q", res.Stderr)
	}
}

func TestRun_NetworkDisallowedByDefault(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code: "import urllib.request\ntry:\n" +
			"    urllib.request.urlopen('http://example.com', timeout=3)\n" +
			"    print('reached network')\n" +
			"except Exception:\n" +
			"    print('blocked')\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(res.Stdout) != "blocked" {
		t.Errorf("expected network access to be blocked by default, got %+v", res)
	}
}

func TestRun_NetworkAllowedWhenRequested(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true,
		Code: "import urllib.request\n" +
			"r = urllib.request.urlopen('http://example.com', timeout=5)\n" +
			"print('status', r.status)\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Stdout, "status 200") {
		t.Errorf("expected a successful network fetch with Network:true, got %+v", res)
	}
}

// TestRun_PythonPackagesInstalledWhenNetworkEnabled proves
// RunOptions.Packages reaches a real "pip install --target=..." and the
// package is importable via PYTHONPATH -- "six" is tiny and dependency-free.
func TestRun_PythonPackagesInstalledWhenNetworkEnabled(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 30 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, Packages: []string{"six"},
		Code: "import six\nprint('six version', six.__version__)\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "six version") {
		t.Errorf("expected six installed and importable, got %+v", res)
	}
}

// TestRun_PackagesIgnoredWithoutNetwork proves Packages has no effect (no
// install attempted) when Network is false -- mirrors DNS/HostNetwork's
// own "meaningless without Network" convention.
func TestRun_PackagesIgnoredWithoutNetwork(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Packages: []string{"six"},
		Code: "import six\nprint('should not get here')\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode == 0 || !strings.Contains(res.Stderr, "ModuleNotFoundError") {
		t.Errorf("expected six NOT installed (no network), got %+v", res)
	}
}

// TestRun_GoModulesInstalledWhenNetworkEnabled proves RunOptions.Packages
// for Go reaches a real "go get" (against a throwaway go.mod) before "go
// run" -- rsc.io/quote is Go's own small, stable canonical test module.
func TestRun_GoModulesInstalledWhenNetworkEnabled(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Go, Network: true, Packages: []string{"rsc.io/quote"},
		Code: `package main

import (
	"fmt"
	"rsc.io/quote"
)

func main() { fmt.Println(quote.Hello()) }
`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || res.Stdout == "" {
		t.Errorf("expected rsc.io/quote fetched and its Hello() printed, got %+v", res)
	}
}

// TestRun_SystemPackagesInstalledOnDebianImage proves SystemPackages reaches a real apt-get
// install on Python's Debian-based image, and that the resulting binary is actually runnable
// (on PATH, not just "installed" in some inert sense) -- jq is a small, fast-installing real
// apt package, not present in python:3-slim by default.
func TestRun_SystemPackagesInstalledOnDebianImage(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, SystemPackages: []string{"jq"},
		Code: `import subprocess
print(subprocess.run(["jq", "--version"], capture_output=True, text=True).stdout.strip())
`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "jq-") {
		t.Errorf("expected jq installed and runnable, got %+v", res)
	}
}

// TestRun_SystemPackagesInstalledOnAlpineImage proves the same for Go's Alpine-based image via
// apk -- a different package manager and base image entirely, so this isn't redundant with the
// Debian/apt test above.
func TestRun_SystemPackagesInstalledOnAlpineImage(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Go, Network: true, SystemPackages: []string{"jq"},
		Code: `package main

import (
	"fmt"
	"os/exec"
)

func main() {
	out, err := exec.Command("jq", "--version").CombinedOutput()
	if err != nil {
		panic(err)
	}
	fmt.Print(string(out))
}
`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "jq-") {
		t.Errorf("expected jq installed and runnable, got %+v", res)
	}
}

// TestRun_SystemPackagesIgnoredWithoutNetwork mirrors Packages' own "meaningless without
// Network" convention -- no apt-get/apk attempt at all, so the binary is simply never there.
func TestRun_SystemPackagesIgnoredWithoutNetwork(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, SystemPackages: []string{"jq"},
		Code: `import subprocess
print(subprocess.run(["jq", "--version"], capture_output=True, text=True))
`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode == 0 {
		t.Errorf("expected jq NOT installed (no network), got %+v", res)
	}
}

// TestRun_SystemPackagesCodeContainerStaysReadOnly proves the two-phase design's whole point:
// the writable root filesystem apt/apk need only ever applies to provisionImage's own separate,
// short-lived container (never running opts.Code) -- by the time opts.Code actually runs, it's
// in a fresh container from the committed image under the sandbox's completely normal lockdown,
// same as TestRun_ReadOnlyRootFilesystem below asserts for an ordinary run with no
// SystemPackages at all. Installing system packages must never loosen the container the
// untrusted code itself runs in.
func TestRun_SystemPackagesCodeContainerStaysReadOnly(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, SystemPackages: []string{"jq"},
		Code: `open("/usr/write-test", "w").write("ok")
print("wrote to /usr")
`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode == 0 || !strings.Contains(res.Stderr, "Read-only file system") {
		t.Errorf("expected the code-execution container to still be read-only even after installing system packages, got %+v", res)
	}
}

// TestRun_SystemPackagesInstallFailureIsOrdinaryResultNotError proves an unknown package name
// surfaces as ordinary Result information (same as opts.Code itself exiting non-zero), not a Go
// error -- opts.Code never even runs in that case.
func TestRun_SystemPackagesInstallFailureIsOrdinaryResultNotError(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, SystemPackages: []string{"this-package-definitely-does-not-exist-xyz"},
		Code: "print('should never get here')\n",
	})
	if err != nil {
		t.Fatalf("unexpected error (expected an ordinary non-zero Result instead): %v", err)
	}
	if res.ExitCode == 0 || strings.Contains(res.Stdout, "should never get here") {
		t.Errorf("expected the install failure to be reported and opts.Code never run, got %+v", res)
	}
}

// TestRun_CustomDNSServerAppliedToContainer proves Limits.DNS reaches the
// container as a real --dns flag, read back via /etc/resolv.conf from
// inside the sandbox.
func TestRun_CustomDNSServerAppliedToContainer(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{DNS: []string{"8.8.8.8", "1.1.1.1"}})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true,
		Code: "print(open('/etc/resolv.conf').read())",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Stdout, "8.8.8.8") || !strings.Contains(res.Stdout, "1.1.1.1") {
		t.Errorf("expected both configured DNS servers in /etc/resolv.conf, got %+v", res)
	}
}

// TestRun_HostNetworkSharesHostsNetworkNamespace proves Limits.HostNetwork
// reaches the container as a real --network host flag. Deliberately does
// NOT assert on /etc/resolv.conf content -- that turned out to be a Docker
// version/daemon-config-dependent behavior, not a stable contract (this
// environment's default bridge already forwards real upstream DNS with no
// 127.0.0.11 indirection). Instead asserts what --network host actually
// means: the container shares the host's network namespace, seeing every
// real host interface -- strictly more than a bridge container's fixed two
// (loopback + one veth pair).
func TestRun_HostNetworkSharesHostsNetworkNamespace(t *testing.T) {
	requireDockerTests(t)
	countInterfaces := "import socket\nprint(len(socket.if_nameindex()))"

	bridge := New(Limits{})
	bridgeRes, err := bridge.Run(context.Background(), RunOptions{Language: Python, Network: true, Code: countInterfaces})
	if err != nil {
		t.Fatalf("unexpected error (bridge): %v", err)
	}
	bridgeCount, err := strconv.Atoi(strings.TrimSpace(bridgeRes.Stdout))
	if err != nil {
		t.Fatalf("parsing bridge interface count from %+v: %v", bridgeRes, err)
	}

	host := New(Limits{HostNetwork: true})
	hostRes, err := host.Run(context.Background(), RunOptions{Language: Python, Network: true, Code: countInterfaces})
	if err != nil {
		t.Fatalf("unexpected error (host): %v", err)
	}
	hostCount, err := strconv.Atoi(strings.TrimSpace(hostRes.Stdout))
	if err != nil {
		t.Fatalf("parsing host interface count from %+v: %v", hostRes, err)
	}

	if hostCount <= bridgeCount {
		t.Errorf("expected --network host to see strictly more network interfaces than the isolated bridge network (loopback + this host's own real interfaces vs. just loopback + one veth pair), got host=%d bridge=%d", hostCount, bridgeCount)
	}
}

// TestRun_HostNetworkAllowsRealFetch proves a --network host container
// still reaches the internet, same bar as bridge networking.
func TestRun_HostNetworkAllowsRealFetch(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{HostNetwork: true})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true,
		Code: "import urllib.request\n" +
			"r = urllib.request.urlopen('http://example.com', timeout=5)\n" +
			"print('status', r.status)\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Stdout, "status 200") {
		t.Errorf("expected a successful network fetch with HostNetwork:true, got %+v", res)
	}
}

func TestRun_ReadOnlyRootFilesystem(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code:     "open('/etc/should-not-write', 'w').write('x')\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode == 0 {
		t.Fatalf("expected writing outside /tmp to fail under a read-only root, got %+v", res)
	}
	if !strings.Contains(res.Stderr, "Read-only file system") {
		t.Errorf("expected a read-only-filesystem error, got %+v", res)
	}
}

func TestRun_TmpIsWritable(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code:     "open('/tmp/scratch', 'w').write('ok')\nprint(open('/tmp/scratch').read())\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(res.Stdout) != "ok" {
		t.Errorf("expected /tmp to be writable, got %+v", res)
	}
}

func TestRun_TimesOutAndReportsTimedOut(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 2 * time.Second})
	start := time.Now()
	res, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "import time\ntime.sleep(30)\n"})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("expected TimedOut, got %+v", res)
	}
	if elapsed > 10*time.Second {
		t.Errorf("expected the 2s Limits.Timeout to fire well before 10s, took %v", elapsed)
	}
}

func TestRun_TimeoutCleansUpTheContainer(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 1 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "import time\ntime.sleep(30)\n"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("expected TimedOut, got %+v", res)
	}
	// A timed-out container must not linger: killing the `docker run` CLI
	// process does NOT by itself stop the container (see Run's own comment).
	out, err := exec.Command("docker", "ps", "-a", "--filter", "name=se-sandbox-", "--format", "{{.Names}}").CombinedOutput()
	if err != nil {
		t.Fatalf("listing containers: %v: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("expected no lingering se-sandbox-* containers after a timeout, found: %s", out)
	}
}

func TestRun_CustomMemoryLimitEnforced(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Memory: "32m"})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code:     "x = bytearray(200*1024*1024)\nprint('allocated')\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode == 0 {
		t.Errorf("expected a 200MB allocation to be OOM-killed under a 32m limit, got %+v", res)
	}
}

func TestRun_CustomPidsLimitEnforced(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{PidsLimit: "4"})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code: "import subprocess\n" +
			"for i in range(50):\n" +
			"    subprocess.Popen(['sleep', '5'])\n" +
			"print('spawned all (bug: pids-limit not enforced!)')\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(res.Stdout, "spawned all") {
		t.Errorf("expected forking 50 processes to be blocked under a pids-limit of 4, got %+v", res)
	}
}

func TestRun_OutputTruncatedPastMaxOutputBytes(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code:     "print('x' * 200000)\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasSuffix(res.Stdout, "... (truncated)") {
		t.Errorf("expected truncated output to end with the truncation marker, got last 50 chars: %q", lastN(res.Stdout, 50))
	}
	if len(res.Stdout) > maxOutputBytes+len("\n... (truncated)")+1 {
		t.Errorf("expected output capped near maxOutputBytes, got %d bytes", len(res.Stdout))
	}
}

func TestRun_FilesAreReadableByCode(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code:     "print(open('notes.txt').read())\n",
		Files:    map[string][]byte{"notes.txt": []byte("hello from a mounted file")},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected a clean exit, got %+v", res)
	}
	if strings.TrimSpace(res.Stdout) != "hello from a mounted file" {
		t.Errorf("expected the file's own content back, got %q", res.Stdout)
	}
}

func TestRun_FilesAreReadOnly(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code:     "open('notes.txt', 'w').write('nope')\n",
		Files:    map[string][]byte{"notes.txt": []byte("original")},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode == 0 {
		t.Fatalf("expected a non-zero exit writing to a read-only mount, got %+v", res)
	}
}

func TestRun_FilesPathTraversalStripsDirectoryComponents(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python,
		Code:     "import os\nprint(sorted(os.listdir('.')))\n",
		Files:    map[string][]byte{"../../etc/evil.txt": []byte("x")},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// The traversal is stripped down to "evil.txt", landing inside the sandbox dir like any
	// other input file -- never escaping upward, and never silently dropped either.
	if !strings.Contains(res.Stdout, "evil.txt") {
		t.Errorf("expected the sanitized filename \"evil.txt\" to appear in the sandbox dir, got %q", res.Stdout)
	}
}

func TestRun_UnsupportedLanguage(t *testing.T) {
	r := New(Limits{})
	_, err := r.Run(context.Background(), RunOptions{Language: "ruby", Code: "puts 1"})
	if err == nil {
		t.Fatal("expected an error for an unsupported language")
	}
}

func TestRun_DockerNotOnPATH(t *testing.T) {
	requireDockerTests(t)
	// Empties PATH so the "docker" lookup fails like a host with no Docker
	// installed -- proves this surfaces as an ordinary error, not a panic.
	t.Setenv("PATH", t.TempDir())
	r := New(Limits{})
	_, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "print(1)"})
	if err == nil {
		t.Fatal("expected an error when docker isn't on PATH")
	}
}

// TestLimitedBuffer_Write covers every branch directly and
// deterministically -- real subprocess output arrives in whatever chunks
// the OS pipe delivers, not a reliable way to exercise the "already full"
// branch specifically.
func TestLimitedBuffer_Write(t *testing.T) {
	var w limitedBuffer
	w.limit = 10

	n, err := w.Write([]byte("12345"))
	if n != 5 || err != nil {
		t.Fatalf("first write: n=%d err=%v", n, err)
	}
	if w.String() != "12345" {
		t.Fatalf("expected %q, got %q", "12345", w.String())
	}

	// Crosses the limit mid-write (5 already buffered + 8 more > 10).
	n, err = w.Write([]byte("67890abc"))
	if n != 8 || err != nil {
		t.Fatalf("crossing write: n=%d err=%v", n, err)
	}
	if got := w.String(); got != "1234567890\n... (truncated)" {
		t.Fatalf("expected truncated buffer capped at the limit, got %q", got)
	}

	// Now already full -- exercises the "remaining <= 0" branch
	// specifically, which the crossing write above does not.
	n, err = w.Write([]byte("more"))
	if n != 4 || err != nil {
		t.Fatalf("already-full write: n=%d err=%v", n, err)
	}
	if got := w.String(); got != "1234567890\n... (truncated)" {
		t.Fatalf("expected no further growth once already full, got %q", got)
	}
}

func lastN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// reachNetworkPython is a script that prints "reached" when it can fetch example.com and
// "blocked" otherwise.
const reachNetworkPython = "import urllib.request\ntry:\n" +
	"    urllib.request.urlopen('http://example.com', timeout=4)\n" +
	"    print('reached')\n" +
	"except Exception:\n" +
	"    print('blocked')\n"

func TestMergeEnv(t *testing.T) {
	got := mergeEnv([]string{"A=1", "GOMODCACHE=/tmp/go-mod", "B=2"}, []string{"GOMODCACHE=/deps/go-mod", "GOPROXY=off"})
	want := []string{"A=1", "B=2", "GOMODCACHE=/deps/go-mod", "GOPROXY=off"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("mergeEnv = %v, want %v", got, want)
	}
	if got := mergeEnv(nil, nil); len(got) != 0 {
		t.Errorf("mergeEnv(nil, nil) = %v, want empty", got)
	}
}

// TestRun_InstallOnly_CodeHasNoNetwork proves the point of InstallOnlyNetwork: with Network on,
// code that installs nothing still runs with no network.
func TestRun_InstallOnly_CodeHasNoNetwork(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 30 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{Language: Python, Network: true, InstallOnlyNetwork: true, Code: reachNetworkPython})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(res.Stdout) != "blocked" {
		t.Errorf("expected no network for the code, got %+v", res)
	}
}

// TestRun_InstallOnly_PythonPackageInstalledButCodeOffline proves the install container still
// reaches the package index while the code container cannot reach the network, and that the
// installed package is importable from the shared volume.
func TestRun_InstallOnly_PythonPackageInstalledButCodeOffline(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, InstallOnlyNetwork: true, Packages: []string{"six"},
		Code: "import six\nprint('six version', six.__version__)\n" + reachNetworkPython,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "six version") || !strings.Contains(res.Stdout, "blocked") || strings.Contains(res.Stdout, "reached") {
		t.Errorf("expected six importable and the network blocked for the code, got %+v", res)
	}
}

func TestRun_InstallOnly_GoModuleInstalledButCodeOffline(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 90 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Go, Network: true, InstallOnlyNetwork: true, Packages: []string{"rsc.io/quote"},
		Code: `package main

import (
	"fmt"
	"net/http"
	"time"

	"rsc.io/quote"
)

func main() {
	fmt.Println(quote.Hello())
	c := http.Client{Timeout: 4 * time.Second}
	if _, err := c.Get("http://example.com"); err != nil {
		fmt.Println("blocked")
	} else {
		fmt.Println("reached")
	}
}
`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || res.Stdout == "" || !strings.Contains(res.Stdout, "blocked") || strings.Contains(res.Stdout, "reached") {
		t.Errorf("expected the module's Hello() printed and the network blocked for the code, got %+v", res)
	}
}

// TestRun_InstallOnly_InstallFailureIsOrdinaryResult proves a failing install (unknown package)
// is a Result with a non-zero exit, and that the code never ran.
func TestRun_InstallOnly_InstallFailureIsOrdinaryResult(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, InstallOnlyNetwork: true, Packages: []string{"this-package-does-not-exist-se-sandbox"},
		Code: "print('code ran')\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode == 0 || strings.Contains(res.Stdout, "code ran") {
		t.Errorf("expected a failed install and no code run, got %+v", res)
	}
}

// TestRun_InstallOnly_InstallTimeoutIsReported proves a timeout during the install phase is
// reported as TimedOut and the code does not run.
func TestRun_InstallOnly_InstallTimeoutIsReported(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 1 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, InstallOnlyNetwork: true, Packages: []string{"numpy"},
		Code: "print('code ran')\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.TimedOut || strings.Contains(res.Stdout, "code ran") {
		t.Errorf("expected the install to time out and the code not to run, got %+v", res)
	}
}

// TestRun_InstallOnly_RemovesItsVolume proves the per-call dependency volume does not leak.
func TestRun_InstallOnly_RemovesItsVolume(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 60 * time.Second})
	if _, err := r.Run(context.Background(), RunOptions{Language: Python, Network: true, InstallOnlyNetwork: true, Packages: []string{"six"}, Code: "import six\n"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, err := exec.Command("docker", "volume", "ls", "-q", "--filter", "name=se-sandbox-deps-").Output()
	if err != nil {
		t.Fatalf("docker volume ls: %v", err)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("dependency volume leaked: %q", out)
	}
}

// TestRun_InstallOnlyIgnoredWithoutNetwork proves InstallOnlyNetwork changes nothing when Network
// is false: packages are still ignored and the code still has no network.
func TestRun_InstallOnlyIgnoredWithoutNetwork(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{})
	res, err := r.Run(context.Background(), RunOptions{Language: Python, InstallOnlyNetwork: true, Packages: []string{"six"}, Code: reachNetworkPython})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(res.Stdout) != "blocked" {
		t.Errorf("expected the network blocked, got %+v", res)
	}
}

// TestRun_InstallOnly_SystemPackagesStillInstalled proves OS packages are still installed (by the
// provisioning container, which has the network) while the code container is offline.
func TestRun_InstallOnly_SystemPackagesStillInstalled(t *testing.T) {
	requireDockerTests(t)
	r := New(Limits{Timeout: 120 * time.Second})
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, InstallOnlyNetwork: true, SystemPackages: []string{"jq"},
		Code: "import subprocess\nprint(subprocess.run(['jq', '--version'], capture_output=True, text=True).stdout.strip())\n" + reachNetworkPython,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Stdout, "jq-") || !strings.Contains(res.Stdout, "blocked") {
		t.Errorf("expected jq installed and the network blocked for the code, got %+v", res)
	}
}
