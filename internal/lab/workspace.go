package lab

import (
	"bytes"
	"context"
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
	"github.com/tahakcbg/redelivery/internal/sqlite"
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
	reservedFiles = append([]string{manifestName, draftName}, stateFiles...)
)

type manifest struct {
	Policy    trace.Policy `json:"policy"`
	Batch     Batch        `json:"batch"`
	Preparing bool         `json:"preparing,omitempty"`
}

// A workspace moves from blank to preparing to ready. Workers start only once it
// is ready, so state found before that point holds no results, and state
// missing after it has been lost.
type phase int

const (
	absent phase = iota
	blank
	preparing
	ready
)

type workspace struct {
	directory string
	workload  manifest
	lock      *os.File
	phase     phase
	site      *site
	jobs      []trace.Job
}

// openWorkspaces locks and checks the workspaces of every policy before it
// creates or changes any of them. The locks last until the workspaces are
// closed and are never waited for, so batches cannot deadlock on them.
func openWorkspaces(ctx context.Context, root string, batch Batch, policies []trace.Policy) (opened []*workspace, err error) {
	defer func() {
		if err != nil {
			err = errors.Join(err, closeWorkspaces(ctx, opened))
		}
	}()
	for _, policy := range policies {
		w := &workspace{directory: filepath.Join(root, string(policy)), workload: manifest{Policy: policy, Batch: batch}}
		opened = append(opened, w)
		if err := w.inspect(); err != nil {
			return opened, err
		}
	}
	for _, step := range []struct {
		from phase
		take func(*workspace, context.Context) error
	}{
		{ready, (*workspace).load},
		{preparing, (*workspace).survey},
		{absent, (*workspace).create},
		{preparing, (*workspace).populate},
		{blank, (*workspace).reserve},
	} {
		for _, w := range opened {
			if w.phase == step.from && w.site == nil {
				if err := step.take(w, ctx); err != nil {
					return opened, err
				}
			}
		}
	}
	return opened, nil
}

func closeWorkspaces(ctx context.Context, workspaces []*workspace) error {
	var failures []error
	for _, w := range workspaces {
		failures = append(failures, w.close(ctx))
	}
	return errors.Join(failures...)
}

func (w *workspace) inspect() error {
	lock, err := os.Open(w.directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open data directory: %w", err)
	}
	w.lock = lock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("%s is in use by another batch, or by one that is still stopping: %w", w.directory, err)
	}
	if err := w.requireOwnFiles(); err != nil {
		return err
	}
	stored, err := readManifest(filepath.Join(w.directory, manifestName))
	if err != nil {
		return w.refuse("%w", err)
	}
	if len(stored) == 0 {
		w.phase = blank
		return w.requireNoState()
	}
	var found manifest
	if err := json.Unmarshal(stored, &found); err != nil {
		return w.refuse("%s is unreadable: %w", manifestName, err)
	}
	w.phase = ready
	if found.Preparing {
		w.phase = preparing
	}
	found.Preparing = false
	if found != w.workload {
		return fmt.Errorf("%s holds a different workload; repeat its original flags or choose another directory", w.directory)
	}
	return nil
}

func (w *workspace) load(ctx context.Context) error {
	if err := w.requireDatabases(); err != nil {
		return err
	}
	var err error
	if w.site, err = openSite(ctx, w.directory, true); err != nil {
		return w.refuse("%w", err)
	}
	if w.jobs, err = w.site.verify(ctx, w.workload); err != nil {
		return w.refuse("%w", err)
	}
	return nil
}

