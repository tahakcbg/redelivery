package lab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/tahakcbg/redelivery/internal/trace"
	"github.com/tahakcbg/redelivery/internal/worker"
)

const (
	WorkerCommand  = "worker"
	maxStderrBytes = 4 << 10
	exitDeadline   = 5 * time.Second
)

type process struct {
	name       string
	command    *exec.Cmd
	stdin      io.WriteCloser
	directives *json.Encoder
	reports    *json.Decoder
	stderr     tail
}

func startWorker(ctx context.Context, executable string, config worker.Config) (*process, error) {
	p := &process{name: config.Name}
	p.command = exec.CommandContext(ctx, executable, WorkerCommand)
	p.command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p.command.WaitDelay = exitDeadline
	p.command.Stderr = &p.stderr
	stdin, err := p.command.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", p.name, err)
	}
	stdout, err := p.command.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", p.name, err)
	}
	if err := p.command.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", p.name, err)
	}
	p.stdin = stdin
	p.directives = json.NewEncoder(stdin)
	p.reports = json.NewDecoder(stdout)
	if err := p.directives.Encode(config); err != nil {
		return nil, errors.Join(fmt.Errorf("configure %s: %w", p.name, err), p.abandon())
	}
	return p, nil
}

func (p *process) next() (report worker.Report, running bool, err error) {
	err = p.reports.Decode(&report)
	if errors.Is(err, io.EOF) {
		return report, false, nil
	}
	if err != nil {
		return report, false, fmt.Errorf("read report from %s: %w", p.name, err)
	}
	return report, true, nil
}

func (p *process) proceed(directive worker.Directive) error {
	if err := p.directives.Encode(directive); err != nil {
		return fmt.Errorf("direct %s: %w", p.name, err)
	}
	return nil
}

func (p *process) wait() error {
	if err := p.command.Wait(); err != nil {
		return fmt.Errorf("%s stopped: %w: %s", p.name, err, p.stderr.String())
	}
	return nil
}

func (p *process) kill() error {
	if err := p.command.Process.Kill(); err != nil {
		return fmt.Errorf("kill %s: %w", p.name, err)
	}
	var exit *exec.ExitError
	if err := p.command.Wait(); !errors.As(err, &exit) {
		return fmt.Errorf("%s was not killed: %w", p.name, err)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); !ok || status.Signal() != syscall.SIGKILL {
		return fmt.Errorf("%s was not stopped by SIGKILL: %w", p.name, exit)
	}
	return nil
}

func (p *process) abandon() error {
	err := p.command.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		err = nil
	}
	var exit *exec.ExitError
	if waited := p.command.Wait(); !errors.As(waited, &exit) {
		err = errors.Join(err, waited)
	}
	if message := p.stderr.String(); message != "" {
		err = errors.Join(err, fmt.Errorf("%s reported: %s", p.name, message))
	}
	return err
}

func (r *recorder) report(p *process, report worker.Report) {
	r.record(trace.Event{
		Kind: report.Kind, Job: report.Job, Attempt: report.Attempt, Worker: p.name,
		Outcome: report.Outcome, Detail: report.Detail, LockWaitUS: report.LockWaitUS,
	})
}

type tail struct {
	content []byte
}

func (t *tail) Write(chunk []byte) (int, error) {
	t.content = append(t.content, chunk...)
	if excess := len(t.content) - maxStderrBytes; excess > 0 {
		t.content = append(t.content[:0], t.content[excess:]...)
	}
	return len(chunk), nil
}

func (t *tail) String() string {
	return strings.TrimSpace(string(t.content))
}
