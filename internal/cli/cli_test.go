package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

func execute(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var output bytes.Buffer
	root := newRoot(&output, io.Discard)
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	return output.String(), err
}

func home(t *testing.T) state.Dir {
	t.Helper()
	path, err := os.MkdirTemp("/tmp", "ctcli")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(path) })
	t.Setenv(state.HomeEnv, path)
	dir, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestInvalidRequestsStartNothing(t *testing.T) {
	dir := home(t)
	file := filepath.Join(t.TempDir(), "cluster.yaml")
	if err := os.WriteFile(file, []byte("cephtestcontainers: v1\nCluster:\n  Unknown: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"up"},
		{"up", "Bad"},
		{"up", "dev", "-f", file},
		{"up", "dev", "--timeout", "0s"},
		{"down", "dev"},
		{"status", "dev"},
		{"client", "create", "dev", "app"},
		{"connection", "dev", "--output-dir", "x"},
		{"connection", "dev", "--admin", "--client", "app", "--output-dir", "x"},
	} {
		if _, err := execute(t, args...); err == nil {
			t.Errorf("%v succeeded", args)
		}
	}
	if names, err := dir.Names(); err != nil || len(names) != 0 {
		t.Errorf("clusters = %v, %v", names, err)
	}
	if output, err := execute(t, "list", "--json"); err != nil || strings.TrimSpace(output) != "[]" {
		t.Errorf("list = %q, %v", output, err)
	}
}

func TestDeadControllerIsLost(t *testing.T) {
	dir := home(t)
	// Without a session, the controller died before it created anything.
	if err := dir.Save(state.Record{Name: "dev", ID: "1", Phase: state.Ready}); err != nil {
		t.Fatal(err)
	}
	if output, err := execute(t, "status", "dev", "--json"); err != nil || !strings.Contains(output, `"phase": "lost"`) {
		t.Fatalf("status = %s, %v", output, err)
	}
	if _, err := execute(t, "up", "dev"); err == nil || !strings.Contains(err.Error(), "down dev") {
		t.Fatalf("up over a lost cluster = %v", err)
	}
	if _, err := execute(t, "down", "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.Load("dev"); err == nil {
		t.Fatal("record is still there")
	}
}

func TestConfWithKeyring(t *testing.T) {
	named := control.Connection{
		Entity: "client.app", KeyringPath: "/etc/ceph/ceph.client.app.keyring",
		Conf: []byte("[global]\nfsid = x\n[client.app]\nkeyring = /etc/ceph/ceph.client.app.keyring\n"),
	}
	if got := string(confWithKeyring(named, "/w/k")); got != "[global]\nfsid = x\n[client.app]\nkeyring = /w/k\n" {
		t.Errorf("replaced: %q", got)
	}
	admin := control.Connection{Entity: "client.admin", Conf: []byte("[global]\nfsid = x\n")}
	if got := string(confWithKeyring(admin, "/w/k")); got != "[global]\nfsid = x\n\n[client.admin]\nkeyring = /w/k\n" {
		t.Errorf("added: %q", got)
	}
	for path, valid := range map[string]bool{"/a b/c": true, "a": false, "/a#b": false, "/a;b": false, "/$name": false, "/a\nb": false} {
		if err := checkConfPath(path); (err == nil) != valid {
			t.Errorf("checkConfPath(%q) = %v", path, err)
		}
	}
}

func TestWriteTogether(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "new", "conn")
	files := map[string][]byte{"ceph.conf": []byte("c"), "keyring": []byte("k")}
	if err := writeTogether(target, files); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		path := filepath.Join(target, name)
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s = %q, %v", name, got, err)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("directory: %v, %v", info.Mode(), err)
	}
	if err := writeTogether(target, map[string][]byte{"other": nil}); err == nil {
		t.Error("wrote into a directory that has files")
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil || len(entries) != 1 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
}
