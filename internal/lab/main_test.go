package lab_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/tahakcbg/redelivery/internal/lab"
	"github.com/tahakcbg/redelivery/internal/worker"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == lab.WorkerCommand {
		if err := worker.Run(context.Background(), os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if err := os.Setenv("GORACE", "atexit_sleep_ms=0"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func testLab(t *testing.T) lab.Lab {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return lab.Lab{Executable: executable}
}
