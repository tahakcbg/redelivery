package trace

import "slices"

const (
	Format  = "redelivery-trace"
	Version = 1

	MaxBytes      = 64 << 20
	MaxRuns       = 16
	MaxJobs       = 10_000
	MaxEvents     = 500_000
	MaxJobEvents  = 1_000
	MaxTextLength = 256
	MaxAttempts   = 20
	MaxInteger    = 1<<53 - 1
)

type Kind string

const (
	Enqueued     Kind = "enqueued"
	Claimed      Kind = "claimed"
	LeaseExpired Kind = "lease_expired"
	Acknowledged Kind = "acknowledged"
	AckRejected  Kind = "ack_rejected"
	Released     Kind = "released"
	Dead         Kind = "dead"

	Sent          Kind = "sent"
	Responded     Kind = "responded"
	RequestFailed Kind = "request_failed"
	Paused        Kind = "paused"
	Resumed       Kind = "resumed"
	Killed        Kind = "killed"

	Received         Kind = "received"
	Recorded         Kind = "recorded"
	Deduplicated     Kind = "deduplicated"
	Refused          Kind = "refused"
	Replied          Kind = "replied"
	ConnectionClosed Kind = "connection_closed"
)

type Lane string

const (
	QueueLane    Lane = "queue"
	WorkerLane   Lane = "worker"
	ReceiverLane Lane = "receiver"
)

var lanes = map[Kind]Lane{
	Enqueued:         QueueLane,
	Claimed:          QueueLane,
	LeaseExpired:     QueueLane,
	Acknowledged:     QueueLane,
	AckRejected:      QueueLane,
	Released:         QueueLane,
	Dead:             QueueLane,
	Sent:             WorkerLane,
	Responded:        WorkerLane,
	RequestFailed:    WorkerLane,
	Paused:           WorkerLane,
	Resumed:          WorkerLane,
	Killed:           WorkerLane,
	Received:         ReceiverLane,
	Recorded:         ReceiverLane,
	Deduplicated:     ReceiverLane,
	Refused:          ReceiverLane,
	Replied:          ReceiverLane,
	ConnectionClosed: ReceiverLane,
}

func (k Kind) Lane() Lane { return lanes[k] }

type Policy string

const (
	Unkeyed Policy = "unkeyed"
	Keyed   Policy = "keyed"
)

var Policies = []Policy{Unkeyed, Keyed}

type Fault string

const (
	NoFault          Fault = "none"
	CrashBeforeSend  Fault = "crash-before-send"
	CloseBeforeWrite Fault = "close-before-write"
	CloseAfterWrite  Fault = "close-after-write"
	CrashBeforeAck   Fault = "crash-before-ack"
	Overlap          Fault = "overlap"
)

var Faults = []Fault{NoFault, CrashBeforeSend, CloseBeforeWrite, CloseAfterWrite, CrashBeforeAck, Overlap}

type Clock string

const (
	LogicalClock Clock = "logical"
	WallClock    Clock = "wall"
)

type Status string

const (
	Complete    Status = "complete"
	Interrupted Status = "interrupted"
)

type JobState string

const (
	Open       JobState = "open"
	Done       JobState = "done"
	DeadLetter JobState = "dead"
)

type Document struct {
	Format      string      `json:"format"`
	Version     int         `json:"version"`
	Environment Environment `json:"environment"`
	Runs        []Run       `json:"runs"`
}

type Environment struct {
	Tool   string `json:"tool"`
	Go     string `json:"go"`
	SQLite string `json:"sqlite"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
}

type Run struct {
	ID       string   `json:"id"`
	Policy   Policy   `json:"policy"`
	Clock    Clock    `json:"clock"`
	Status   Status   `json:"status"`
	Resumed  bool     `json:"resumed"`
	Workload Workload `json:"workload"`
	WallUS   int64    `json:"wall_us"`
	Jobs     []Job    `json:"jobs"`
	Events   []Event  `json:"events"`
	Summary  Summary  `json:"summary"`
}

type Workload struct {
	Seed             int64   `json:"seed"`
	Jobs             int     `json:"jobs"`
	Workers          int     `json:"workers"`
	FaultRate        float64 `json:"fault_rate"`
	MaxAttempts      int     `json:"max_attempts"`
	LeaseUS          int64   `json:"lease_us"`
	RetryDelayUS     int64   `json:"retry_delay_us"`
	RequestTimeoutUS int64   `json:"request_timeout_us"`
}

type Job struct {
	ID            string   `json:"id"`
	Units         int64    `json:"units"`
	Fault         Fault    `json:"fault"`
	State         JobState `json:"state"`
	Attempts      int      `json:"attempts"`
	Entries       int      `json:"entries"`
	RecordedUnits int64    `json:"recorded_units"`
}

type Event struct {
	Seq        int    `json:"seq"`
	AtUS       int64  `json:"at_us"`
	Kind       Kind   `json:"kind"`
	Job        string `json:"job"`
	Attempt    int    `json:"attempt"`
	Worker     string `json:"worker,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Entries    int    `json:"entries,omitempty"`
	LockWaitUS int64  `json:"lock_wait_us,omitempty"`
}

