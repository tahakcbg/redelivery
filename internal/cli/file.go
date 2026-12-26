package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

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

func checkDestination(path string) error {
	if path == "" {
		return nil
	}
	probe, err := os.CreateTemp(filepath.Dir(path), ".redelivery-*")
	if err != nil {
		return fmt.Errorf("save trace: %w", err)
	}
	return errors.Join(probe.Close(), os.Remove(probe.Name()))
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
	if err := errors.Join(trace.Encode(file, document), file.Chmod(0o644), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
