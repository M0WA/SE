package dockersandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --- dockerPath -------------------------------------------------------------------------------

func TestDockerPath_ResolvesViaLookPath(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "docker")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("writing fake docker: %v", err)
	}
	t.Setenv("PATH", dir)

	r := New(Limits{})
	if got := r.dockerPath(); got != fake {
		t.Errorf("dockerPath() = %q, want %q", got, fake)
	}
	// Cached: a second call must not re-run LookPath (same result either way here, but this is
	// the behavior dockerOnce exists for).
	if got := r.dockerPath(); got != fake {
		t.Errorf("second dockerPath() = %q, want %q", got, fake)
	}
}

func TestDockerPath_FallsBackToLiteralWhenMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r := New(Limits{})
	if got := r.dockerPath(); got != "docker" {
		t.Errorf("dockerPath() = %q, want the literal fallback %q", got, "docker")
	}
}

// --- ensureImage ------------------------------------------------------------------------------

func TestEnsureImage_SkipsPullWhenImagePresent(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{{Match: "image inspect", ExitCode: 0}}, logPath)

	if err := r.ensureImage(context.Background(), "python:3-slim"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	calls := readFakeDockerLog(t, logPath)
	if len(calls) != 1 || strings.Join(calls[0], " ") != "image inspect python:3-slim" {
		t.Errorf("expected exactly one 'image inspect' call and no pull, got %v", calls)
	}
}

func TestEnsureImage_PullsWhenImageMissing(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "image inspect", ExitCode: 1},
		{Match: "pull", ExitCode: 0, Stdout: "Pulling...\n"},
	}, logPath)

	if err := r.ensureImage(context.Background(), "python:3-slim"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	calls := readFakeDockerLog(t, logPath)
	if len(callsContaining(calls, "image inspect")) != 1 || len(callsContaining(calls, "pull python:3-slim")) != 1 {
		t.Errorf("expected an inspect followed by a pull, got %v", calls)
	}
}

func TestEnsureImage_PullFailureIsError(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "image inspect", ExitCode: 1},
		{Match: "pull", ExitCode: 1, Stderr: "no such image: nope"},
	}, filepath.Join(t.TempDir(), "log.jsonl"))

	err := r.ensureImage(context.Background(), "nope:latest")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "pulling sandbox image") || !strings.Contains(err.Error(), "no such image: nope") {
		t.Errorf("expected the pull error wrapped with context, got %v", err)
	}
}

// --- runContainer: argv/flag assembly ---------------------------------------------------------

func baseSpec() containerSpec {
	return containerSpec{
		image:    "python:3-slim",
		tmpfs:    "64m",
		mounts:   []string{"/host/dir:/sandbox:ro"},
		env:      []string{"FOO=bar"},
		workArgv: []string{"python3", "/sandbox/script.py"},
	}
}

func TestRunContainer_ArgvAssembly_NetworkNoneByDefault(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{Memory: "256m", CPUs: "2", PidsLimit: "32"}, nil, logPath)

	spec := baseSpec()
	spec.network = false
	res, err := r.runContainer(context.Background(), spec)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected a clean exit, got %+v", res)
	}

	calls := readFakeDockerLog(t, logPath)
	runCalls := callsContaining(calls, "--tmpfs")
	if len(runCalls) != 1 {
		t.Fatalf("expected exactly one 'docker run' invocation, got %v", calls)
	}
	joined := runCalls[0]
	for _, want := range []string{
		"--memory 256m", "--memory-swap 256m", "--cpus 2", "--pids-limit 32",
		"--cap-drop ALL", "--security-opt no-new-privileges:true", "--read-only",
		"--tmpfs /tmp:rw,exec,size=64m,mode=1777",
		"-v /host/dir:/sandbox:ro", "-w /sandbox",
		"--network none",
		"-e FOO=bar",
		"python3 /sandbox/script.py",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected run argv to contain %q, got %q", want, joined)
		}
	}
	// The image must appear right before the workArgv, after every flag.
	if !strings.Contains(joined, "python:3-slim python3 /sandbox/script.py") {
		t.Errorf("expected image immediately followed by workArgv, got %q", joined)
	}
}

