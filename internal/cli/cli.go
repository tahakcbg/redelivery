package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/tahakcbg/redelivery/internal/inspector"
	"github.com/tahakcbg/redelivery/internal/lab"
	"github.com/tahakcbg/redelivery/internal/sqlite"
	"github.com/tahakcbg/redelivery/internal/trace"
	"github.com/tahakcbg/redelivery/internal/worker"
)

const (
	exitOK          = 0
	exitFailure     = 1
	exitUsage       = 2
	exitInterrupted = 130
)

const usage = `Redelivery reproduces background-job failures against a local receiver.

Usage:
  redelivery demo    [--port N] [--trace FILE]       run every scenario and serve the inspector
  redelivery run     SCENARIO|all [--policy P] [--trace FILE]
  redelivery batch   [flags]                         run a seeded workload on a worker pool
  redelivery inspect [FILE] [--port N]               browse a saved trace
  redelivery verify  FILE                            check a trace and print its results
  redelivery version

Scenarios:
  none                the worker finishes normally
  crash-before-send   the worker is killed before it sends the request
  close-before-write  the receiver closes the connection before writing
  close-after-write   the receiver writes, then closes without responding
  crash-before-ack    the worker is killed after the response, before acknowledging
  overlap             a paused worker resumes after its lease expired

Policies: unkeyed, keyed or both (default both)
Run "redelivery COMMAND --help" for flags.
`

type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

type usageError struct{ message string }

func (e usageError) Error() string { return e.message }

var errInterrupted = errors.New("interrupted")

type command func(context.Context, []string, Streams) error

func Run(ctx context.Context, abort <-chan struct{}, args []string, streams Streams) int {
	batch := func(ctx context.Context, args []string, streams Streams) error {
		return runBatch(ctx, abort, args, streams)
	}
	commands := map[string]command{
		"demo": demo, "run": runScenarios, "batch": batch, "inspect": inspect, "verify": verify,
		"version": printVersion, "help": printHelp, "--help": printHelp, "-h": printHelp,
		lab.WorkerCommand: runWorker,
	}
	if len(args) == 0 {
		return report(printHelp(ctx, nil, streams), streams)
	}
	selected, known := commands[args[0]]
	if !known {
		return report(usageError{fmt.Sprintf("unknown command %q", args[0])}, streams)
	}
	return report(selected(ctx, args[1:], streams), streams)
}

func report(err error, streams Streams) int {
	var misuse usageError
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.As(err, &misuse):
		complain(streams, "redelivery: %s\nRun \"redelivery help\" for usage.\n", misuse)
		return exitUsage
	case errors.Is(err, errInterrupted), errors.Is(err, context.Canceled):
		complain(streams, "redelivery: %s\n", err)
		return exitInterrupted
	default:
		complain(streams, "redelivery: %s\n", err)
		return exitFailure
	}
}

func complain(streams Streams, format string, arguments ...any) {
	if _, err := fmt.Fprintf(streams.Err, format, arguments...); err != nil {
		os.Exit(exitFailure)
	}
}

func printHelp(_ context.Context, _ []string, streams Streams) error {
	_, err := io.WriteString(streams.Out, usage)
	return err
}

func printVersion(_ context.Context, _ []string, streams Streams) error {
	built := environment()
	_, err := fmt.Fprintf(streams.Out, "%s (%s, SQLite %s, %s/%s)\n", built.Tool, built.Go, built.SQLite, built.OS, built.Arch)
	return err
}

func runWorker(ctx context.Context, _ []string, streams Streams) error {
	return worker.Run(ctx, streams.In, streams.Out)
}

