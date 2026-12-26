package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tahakcbg/redelivery/internal/lab"
	"github.com/tahakcbg/redelivery/internal/trace"
)

func loadTrace(path string) (document trace.Document, err error) {
	file, err := os.Open(path)
	if err != nil {
		return document, fmt.Errorf("open trace: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	document, err = trace.Decode(file)
	if err != nil {
		return document, fmt.Errorf("%s: %w", path, err)
	}
	return document, nil
}

// resolveDestination finds the file a trace will replace, so that a link or an
// alternative spelling cannot point it at the state of a batch under data.
func resolveDestination(path, data string) (string, error) {
	if path == "" {
		return "", nil
	}
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		resolved, err = filepath.EvalSymlinks(filepath.Dir(path))
		resolved = filepath.Join(resolved, filepath.Base(path))
	}
	if err != nil {
		return "", fmt.Errorf("save trace: %w", err)
	}
	if info, err := os.Stat(resolved); err == nil && !info.Mode().IsRegular() {
		return "", usageError{fmt.Sprintf("cannot save a trace to %s: it is not a regular file", path)}
	}
	reserved, err := lab.HoldsState(resolved, data)
	if err != nil {
		return "", fmt.Errorf("save trace: %w", err)
	}
	if reserved {
		return "", usageError{fmt.Sprintf("cannot save a trace to %s: batches keep their state there", path)}
	}
	probe, err := os.CreateTemp(filepath.Dir(resolved), ".redelivery-*")
	if err != nil {
		return "", fmt.Errorf("save trace: %w", err)
	}
	return resolved, errors.Join(probe.Close(), os.Remove(probe.Name()))
}

func saveTrace(path string, document trace.Document) (err error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".redelivery-*")
	if err != nil {
		return fmt.Errorf("save trace: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(fmt.Errorf("save trace: %w", err), os.Remove(file.Name()))
		}
	}()
	if err := errors.Join(trace.Encode(file, document), file.Chmod(0o644), file.Sync(), file.Close()); err != nil {
		return err
	}
	reserved, err := lab.HoldsState(path, "")
	if err != nil {
		return err
	}
	if reserved {
		return fmt.Errorf("another batch now keeps its state in %s", filepath.Dir(path))
	}
	return os.Rename(file.Name(), path)
}
