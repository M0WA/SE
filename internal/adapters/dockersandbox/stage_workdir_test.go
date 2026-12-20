package dockersandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStageWorkdir_WritesCodeAndInputFilesReadOnly(t *testing.T) {
	dir := t.TempDir()
	err := stageWorkdir(dir, "main.py", RunOptions{
		Code:  "print('hi')\n",
		Files: map[string][]byte{"in.txt": []byte("data"), "../../escape.txt": []byte("x")},
	})
	if err != nil {
		t.Fatalf("stageWorkdir: %v", err)
	}
	for name, want := range map[string]string{"main.py": "print('hi')\n", "in.txt": "data", "escape.txt": "x"} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, err %v, want %q", name, got, err, want)
		}
		info, _ := os.Stat(filepath.Join(dir, name))
		if info.Mode().Perm() != 0o444 {
			t.Errorf("%s: expected mode 0444, got %v", name, info.Mode().Perm())
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(dir)), "escape.txt")); err == nil {
		t.Error("an input filename with .. components escaped the workdir")
	}
}

func TestStageWorkdir_RejectsInvalidInputFilename(t *testing.T) {
	if err := stageWorkdir(t.TempDir(), "main.py", RunOptions{Files: map[string][]byte{".": []byte("x")}}); err == nil {
		t.Fatal("expected an error for an input file named \".\"")
	}
}

func TestStageWorkdir_ErrorsWhenDirIsMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	if err := stageWorkdir(missing, "main.py", RunOptions{Code: "x"}); err == nil {
		t.Fatal("expected a chmod error for a missing workdir")
	}
}

func TestStageWorkdir_ErrorsWhenCodeCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	// A directory already sitting at the code file's path makes WriteFile fail.
	if err := os.Mkdir(filepath.Join(dir, "main.py"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := stageWorkdir(dir, "main.py", RunOptions{Code: "x"}); err == nil {
		t.Fatal("expected a write error")
	}
}

func TestStageWorkdir_ErrorsWhenAnInputFileCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "in.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := stageWorkdir(dir, "main.py", RunOptions{Code: "x", Files: map[string][]byte{"in.txt": []byte("d")}}); err == nil {
		t.Fatal("expected a write error for the input file")
	}
}
