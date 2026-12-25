package lab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tahakcbg/redelivery/internal/trace"
)

const (
	manifestName     = "workload.json"
	maxManifestBytes = 4 << 10
)

type manifest struct {
	Policy trace.Policy `json:"policy"`
	Batch  Batch        `json:"batch"`
}

type workspace struct {
	directory string
	file      *os.File
}

func openWorkspace(directory string, expected manifest) (*workspace, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	path := filepath.Join(directory, manifestName)
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open data directory: %w", err)
	}
	w := &workspace{directory: directory, file: file}
	if err := w.claim(expected); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return w, nil
}

func (w *workspace) claim(expected manifest) error {
	if err := syscall.Flock(int(w.file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("%s is in use by another batch: %w", w.directory, err)
	}
	want, err := json.Marshal(expected)
	if err != nil {
		return fmt.Errorf("encode workload: %w", err)
	}
	stored, err := io.ReadAll(io.LimitReader(w.file, maxManifestBytes))
	if err != nil {
		return fmt.Errorf("read %s: %w", w.file.Name(), err)
	}
	if len(stored) > 0 {
		if !bytes.Equal(stored, want) {
			return fmt.Errorf("%s holds a different workload; repeat its original flags or choose another directory", w.directory)
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(w.directory, queueFileName)); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(fmt.Errorf("%s has a queue but no workload record; choose another directory", w.directory), err)
	}
	if _, err := w.file.Write(want); err != nil {
		return fmt.Errorf("write %s: %w", w.file.Name(), err)
	}
	if err := w.file.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", w.file.Name(), err)
	}
	return nil
}

func (w *workspace) close() error {
	return w.file.Close()
}
