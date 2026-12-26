// Package state keeps the per-user files through which separate processes find
// a cluster: its record, its control socket and the lock its controller holds.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

// HomeEnv overrides the state directory.
const HomeEnv = "CEPH_TESTCONTAINERS_HOME"

// maxSocketPath is the longest socket path that both Linux and macOS accept.
const maxSocketPath = 103

var (
	// ErrNotFound reports a name without a record.
	ErrNotFound = errors.New("no such cluster")
	// ErrLocked reports that another process owns the name.
	ErrLocked = errors.New("cluster name is in use")
)

// Names are lower case because macOS file systems usually ignore case.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)

// Phase is a step in the life of a cluster.
type Phase string

const (
	Starting       Phase = "starting"
	Ready          Phase = "ready"
	Stopping       Phase = "stopping"
	CleanupPending Phase = "cleanup-pending"
	// Failed is a start that failed and whose resources were removed.
	Failed Phase = "failed"
	// Lost and Unreachable are never stored. A reader concludes them when the
	// controller has died or does not answer.
	Lost        Phase = "lost"
	Unreachable Phase = "unreachable"
)

// Record identifies one run of a cluster. It holds no credentials.
type Record struct {
	Name string `json:"name"`
	// ID distinguishes clusters that used the same name one after another.
	ID        string    `json:"id"`
	Phase     Phase     `json:"phase"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// ControllerPID is for people. Liveness is decided by the lock alone.
	ControllerPID int `json:"controllerPID,omitempty"`
	// SessionID labels every Docker resource of the cluster. It is stored
	// before the first resource is created.
	SessionID string `json:"sessionID,omitempty"`
	EngineID  string `json:"engineID,omitempty"`
}

// Dir is the state directory of one user.
type Dir struct{ root string }

// Open creates the state directory if needed and refuses one that other users
// can access, because the control socket hands out credentials.
func Open() (Dir, error) {
	root := os.Getenv(HomeEnv)
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Dir{}, err
		}
		root = filepath.Join(home, ".ceph-testcontainers")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return Dir{}, err
	}
	for _, dir := range []string{root, filepath.Join(root, "clusters"), filepath.Join(root, "locks")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return Dir{}, err
		}
	}
	info, err := os.Stat(root)
	if err != nil {
		return Dir{}, err
	}
	if owner, ok := info.Sys().(*syscall.Stat_t); !ok || int(owner.Uid) != os.Getuid() || info.Mode().Perm()&0o077 != 0 {
		return Dir{}, fmt.Errorf("state directory %s must belong to you and have mode 0700", root)
	}
	return Dir{root: root}, nil
}

// CheckName refuses names that cannot be a directory and a socket path.
func (d Dir) CheckName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("invalid cluster name %q: use 1 to 32 lower-case letters, digits, dots, underscores or hyphens, starting with a letter or digit", name)
	}
	if path := d.Socket(name); len(path) > maxSocketPath {
		return fmt.Errorf("socket path %s is longer than %d bytes; use a shorter name or %s", path, maxSocketPath, HomeEnv)
	}
	return nil
}

// Path is the directory that holds the files of one cluster.
func (d Dir) Path(name string) string { return filepath.Join(d.root, "clusters", name) }

// Socket is the control socket of a cluster.
func (d Dir) Socket(name string) string { return filepath.Join(d.Path(name), "control.sock") }

// Log is the output of a cluster's controller.
func (d Dir) Log(name string) string { return filepath.Join(d.Path(name), "controller.log") }

func (d Dir) record(name string) string { return filepath.Join(d.Path(name), "cluster.json") }

// Claim takes exclusive ownership of a name until every copy of the returned
// file is closed. A child that inherits the file keeps the claim after its
// parent has exited. It returns ErrLocked when another process owns the name.
//
// Lock files are never deleted: removing one would let two processes lock
// different files under the same name.
func (d Dir) Claim(name string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(d.root, "locks", name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// Locked holds the lock for an instant, so one refusal is not conclusive.
	for attempt := 0; ; attempt++ {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			break
		}
		if attempt == 10 {
			err = ErrLocked
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, errors.Join(err, file.Close())
}

// Locked reports whether a live process owns the name.
func (d Dir) Locked(name string) (bool, error) {
	file, err := os.Open(filepath.Join(d.root, "locks", name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// Load reads a record, or returns ErrNotFound.
func (d Dir) Load(name string) (Record, error) {
	data, err := os.ReadFile(d.record(name))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err != nil {
		return Record{}, err
	}
	var record Record
	if err := json.Unmarshal(data, &record); err != nil {
		return Record{}, fmt.Errorf("read record of cluster %s: %w", name, err)
	}
	return record, nil
}

// Save replaces a record atomically. Only the owner of the name may call it.
func (d Dir) Save(record Record) error {
	if err := os.MkdirAll(d.Path(record.Name), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	temporary := d.record(record.Name) + ".tmp"
	if err := os.WriteFile(temporary, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, d.record(record.Name))
}

// Remove forgets a cluster. Only the owner of the name may call it. The record
// goes first, so an interrupted removal never leaves a record without its log.
func (d Dir) Remove(name string) error {
	if err := os.Remove(d.record(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(d.Path(name))
}

// Names lists the names that have a record, in order.
func (d Dir) Names() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(d.root, "clusters"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if _, err := os.Stat(d.record(entry.Name())); err == nil {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}
