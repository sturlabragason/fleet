package proc

import (
	"os/exec"
	"testing"
	"time"
)

// A process started by bare name has argv[0] "sleep", which is all ps's comm
// shows on darwin: RunsExe can't tell what it runs, and says so instead of
// calling it stale.
func TestRunsExeCannotTellABareName(t *testing.T) {
	path, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep on PATH")
	}
	bare := exec.Command("sleep", "60")
	bare.Path = path // argv[0] stays "sleep"
	if err := bare.Start(); err != nil {
		t.Fatal(err)
	}
	defer bare.Process.Kill()
	time.Sleep(50 * time.Millisecond)
	if runs, ok := RunsExe(bare.Process.Pid, path); ok {
		t.Fatalf("RunsExe(bare name) = %v, true; want ok false", runs)
	}

	full := exec.Command(path, "60")
	full.Args[0] = path
	if err := full.Start(); err != nil {
		t.Fatal(err)
	}
	defer full.Process.Kill()
	time.Sleep(50 * time.Millisecond)
	if runs, ok := RunsExe(full.Process.Pid, path); !ok || !runs {
		t.Fatalf("RunsExe(full path) = %v, %v; want true, true", runs, ok)
	}
}