func demo(ctx context.Context, args []string, streams Streams) error {
	flags := newFlags("demo", streams)
	port := flags.Int("port", 0, "loopback port for the inspector (0 picks a free one)")
	path := flags.String("trace", "", "also save the trace to this file")
	if positional, err := parse(flags, args); err != nil {
		return err
	} else if len(positional) > 0 {
		return usageError{"demo takes no arguments"}
	}
	if err := checkPort(*port); err != nil {
		return err
	}
	destination, err := resolveDestination(*path, "")
	if err != nil {
		return err
	}
	runs, err := scenarioRuns(ctx, trace.Faults, trace.Policies)
	if err != nil {
		return err
	}
	document := newDocument(runs)
	if err := publish(document, destination, streams); err != nil {
		return err
	}
	name := "demo"
	if *path != "" {
		name = filepath.Base(*path)
	}
	return serve(ctx, *port, inspector.Source{Name: name, Document: &document}, streams)
}

func runScenarios(ctx context.Context, args []string, streams Streams) error {
	flags := newFlags("run", streams)
	policy := flags.String("policy", "both", "unkeyed, keyed or both")
	path := flags.String("trace", "", "save the trace to this file")
	positional, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usageError{"run needs one scenario, or all"}
	}
	faults := trace.Faults
	if positional[0] != "all" {
		fault := trace.Fault(positional[0])
		if !slices.Contains(trace.Faults, fault) {
			return usageError{fmt.Sprintf("unknown scenario %q", positional[0])}
		}
		faults = []trace.Fault{fault}
	}
	policies, err := parsePolicy(*policy)
	if err != nil {
		return err
	}
	destination, err := resolveDestination(*path, "")
	if err != nil {
		return err
	}
	runs, err := scenarioRuns(ctx, faults, policies)
	if err != nil {
		return err
	}
	return publish(newDocument(runs), destination, streams)
}

func scenarioRuns(ctx context.Context, faults []trace.Fault, policies []trace.Policy) ([]trace.Run, error) {
	laboratory, err := newLab()
	if err != nil {
		return nil, err
	}
	var runs []trace.Run
	for _, fault := range faults {
		for _, policy := range policies {
			run, err := laboratory.RunScenario(ctx, fault, policy)
			if ctx.Err() != nil {
				return nil, errInterrupted
			}
			if err != nil {
				return nil, err
			}
			runs = append(runs, run)
		}
	}
	return runs, nil
}

func runBatch(ctx context.Context, abort <-chan struct{}, args []string, streams Streams) (err error) {
	flags := newFlags("batch", streams)
	batch := lab.Batch{}
	flags.IntVar(&batch.Jobs, "jobs", 100, fmt.Sprintf("unique requests, up to %d", trace.MaxJobs))
	flags.IntVar(&batch.Workers, "workers", 4, fmt.Sprintf("worker processes, up to %d", lab.MaxWorkers))
	flags.Int64Var(&batch.Seed, "seed", 1, "seed for request sizes and fault placement")
	flags.Float64Var(&batch.FaultRate, "fault-rate", 0.2, "share of requests whose first attempt fails, 0 to 1")
	flags.IntVar(&batch.MaxAttempts, "max-attempts", 5, "attempts before a job is dead-lettered")
	flags.DurationVar(&batch.Lease, "lease", 2*time.Second, "claim lease; the request timeout is half of it")
	policy := flags.String("policy", "both", "unkeyed, keyed or both")
	path := flags.String("trace", "", "save the trace to this file")
	data := flags.String("data", "", "keep databases here; repeat the command to resume an interrupted batch")
	positional, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return usageError{"batch takes flags only"}
	}
	if err := batch.Validate(); err != nil {
		return usageError{err.Error()}
	}
	policies, err := parsePolicy(*policy)
	if err != nil {
		return err
	}
	laboratory, err := newLab()
	if err != nil {
		return err
	}
	laboratory.Abort = abort
	root := *data
	if root != "" {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return fmt.Errorf("create data directory: %w", err)
		}
	} else {
		if root, err = os.MkdirTemp("", "redelivery-"); err != nil {
			return fmt.Errorf("create run directory: %w", err)
		}
		defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	}
	destination, err := resolveDestination(*path, root)
	if err != nil {
		return err
	}
	var runs []trace.Run
	for _, policy := range policies {
		if ctx.Err() != nil {
			break
		}
		meter := newMeter(streams.Err, string(policy))
		run, err := laboratory.RunBatch(ctx, batch, policy, filepath.Join(root, string(policy)), meter.update)
		if err := errors.Join(err, meter.finish()); err != nil {
			return err
		}
		runs = append(runs, run)
	}
	if len(runs) == 0 {
		return errInterrupted
	}
	if err := publish(newDocument(runs), destination, streams); err != nil {
		return err
	}
	if len(runs) == len(policies) && runs[len(runs)-1].Status == trace.Complete {
		return nil
	}
	if *data != "" {
		return fmt.Errorf("%w; repeat the command to resume from %s", errInterrupted, *data)
	}
	return errInterrupted
}