type Summary struct {
	Done             int     `json:"done"`
	Dead             int     `json:"dead"`
	Open             int     `json:"open"`
	Attempts         int     `json:"attempts"`
	Retries          int     `json:"retries"`
	Requests         int     `json:"requests"`
	StaleAcks        int     `json:"stale_acks"`
	Entries          int     `json:"entries"`
	MissingJobs      int     `json:"missing_jobs"`
	DuplicatedJobs   int     `json:"duplicated_jobs"`
	ExtraEntries     int     `json:"extra_entries"`
	WrongUnitJobs    int     `json:"wrong_unit_jobs"`
	JobsPerSecond    float64 `json:"jobs_per_second"`
	LatencySamples   int     `json:"latency_samples"`
	LatencyP50US     int64   `json:"latency_p50_us"`
	LatencyP95US     int64   `json:"latency_p95_us"`
	QueueLockWaitUS  int64   `json:"queue_lock_wait_us"`
	QueueLockWaitP95 int64   `json:"queue_lock_wait_p95_us"`
}

func Summarize(run Run) Summary {
	var summary Summary
	for _, job := range run.Jobs {
		switch job.State {
		case Done:
			summary.Done++
		case DeadLetter:
			summary.Dead++
		case Open:
			summary.Open++
		}
		summary.Attempts += job.Attempts
		summary.Retries += max(0, job.Attempts-1)
		summary.Entries += job.Entries
		switch {
		case job.Entries == 0:
			if job.State != Open {
				summary.MissingJobs++
			}
		case job.Entries > 1:
			summary.DuplicatedJobs++
			summary.ExtraEntries += job.Entries - 1
		}
		if job.RecordedUnits != job.Units*int64(job.Entries) {
			summary.WrongUnitJobs++
		}
	}

	claimedAt := make(map[string]int64)
	var latencies, lockWaits []int64
	acknowledged := 0
	for _, event := range run.Events {
		switch event.Kind {
		case Claimed:
			if event.Attempt == 1 {
				claimedAt[event.Job] = event.AtUS
			}
			lockWaits = append(lockWaits, event.LockWaitUS)
		case Acknowledged:
			acknowledged++
			if started, ok := claimedAt[event.Job]; ok {
				latencies = append(latencies, event.AtUS-started)
			}
			lockWaits = append(lockWaits, event.LockWaitUS)
		case AckRejected:
			summary.StaleAcks++
			lockWaits = append(lockWaits, event.LockWaitUS)
		case Released, Dead:
			if event.Worker != "" {
				lockWaits = append(lockWaits, event.LockWaitUS)
			}
		case Received:
			summary.Requests++
		default:
			continue
		}
	}
	for _, wait := range lockWaits {
		summary.QueueLockWaitUS = min(summary.QueueLockWaitUS+wait, MaxInteger+1)
	}
	summary.QueueLockWaitP95 = percentile(lockWaits, 95)
	if run.Clock == WallClock {
		summary.LatencySamples = len(latencies)
		summary.LatencyP50US = percentile(latencies, 50)
		summary.LatencyP95US = percentile(latencies, 95)
		if run.WallUS > 0 {
			summary.JobsPerSecond = float64(acknowledged) / (float64(run.WallUS) / 1e6)
		}
	}
	return summary
}

func percentile(samples []int64, rank int) int64 {
	if len(samples) == 0 {
		return 0
	}
	slices.Sort(samples)
	return samples[(len(samples)*rank+99)/100-1]
}