func TestRunContainer_NetworkTrueBridge_NoNetworkFlagAtAll(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)

	spec := baseSpec()
	spec.network = true
	if _, err := r.runContainer(context.Background(), spec); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	joined := strings.Join(readFakeDockerLog(t, logPath)[0], " ")
	if strings.Contains(joined, flagNetwork) {
		t.Errorf("expected no --network flag at all for plain bridge networking, got %q", joined)
	}
}

func TestRunContainer_HostNetwork_AddsNetworkHostFlag(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{HostNetwork: true}, nil, logPath)

	spec := baseSpec()
	spec.network = true
	if _, err := r.runContainer(context.Background(), spec); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	joined := strings.Join(readFakeDockerLog(t, logPath)[0], " ")
	if !strings.Contains(joined, "--network host") {
		t.Errorf("expected --network host, got %q", joined)
	}
}

func TestRunContainer_DNSFlagsAppliedInOrder(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{DNS: []string{"8.8.8.8", "1.1.1.1"}}, nil, logPath)

	if _, err := r.runContainer(context.Background(), baseSpec()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	joined := strings.Join(readFakeDockerLog(t, logPath)[0], " ")
	if !strings.Contains(joined, "--dns 8.8.8.8 --dns 1.1.1.1") {
		t.Errorf("expected both DNS servers as separate --dns flags in order, got %q", joined)
	}
}

func TestRunContainer_ExitCodeSurfaced(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{{ExitCode: 7}}, filepath.Join(t.TempDir(), "log.jsonl"))
	res, err := r.runContainer(context.Background(), baseSpec())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 7 {
		t.Errorf("expected ExitCode 7, got %+v", res)
	}
}

func TestRunContainer_StdoutStderrCaptured(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{{Stdout: "out-x", Stderr: "err-y"}}, filepath.Join(t.TempDir(), "log.jsonl"))
	res, err := r.runContainer(context.Background(), baseSpec())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Stdout != "out-x" || res.Stderr != "err-y" {
		t.Errorf("expected captured stdout/stderr, got %+v", res)
	}
}

func TestRunContainer_TimesOut(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{{SleepMS: 3000}}, filepath.Join(t.TempDir(), "log.jsonl"))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	res, err := r.runContainer(ctx, baseSpec())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("expected TimedOut, got %+v", res)
	}
	if elapsed > 5*time.Second {
		t.Errorf("expected the context deadline to fire well before 5s, took %v", elapsed)
	}
}

func TestRunContainer_InfraErrorWhenDockerBinaryMissing(t *testing.T) {
	r := New(Limits{})
	r.dockerOnce.Do(func() {})
	r.dockerBin = filepath.Join(t.TempDir(), "no-such-docker-binary")

	_, err := r.runContainer(context.Background(), baseSpec())
	if err == nil {
		t.Fatal("expected an infrastructure error when the docker binary can't be executed")
	}
	if strings.Contains(err.Error(), "ExitError") {
		t.Errorf("expected a plain exec error, not an ExitError-shaped one: %v", err)
	}
}

// --- provisionImage ---------------------------------------------------------------------------

func TestProvisionImage_Success(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)

	image, failResult, err := r.provisionImage(context.Background(), languageConfigs[Python], []string{"jq"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if failResult != nil {
		t.Fatalf("expected no failure result, got %+v", failResult)
	}
	if !strings.HasPrefix(image, "se-sandbox-provisioned:") {
		t.Errorf("expected a provisioned image name, got %q", image)
	}

	calls := readFakeDockerLog(t, logPath)
	if len(callsContaining(calls, "image inspect")) == 0 {
		t.Error("expected ensureImage to run an 'image inspect'")
	}
	installCalls := callsContaining(calls, "SE_SANDBOX_SYSTEM_PACKAGES=jq")
	if len(installCalls) != 1 {
		t.Fatalf("expected exactly one install-container run, got %v", calls)
	}
	if strings.Contains(installCalls[0], "--cap-drop") {
		t.Errorf("provisionImage's own container must NOT carry the sandbox's --cap-drop lockdown, got %q", installCalls[0])
	}
	if len(callsContaining(calls, "commit")) != 1 {
		t.Errorf("expected a 'docker commit' call, got %v", calls)
	}
}

func TestProvisionImage_InstallScriptFailureIsResultNotError(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "SE_SANDBOX_SYSTEM_PACKAGES", ExitCode: 3, Stderr: "E: bad package"},
	}, filepath.Join(t.TempDir(), "log.jsonl"))

	image, failResult, err := r.provisionImage(context.Background(), languageConfigs[Python], []string{"this-does-not-exist"})
	if err != nil {
		t.Fatalf("unexpected error (expected an ordinary Result instead): %v", err)
	}
	if image != "" {
		t.Errorf("expected no image on failure, got %q", image)
	}
	if failResult == nil || failResult.ExitCode != 3 || !strings.Contains(failResult.Stderr, "bad package") {
		t.Errorf("expected the install failure surfaced as a Result, got %+v", failResult)
	}
}