func (w *workspace) create(ctx context.Context) error {
	if err := os.MkdirAll(w.directory, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	if err := w.inspect(); err != nil {
		return err
	}
	switch w.phase {
	case ready:
		return w.load(ctx)
	case preparing:
		return w.survey(ctx)
	default:
		return nil
	}
}

func (w *workspace) reserve(context.Context) error {
	draft := w.workload
	draft.Preparing = true
	if err := w.record(draft); err != nil {
		return err
	}
	w.phase = preparing
	return nil
}

// survey accepts only what an interrupted preparation can leave behind: no
// jobs or all of them, none attempted, and no ledger entry.
func (w *workspace) survey(ctx context.Context) error {
	if err := w.surveyQueue(ctx); err != nil {
		return w.refuse("%w", err)
	}
	blank, err := sqlite.IsBlank(ctx, filepath.Join(w.directory, ledgerFileName), busyTimeout)
	if err != nil {
		return w.refuse("%w", err)
	}
	if !blank {
		return w.refuse("%s holds records, but no worker has started", ledgerFileName)
	}
	return nil
}

func (w *workspace) surveyQueue(ctx context.Context) (err error) {
	path := filepath.Join(w.directory, queueFileName)
	blank, err := sqlite.IsBlank(ctx, path, busyTimeout)
	if err != nil || blank {
		return err
	}
	stored, err := queue.Open(ctx, path, busyTimeout)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stored.Close()) }()
	batch := w.workload.Batch
	if err := stored.Check(ctx, batch.MaxAttempts, batch.Lease, batchRetryDelay); err != nil {
		return err
	}
	jobs, err := match(ctx, stored, batch.Workload(), nil)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.Attempts > 0 {
			return fmt.Errorf("%s ran before the workspace was ready", job.ID)
		}
	}
	return nil
}

func (w *workspace) populate(ctx context.Context) error {
	var err error
	if w.site, err = openSite(ctx, w.directory, false); err != nil {
		return fmt.Errorf("prepare %s: %w", w.directory, err)
	}
	if err := w.site.enqueue(ctx, w.workload.Batch); err != nil {
		return fmt.Errorf("prepare %s: %w", w.directory, err)
	}
	if w.jobs, err = w.site.verify(ctx, w.workload); err != nil {
		return fmt.Errorf("prepare %s: %w", w.directory, err)
	}
	return nil
}

func (w *workspace) requireNoState() error {
	for _, name := range stateFiles {
		if _, err := os.Lstat(filepath.Join(w.directory, name)); err == nil {
			return w.refuse("it has %s but no workload record", name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect data directory: %w", err)
		}
	}
	return nil
}

// requireOwnFiles keeps all state inside the directory. Through a link, a batch
// and something outside it, such as a saved trace, could replace each other's
// files. SQLite also finds the write-ahead log by name, so a database with two
// names can lose changes.
func (w *workspace) requireOwnFiles() error {
	for _, name := range reservedFiles {
		info, err := os.Lstat(filepath.Join(w.directory, name))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return fmt.Errorf("inspect data directory: %w", err)
		case !info.Mode().IsRegular():
			return w.refuse("%s is not a regular file", name)
		case hardLinks(info) > 1:
			return w.refuse("%s has another hard link", name)
		}
	}
	return nil
}

func hardLinks(info os.FileInfo) uint64 {
	if status, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(status.Nlink)
	}
	return 1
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
	w.phase = ready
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

func (w *workspace) close(ctx context.Context) error {
	var failures []error
	if w.site != nil {
		failures = append(failures, w.site.close(ctx))
		w.site = nil
	}
	if w.lock != nil {
		failures = append(failures, w.lock.Close())
		w.lock = nil
	}
	return errors.Join(failures...)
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
// workspace, either under root or in any directory that already is one.
func HoldsState(path, root string) (bool, error) {
	name, directory := filepath.Base(path), filepath.Dir(path)
	parent, err := os.Stat(directory)
	if err != nil {
		return false, err
	}
	within := func(holder string) bool {
		info, err := os.Stat(holder)
		return root != "" && err == nil && os.SameFile(parent, info)
	}
	if within(root) && slices.ContainsFunc(trace.Policies, func(policy trace.Policy) bool {
		return strings.EqualFold(string(policy), name)
	}) {
		return true, nil
	}
	if !slices.ContainsFunc(reservedFiles, func(reserved string) bool { return strings.EqualFold(reserved, name) }) {
		return false, nil
	}
	return slices.ContainsFunc(trace.Policies, func(policy trace.Policy) bool {
		return within(filepath.Join(root, string(policy)))
	}) || slices.ContainsFunc(reservedFiles, func(reserved string) bool {
		return isState(filepath.Join(directory, reserved))
	}), nil
}

// isState treats every existing file as state unless it is a saved trace, so a
// damaged workspace stays protected too.
func isState(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	if !info.Mode().IsRegular() {
		return true
	}
	file, err := os.Open(path)
	if err != nil {
		return true
	}
	var header struct {
		Format string `json:"format"`
	}
	err = json.NewDecoder(file).Decode(&header)
	return errors.Join(err, file.Close()) != nil || header.Format != trace.Format
}
