package lab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/trace"
)

const (
	manifestName     = "workload.json"
	draftName        = "workload.json.draft"
	maxManifestBytes = 4 << 10
)

var (
	databases  = []string{queueFileName, ledgerFileName}
	stateFiles = []string{
		queueFileName, ledgerFileName,
		queueFileName + "-wal", queueFileName + "-shm", queueFileName + "-journal", queueFileName + queue.GateSuffix,
		ledgerFileName + "-wal", ledgerFileName + "-shm", ledgerFileName + "-journal",
	}
)

type manifest struct {
	Policy    trace.Policy `json:"policy"`
	Batch     Batch        `json:"batch"`
	Preparing bool         `json:"preparing,omitempty"`
}

// A workspace is new, then preparing, then ready. Workers start only once it is
// ready, so state found before that point holds no results, and state missing
// after it has been lost.
type workspace struct {
	directory string
	lock      *os.File
	workload  manifest
	ready     bool
}

func openWorkspace(directory string, workload manifest) (*workspace, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	lock, err := os.Open(directory)
	if err != nil {
		return nil, fmt.Errorf("open data directory: %w", err)
	}
	w := &workspace{directory: directory, lock: lock, workload: workload}
	if err := w.enter(); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return w, nil
}

func (w *workspace) enter() error {
	if err := syscall.Flock(int(w.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("%s is in use by another batch: %w", w.directory, err)
	}
	if err := w.requireRegularFiles(); err != nil {
		return err
	}
	stored, err := readManifest(filepath.Join(w.directory, manifestName))
	if err != nil {
		return w.refuse("%w", err)
	}
	if len(stored) == 0 {
		return w.prepare()
	}
	var found manifest
	if err := json.Unmarshal(stored, &found); err != nil {
		return w.refuse("%s is unreadable: %w", manifestName, err)
	}
	w.ready = !found.Preparing
	found.Preparing = false
	if found != w.workload {
		return fmt.Errorf("%s holds a different workload; repeat its original flags or choose another directory", w.directory)
	}
	if w.ready {
		return w.requireDatabases()
	}
	return nil
}

func (w *workspace) prepare() error {
	for _, name := range stateFiles {
		if _, err := os.Lstat(filepath.Join(w.directory, name)); err == nil {
			return w.refuse("it has %s but no workload record", name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect data directory: %w", err)
		}
	}
	draft := w.workload
	draft.Preparing = true
	return w.record(draft)
}

// requireRegularFiles keeps all state inside the directory. A link would let
// something outside it, such as a saved trace, replace a database.
func (w *workspace) requireRegularFiles() error {
	for _, name := range append([]string{manifestName, draftName}, stateFiles...) {
		info, err := os.Lstat(filepath.Join(w.directory, name))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return fmt.Errorf("inspect data directory: %w", err)
		case !info.Mode().IsRegular():
			return w.refuse("%s is not a regular file", name)
		}
	}
	return nil
}

func (w *workspace) requireDatabases() error {
	for _, name := range databases {
		info, err := os.Stat(filepath.Join(w.directory, name))
		switch {
		case errors.Is(err, os.ErrNotExist):
			return w.refuse("%s is missing", name)
		case err != nil:
			return fmt.Errorf("inspect data directory: %w", err)
		case info.Size() == 0:
			return w.refuse("%s is empty", name)
		}
	}
	return nil
}

func (w *workspace) markReady() error {
	if err := w.record(w.workload); err != nil {
		return err
	}
	w.ready = true
	return nil
}

func (w *workspace) record(content manifest) error {
	encoded, err := json.Marshal(content)
	if err != nil {
		return fmt.Errorf("encode workload: %w", err)
	}
	draft := filepath.Join(w.directory, draftName)
	file, err := os.OpenFile(draft, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("record workload: %w", err)
	}
	_, err = file.Write(encoded)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("record workload: %w", err)
	}
	if err := os.Rename(draft, filepath.Join(w.directory, manifestName)); err != nil {
		return fmt.Errorf("record workload: %w", err)
	}
	if err := w.lock.Sync(); err != nil {
		return fmt.Errorf("sync data directory: %w", err)
	}
	return nil
}

func (w *workspace) refuse(reason string, details ...any) error {
	return fmt.Errorf("cannot use %s: %w; its records were not changed. Repair it or choose another directory",
		w.directory, fmt.Errorf(reason, details...))
}

func (w *workspace) close() error {
	return w.lock.Close()
}

func readManifest(path string) (content []byte, err error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open workload record: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	content, err = io.ReadAll(io.LimitReader(file, maxManifestBytes))
	if err != nil {
		return nil, fmt.Errorf("read workload record: %w", err)
	}
	return bytes.TrimSpace(content), nil
}

// HoldsState reports whether writing to path would replace a file of a batch
// workspace, either under root or in any directory that already has a database.
func HoldsState(path, root string) (bool, error) {
	name, directory := filepath.Base(path), filepath.Dir(path)
	parent, err := os.Stat(directory)
	if err != nil {
		return false, err
	}
	if holder, err := os.Stat(root); err == nil && os.SameFile(parent, holder) && slices.ContainsFunc(trace.Policies, func(policy trace.Policy) bool {
		return strings.EqualFold(string(policy), name)
	}) {
		return true, nil
	}
	if !slices.ContainsFunc(append([]string{manifestName, draftName}, stateFiles...), func(reserved string) bool {
		return strings.EqualFold(reserved, name)
	}) {
		return false, nil
	}
	for _, policy := range trace.Policies {
		if workspace, err := os.Stat(filepath.Join(root, string(policy))); err == nil && root != "" && os.SameFile(parent, workspace) {
			return true, nil
		}
	}
	return slices.ContainsFunc(databases, func(database string) bool {
		_, err := os.Lstat(filepath.Join(directory, database))
		return err == nil
	}), nil
}