func TestProvisionImage_CommitFailureIsError(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "commit", ExitCode: 1, Stderr: "commit failed"},
	}, filepath.Join(t.TempDir(), "log.jsonl"))

	_, _, err := r.provisionImage(context.Background(), languageConfigs[Python], []string{"jq"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "committing provisioned image") {
		t.Errorf("expected the commit error wrapped with context, got %v", err)
	}
}

func TestProvisionImage_EnsureImageFailurePropagates(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "image inspect", ExitCode: 1},
		{Match: "pull", ExitCode: 1, Stderr: "no such image"},
	}, filepath.Join(t.TempDir(), "log.jsonl"))

	_, _, err := r.provisionImage(context.Background(), languageConfigs[Python], []string{"jq"})
	if err == nil {
		t.Fatal("expected ensureImage's own failure to propagate")
	}
}

// --- Run: end-to-end argv dispatch, without any real Docker ---------------------------------

func TestRun_Fake_PythonCleanExit(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{{Stdout: "hello\n"}}, filepath.Join(t.TempDir(), "log.jsonl"))
	res, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "print('hello')"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 || strings.TrimSpace(res.Stdout) != "hello" {
		t.Errorf("expected a clean exit with captured stdout, got %+v", res)
	}
}

func TestRun_Fake_PythonUsesDefaultTmpfsSize(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)
	if _, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "print(1)"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	joined := strings.Join(callsContaining(readFakeDockerLog(t, logPath), "--tmpfs"), " | ")
	if !strings.Contains(joined, "size=64m") {
		t.Errorf("expected the plain-Python default 64m tmpfs, got %q", joined)
	}
}

func TestRun_Fake_GoUsesBiggerTmpfs(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)
	if _, err := r.Run(context.Background(), RunOptions{Language: Go, Code: "package main\nfunc main(){}\n"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	joined := strings.Join(callsContaining(readFakeDockerLog(t, logPath), "--tmpfs"), " | ")
	if !strings.Contains(joined, "size=1024m") {
		t.Errorf("expected Go's bumped 1024m tmpfs, got %q", joined)
	}
}

func TestRun_Fake_NetworkWithPackagesUsesInstallArgvAndBiggerTmpfs(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)
	if _, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, Packages: []string{"six"},
		Code: "import six",
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	calls := readFakeDockerLog(t, logPath)
	runCalls := callsContaining(calls, "--tmpfs")
	if len(runCalls) != 1 {
		t.Fatalf("expected exactly one run call, got %v", calls)
	}
	if !strings.Contains(runCalls[0], "size=1024m") {
		t.Errorf("expected the bumped 1024m tmpfs when installing packages, got %q", runCalls[0])
	}
	if !strings.Contains(runCalls[0], "pip install") || !strings.Contains(runCalls[0], "six") {
		t.Errorf("expected installArgv's pip-install script with the package name, got %q", runCalls[0])
	}
	// Plain bridge networking (Network:true, HostNetwork:false) carries no --network flag at
	// all -- only its absence of "--network none" tells the two cases apart.
	if strings.Contains(runCalls[0], "--network none") {
		t.Errorf("expected the code container to have real network, not --network none, got %q", runCalls[0])
	}
}

