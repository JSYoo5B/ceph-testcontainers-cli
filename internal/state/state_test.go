package state

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func open(t *testing.T) Dir {
	t.Helper()
	// t.TempDir can be too long for a socket path on macOS.
	home, err := os.MkdirTemp("/tmp", "ctcli")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv(HomeEnv, home)
	dir, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOpenRefusesSharedDirectory(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(HomeEnv, home)
	if _, err := Open(); err == nil {
		t.Fatal("accepted a directory that others can read")
	}
}

func TestCheckName(t *testing.T) {
	dir := open(t)
	for name, valid := range map[string]bool{
		"dev": true, "ci-1.a_b": true, strings.Repeat("a", 32): true,
		"": false, "..": false, "a/b": false, "Dev": false, "-dev": false, strings.Repeat("a", 33): false,
	} {
		if err := dir.CheckName(name); (err == nil) != valid {
			t.Errorf("CheckName(%q) = %v", name, err)
		}
	}
	long := Dir{root: "/" + strings.Repeat("r", 90)}
	if err := long.CheckName("dev"); err == nil {
		t.Error("accepted a socket path that the system refuses")
	}
}

func TestRecordLifecycle(t *testing.T) {
	dir := open(t)
	if _, err := dir.Load("dev"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load without a record = %v", err)
	}
	want := Record{Name: "dev", ID: "1", Phase: Ready, SessionID: "s"}
	if err := dir.Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := dir.Load("dev"); err != nil || got != want {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	if names, err := dir.Names(); err != nil || len(names) != 1 || names[0] != "dev" {
		t.Fatalf("Names = %v, %v", names, err)
	}
	if err := dir.Remove("dev"); err != nil {
		t.Fatal(err)
	}
	if names, err := dir.Names(); err != nil || len(names) != 0 {
		t.Fatalf("Names after Remove = %v, %v", names, err)
	}
}

// The claim must pass from up to the controller without a gap, and end with
// the controller.
func TestClaimFollowsInheritingProcess(t *testing.T) {
	dir := open(t)
	if locked, err := dir.Locked("dev"); err != nil || locked {
		t.Fatalf("Locked before Claim = %v, %v", locked, err)
	}
	claim, err := dir.Claim("dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dir.Claim("dev"); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Claim = %v", err)
	}
	child := exec.Command("cat")
	child.ExtraFiles = []*os.File{claim}
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	claim.Close()
	if locked, err := dir.Locked("dev"); err != nil || !locked {
		t.Errorf("Locked while the child lives = %v, %v", locked, err)
	}
	stdin.Close()
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	if locked, err := dir.Locked("dev"); err != nil || locked {
		t.Errorf("Locked after the child exited = %v, %v", locked, err)
	}
}