func inspect(ctx context.Context, args []string, streams Streams) error {
	flags := newFlags("inspect", streams)
	port := flags.Int("port", 0, "loopback port (0 picks a free one)")
	positional, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(positional) > 1 {
		return usageError{"inspect takes at most one trace file"}
	}
	if err := checkPort(*port); err != nil {
		return err
	}
	var source inspector.Source
	if len(positional) == 1 {
		document, err := loadTrace(positional[0])
		if err != nil {
			return err
		}
		source = inspector.Source{Name: filepath.Base(positional[0]), Document: &document}
	}
	return serve(ctx, *port, source, streams)
}

func verify(_ context.Context, args []string, streams Streams) error {
	positional, err := parse(newFlags("verify", streams), args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usageError{"verify needs one trace file"}
	}
	document, err := loadTrace(positional[0])
	if err != nil {
		return err
	}
	return printResults(streams.Out, document)
}

func checkPort(port int) error {
	if port < 0 || port > 65535 {
		return usageError{"port must be between 0 and 65535"}
	}
	return nil
}

func serve(ctx context.Context, port int, source inspector.Source, streams Streams) error {
	return inspector.Serve(ctx, port, source, func(url string) error {
		_, err := fmt.Fprintf(streams.Out, "Inspector: %s (Ctrl-C to stop)\n", url)
		return err
	})
}

func publish(document trace.Document, path string, streams Streams) error {
	if err := printResults(streams.Out, document); err != nil {
		return err
	}
	if path == "" {
		return nil
	}
	return saveTrace(path, document)
}

func newLab() (lab.Lab, error) {
	executable, err := os.Executable()
	if err != nil {
		return lab.Lab{}, fmt.Errorf("locate the redelivery executable: %w", err)
	}
	return lab.Lab{Executable: executable}, nil
}

func newDocument(runs []trace.Run) trace.Document {
	return trace.Document{Format: trace.Format, Version: trace.Version, Environment: environment(), Runs: runs}
}

func environment() trace.Environment {
	version := "development"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
	return trace.Environment{
		Tool: "redelivery " + version, Go: runtime.Version(), SQLite: sqlite.Version, OS: runtime.GOOS, Arch: runtime.GOARCH,
	}
}

func newFlags(name string, streams Streams) *flag.FlagSet {
	flags := flag.NewFlagSet("redelivery "+name, flag.ContinueOnError)
	flags.SetOutput(streams.Out)
	return flags
}

func parse(flags *flag.FlagSet, args []string) (positional []string, err error) {
	printed := flags.Output()
	flags.SetOutput(io.Discard)
	for {
		if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(printed)
			flags.Usage()
			return nil, err
		} else if err != nil {
			return nil, usageError{err.Error()}
		}
		if flags.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

func parsePolicy(value string) ([]trace.Policy, error) {
	if value == "both" {
		return trace.Policies, nil
	}
	if !slices.Contains(trace.Policies, trace.Policy(value)) {
		return nil, usageError{fmt.Sprintf("unknown policy %q; use unkeyed, keyed or both", value)}
	}
	return []trace.Policy{trace.Policy(value)}, nil
}