func TestRun_Fake_Go_NetworkWithPackagesUsesInstallArgv(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)
	if _, err := r.Run(context.Background(), RunOptions{
		Language: Go, Network: true, Packages: []string{"rsc.io/quote"},
		Code: "package main\nfunc main(){}\n",
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	calls := readFakeDockerLog(t, logPath)
	runCalls := callsContaining(calls, "--tmpfs")
	if len(runCalls) != 1 {
		t.Fatalf("expected exactly one run call, got %v", calls)
	}
	if !strings.Contains(runCalls[0], "go mod init sandbox") || !strings.Contains(runCalls[0], "go get") || !strings.Contains(runCalls[0], "rsc.io/quote") {
		t.Errorf("expected Go's installArgv script with the module name, got %q", runCalls[0])
	}
}

func TestRun_Fake_Go_InstallOnlyNetwork_TwoContainers(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)
	res, err := r.Run(context.Background(), RunOptions{
		Language: Go, Network: true, InstallOnlyNetwork: true, Packages: []string{"rsc.io/quote"},
		Code: "package main\nfunc main(){}\n",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected a clean exit, got %+v", res)
	}
	calls := readFakeDockerLog(t, logPath)
	installCalls := callsContaining(calls, "go get")
	if len(installCalls) != 1 {
		t.Fatalf("expected exactly one install call, got %v", calls)
	}
	if !strings.Contains(installCalls[0], depsMount+"/mod") {
		t.Errorf("expected the install script to save go.mod/go.sum to the shared volume, got %q", installCalls[0])
	}
	codeCalls := callsContaining(calls, "go run main.go")
	if len(codeCalls) != 1 {
		t.Fatalf("expected exactly one code-run call, got %v", calls)
	}
	if !strings.Contains(codeCalls[0], "--network none") {
		t.Errorf("expected the Go code container offline, got %q", codeCalls[0])
	}
	if !strings.Contains(codeCalls[0], "GOPROXY=off") {
		t.Errorf("expected GOPROXY=off applied to the offline Go run, got %q", codeCalls[0])
	}
}

func TestRun_Fake_MkdirTempFailureSurfacesAsError(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, nil, filepath.Join(t.TempDir(), "log.jsonl"))
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "does-not-exist"))
	_, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "print(1)"})
	if err == nil {
		t.Fatal("expected an error when the sandbox workdir can't be created")
	}
	if !strings.Contains(err.Error(), "creating sandbox workdir") {
		t.Errorf("expected the workdir-creation error wrapped with context, got %v", err)
	}
}

func TestProvisionImage_HostNetworkAndDNSFlagsApplied(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{HostNetwork: true, DNS: []string{"9.9.9.9"}}, nil, logPath)
	if _, _, err := r.provisionImage(context.Background(), languageConfigs[Python], []string{"jq"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	installCalls := callsContaining(readFakeDockerLog(t, logPath), "SE_SANDBOX_SYSTEM_PACKAGES=jq")
	if len(installCalls) != 1 {
		t.Fatalf("expected exactly one install call, got none")
	}
	if !strings.Contains(installCalls[0], "--network host") {
		t.Errorf("expected --network host on the provisioning container, got %q", installCalls[0])
	}
	if !strings.Contains(installCalls[0], "--dns 9.9.9.9") {
		t.Errorf("expected --dns applied to the provisioning container, got %q", installCalls[0])
	}
}

func TestRun_Fake_SystemPackagesCommitFailurePropagatesAsError(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "commit", ExitCode: 1, Stderr: "commit failed"},
	}, filepath.Join(t.TempDir(), "log.jsonl"))
	_, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, SystemPackages: []string{"jq"},
		Code: "print(1)",
	})
	if err == nil {
		t.Fatal("expected provisionImage's commit failure to propagate as a Run error")
	}
	if !strings.Contains(err.Error(), "committing provisioned image") {
		t.Errorf("expected the commit error wrapped with context, got %v", err)
	}
}

