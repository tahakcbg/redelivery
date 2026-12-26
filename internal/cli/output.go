package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/tahakcbg/redelivery/internal/trace"
)

func printResults(out io.Writer, document trace.Document) error {
	var scenarios, batches []trace.Run
	for _, run := range document.Runs {
		if run.Clock == trace.LogicalClock {
			scenarios = append(scenarios, run)
		} else {
			batches = append(batches, run)
		}
	}
	if len(scenarios) > 0 {
		if err := printScenarios(out, scenarios); err != nil {
			return err
		}
	}
	for _, run := range batches {
		if err := printBatch(out, run); err != nil {
			return err
		}
	}
	return nil
}

func printScenarios(out io.Writer, runs []trace.Run) error {
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	rows := [][]any{{"SCENARIO", "POLICY", "FIRST ATTEMPT", "ATTEMPTS", "ENTRIES", "EXPECTED"}}
	for _, run := range runs {
		for _, job := range run.Jobs {
			rows = append(rows, []any{job.Fault, run.Policy, firstObservation(run, job.ID), job.Attempts, job.Entries, 1})
		}
	}
	for _, row := range rows {
		if _, err := fmt.Fprintf(table, "%v\t%v\t%v\t%v\t%v\t%v\n", row...); err != nil {
			return err
		}
	}
	return table.Flush()
}

func firstObservation(run trace.Run, job string) string {
	for _, event := range run.Events {
		if event.Job != job || event.Attempt != 1 {
			continue
		}
		switch event.Kind {
		case trace.RequestFailed:
			return event.Detail
		case trace.Responded:
			return "response " + event.Outcome
		case trace.Killed:
			return "worker killed before sending"
		default:
			continue
		}
	}
	return "not attempted"
}

func printBatch(out io.Writer, run trace.Run) error {
	workload, summary := run.Workload, run.Summary
	latency := "not measured"
	if summary.LatencySamples > 0 {
		latency = fmt.Sprintf("p50 %s, p95 %s", microseconds(summary.LatencyP50US), microseconds(summary.LatencyP95US))
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	rows := [][2]string{
		{"policy", string(run.Policy)},
		{"status", string(run.Status)},
		{"workload", fmt.Sprintf("%d jobs, %d workers, seed %d, fault rate %g", workload.Jobs, workload.Workers, workload.Seed, workload.FaultRate)},
		{"wall time", microseconds(run.WallUS)},
		{"jobs per second", strconv.FormatFloat(summary.JobsPerSecond, 'f', 1, 64)},
		{"attempts", fmt.Sprintf("%d (%d retries)", summary.Attempts, summary.Retries)},
		{"done / dead / open", fmt.Sprintf("%d / %d / %d", summary.Done, summary.Dead, summary.Open)},
		{"claim to ack", latency},
		{"queue lock wait", fmt.Sprintf("total %s, p95 %s", microseconds(summary.QueueLockWaitUS), microseconds(summary.QueueLockWaitP95))},
		{"stale results", strconv.Itoa(summary.StaleAcks)},
		{"missing records", strconv.Itoa(summary.MissingJobs)},
		{"duplicated requests", fmt.Sprintf("%d (%d extra entries)", summary.DuplicatedJobs, summary.ExtraEntries)},
		{"wrong units", strconv.Itoa(summary.WrongUnitJobs)},
	}
	for _, row := range rows {
		if _, err := fmt.Fprintf(table, "%s\t%s\n", row[0], row[1]); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(table); err != nil {
		return err
	}
	return table.Flush()
}

func microseconds(value int64) string {
	return (time.Duration(value) * time.Microsecond).String()
}

type meter struct {
	out     io.Writer
	policy  trace.Policy
	enabled bool
	percent int
	err     error
}

func newMeter(out io.Writer) *meter {
	m := &meter{out: out, percent: -1}
	if file, ok := out.(*os.File); ok {
		info, err := file.Stat()
		m.enabled = err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	return m
}

func (m *meter) update(policy trace.Policy, settled, total int) {
	if policy != m.policy {
		m.err = m.finish()
		m.policy, m.percent = policy, -1
	}
	percent := settled * 100 / total
	if !m.enabled || m.err != nil || percent == m.percent {
		return
	}
	m.percent = percent
	_, m.err = fmt.Fprintf(m.out, "\r%s: %d/%d jobs", policy, settled, total)
}

func (m *meter) finish() error {
	if m.percent < 0 || m.err != nil {
		return m.err
	}
	_, err := fmt.Fprintln(m.out)
	return err
}