func TestRun_Fake_SystemPackagesProvisionsSeparateImageThenRunsCodeLockedDown(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, SystemPackages: []string{"jq"},
		Code: "print(1)",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected a clean exit, got %+v", res)
	}

	calls := readFakeDockerLog(t, logPath)
	installCalls := callsContaining(calls, "SE_SANDBOX_SYSTEM_PACKAGES=jq")
	if len(installCalls) != 1 {
		t.Fatalf("expected exactly one provisioning install call, got %v", calls)
	}
	if len(callsContaining(calls, "commit")) != 1 {
		t.Errorf("expected exactly one commit call, got %v", calls)
	}
	codeCalls := callsContaining(calls, "--cap-drop")
	if len(codeCalls) != 1 {
		t.Fatalf("expected exactly one locked-down code-execution run, got %v", calls)
	}
	if !strings.Contains(codeCalls[0], "se-sandbox-provisioned:") {
		t.Errorf("expected the code container to run from the provisioned image, got %q", codeCalls[0])
	}
	if len(callsContaining(calls, "rmi -f")) != 1 {
		t.Errorf("expected the provisioned image to be cleaned up with 'rmi -f', got %v", calls)
	}
}

func TestRun_Fake_SystemPackagesInstallFailureIsResultCodeNeverRuns(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "SE_SANDBOX_SYSTEM_PACKAGES", ExitCode: 5, Stderr: "no such package"},
	}, logPath)
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, SystemPackages: []string{"nope"},
		Code: "print('should never run')",
	})
	if err != nil {
		t.Fatalf("unexpected error (expected an ordinary Result): %v", err)
	}
	if res.ExitCode != 5 {
		t.Errorf("expected the install failure's exit code surfaced, got %+v", res)
	}
	if len(callsContaining(readFakeDockerLog(t, logPath), "--cap-drop")) != 0 {
		t.Error("expected opts.Code to never run after a failed system-package install")
	}
}

func TestRun_Fake_InstallOnlyNetwork_TwoContainersSharingVolume(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, InstallOnlyNetwork: true, Packages: []string{"six"},
		Code: "import six",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected a clean exit, got %+v", res)
	}

	calls := readFakeDockerLog(t, logPath)
	if len(callsContaining(calls, "volume create")) != 1 {
		t.Errorf("expected exactly one dependency volume created, got %v", calls)
	}
	installCalls := callsContaining(calls, "pip install")
	if len(installCalls) != 1 {
		t.Fatalf("expected exactly one install call, got %v", calls)
	}
	// Plain bridge networking carries no --network flag at all -- its absence of
	// "--network none" is what distinguishes it from the code container below.
	if strings.Contains(installCalls[0], "--network none") {
		t.Errorf("expected the install container to have real network, got %q", installCalls[0])
	}
	// The code container runs plain "python3 <path>" (offlineRunArgv), never "pip install".
	codeCalls := callsContaining(calls, "python3 /sandbox/script.py")
	if len(codeCalls) != 1 {
		t.Fatalf("expected exactly one code-run call, got %v", calls)
	}
	if !strings.Contains(codeCalls[0], "--network none") {
		t.Errorf("expected the code container to run with --network none (InstallOnlyNetwork), got %q", codeCalls[0])
	}
	if !strings.Contains(codeCalls[0], ":"+depsMount) {
		t.Errorf("expected the code container to mount the shared dependency volume at %s, got %q", depsMount, codeCalls[0])
	}
	if len(callsContaining(calls, "volume rm -f")) != 1 {
		t.Errorf("expected the dependency volume cleaned up, got %v", calls)
	}
}

func TestRun_Fake_InstallOnlyNetwork_InstallFailureSkipsCodeContainer(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "pip install", ExitCode: 9, Stderr: "boom"},
	}, logPath)
	res, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, InstallOnlyNetwork: true, Packages: []string{"six"},
		Code: "print('should never run')",
	})
	if err != nil {
		t.Fatalf("unexpected error (expected an ordinary Result): %v", err)
	}
	if res.ExitCode != 9 {
		t.Errorf("expected the install failure's exit code surfaced, got %+v", res)
	}
	if len(callsContaining(readFakeDockerLog(t, logPath), "python3 /sandbox/script.py")) != 0 {
		t.Error("expected opts.Code to never run after a failed install")
	}
}

func TestRun_Fake_InstallOnlyNetwork_VolumeCreateFailureIsError(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "volume create", ExitCode: 1, Stderr: "disk full"},
	}, filepath.Join(t.TempDir(), "log.jsonl"))
	_, err := r.Run(context.Background(), RunOptions{
		Language: Python, Network: true, InstallOnlyNetwork: true, Packages: []string{"six"},
		Code: "import six",
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "creating the dependency volume") || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("expected the volume-create error wrapped with context, got %v", err)
	}
}

// TestRun_Fake_Go_MountsAndReusesTheBuildCacheVolume proves a Go run's code-execution container
// mounts goBuildCacheVolume at goBuildCacheMount, and that the volume is created at most once
// across several Go runs on the same Runner (ensureGoBuildCacheVolume's sync.Once) -- the actual
// fix for a real reported problem (a cold Go stdlib compile could blow the sandbox timeout on
// every single call; see goBuildCacheVolume's own doc comment).
func TestRun_Fake_Go_MountsAndReusesTheBuildCacheVolume(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "log.jsonl")
	r := newFakeDockerRunner(t, Limits{}, nil, logPath)

	for i := 0; i < 2; i++ {
		res, err := r.Run(context.Background(), RunOptions{Language: Go, Code: "package main\nfunc main(){}\n"})
		if err != nil {
			t.Fatalf("run %d: unexpected error: %v", i, err)
		}
		if res.ExitCode != 0 {
			t.Fatalf("run %d: unexpected result: %+v", i, res)
		}
	}

	calls := readFakeDockerLog(t, logPath)
	if n := len(callsContaining(calls, "volume create "+goBuildCacheVolume)); n != 1 {
		t.Errorf("expected the build-cache volume created exactly once across 2 Go runs, got %d: %v", n, calls)
	}
	runCalls := callsContaining(calls, "--tmpfs")
	if len(runCalls) != 2 {
		t.Fatalf("expected 2 code-execution containers, got %d: %v", len(runCalls), runCalls)
	}
	for _, c := range runCalls {
		if !strings.Contains(c, goBuildCacheVolume+":"+goBuildCacheMount) {
			t.Errorf("expected the Go run to mount the build-cache volume, got %q", c)
		}
	}
}

// TestRun_Fake_Go_BuildCacheVolumeCreateFailureIsError mirrors
// TestRun_Fake_InstallOnlyNetwork_VolumeCreateFailureIsError for the Go build-cache volume: a
// failure creating it is a genuine infrastructure error, surfaced before any container runs
// opts.Code.
func TestRun_Fake_Go_BuildCacheVolumeCreateFailureIsError(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, []fakeDockerRule{
		{Match: "volume create", ExitCode: 1, Stderr: "disk full"},
	}, filepath.Join(t.TempDir(), "log.jsonl"))
	_, err := r.Run(context.Background(), RunOptions{Language: Go, Code: "package main\nfunc main(){}\n"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "creating the Go build-cache volume") || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("expected the volume-create error wrapped with context, got %v", err)
	}
}

func TestRun_Fake_TimesOut(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{Timeout: 150 * time.Millisecond}, []fakeDockerRule{
		{Match: "--tmpfs", SleepMS: 3000},
	}, filepath.Join(t.TempDir(), "log.jsonl"))

	start := time.Now()
	res, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "import time\ntime.sleep(30)\n"})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("expected TimedOut, got %+v", res)
	}
	if elapsed > 5*time.Second {
		t.Errorf("expected Limits.Timeout to fire well before 5s, took %v", elapsed)
	}
}

func TestRun_Fake_EnsureImageFailureSurfacesAsError(t *testing.T) {
	r := New(Limits{})
	r.dockerOnce.Do(func() {})
	r.dockerBin = filepath.Join(t.TempDir(), "no-such-docker-binary")

	_, err := r.Run(context.Background(), RunOptions{Language: Python, Code: "print(1)"})
	if err == nil {
		t.Fatal("expected an error when docker can't be executed at all")
	}
}

func TestRun_Fake_StageWorkdirErrorSurfaces(t *testing.T) {
	r := newFakeDockerRunner(t, Limits{}, nil, filepath.Join(t.TempDir(), "log.jsonl"))
	_, err := r.Run(context.Background(), RunOptions{
		Language: Python, Code: "print(1)",
		Files: map[string][]byte{".": []byte("x")},
	})
	if err == nil {
		t.Fatal("expected stageWorkdir's own invalid-filename error to surface through Run")
	}
	if !strings.Contains(err.Error(), "invalid input filename") {
		t.Errorf("expected the invalid-filename error, got %v", err)
	}
}
