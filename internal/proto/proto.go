// Package proto is what the client and the worker say to each other: one request as a line of
// JSON, answered by a stream of events, a line each.
package proto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// Version changes whenever an older client or worker would misread the other side.
const Version = 2

// InsideVariable is set to 1 for everything a run starts.
const InsideVariable = "HEAVYLANE"

type Op string

const (
	// OpOpen asks where to push a project's code and whether a run already answers for the key.
	OpOpen Op = "open"
	// OpSubmit queues a job and follows it, or follows a run that already answers for it. Sent twice
	// with the same Ref, it still queues one.
	OpSubmit Op = "submit"
	// OpAttach follows a run already known to the worker, from a byte of its log.
	OpAttach Op = "attach"
	// OpWatch is OpAttach by an onlooker: the run doesn't depend on it.
	OpWatch Op = "watch"
	// OpCancel stops a run. On a connection that follows one, it lets go of that run, which stops
	// unless somebody else follows it too.
	OpCancel Op = "cancel"
	// OpList asks for every run the worker remembers.
	OpList Op = "list"
	// OpFeed asks for every run there ever was, in brief, then for each change as it happens.
	OpFeed Op = "feed"
	// OpArtifacts asks for the files a failed run left, as a gzipped tar.
	OpArtifacts Op = "artifacts"
)

type Request struct {
	Version int    `json:"version"`
	Op      Op     `json:"op"`
	Project string `json:"project,omitempty"`
	Key     string `json:"key,omitempty"`
	// Format is the hash function of the project's repository, sent with OpOpen.
	Format string `json:"format,omitempty"`
	Job    *Job   `json:"job,omitempty"`
	// Again, sent with OpSubmit, asks for a run of its own whatever is known.
	Again bool `json:"again,omitempty"`
	// Priority, sent with OpAttach, raises a run that still waits with a lower one.
	Priority Priority `json:"priority,omitempty"`
	Run      int      `json:"run,omitempty"`
	Offset   int64    `json:"offset,omitempty"`
}

// Job is one command to run on one state of a project's code, with what it may use. What it leaves out on
// the way is only what was never set: an empty list differs from none in its Key.
type Job struct {
	Project string `json:"project"`
	// Check is the name of the check in the project's settings the command matched.
	Check string `json:"check"`
	// Label says whose run this is in lists: the branch it was sent from.
	Label string `json:"label"`
	// Commit holds the code, Ref names it on the worker, and Tree is the hash of its files alone.
	Ref    string            `json:"ref,omitzero"`
	Commit string            `json:"commit,omitzero"`
	Tree   string            `json:"tree,omitzero"`
	Dir    string            `json:"dir,omitzero"`
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env,omitzero"`
	// Passed are the client's own variables. Placeholders in them are not the settings' and stay.
	Passed map[string]string `json:"passed,omitzero"`
	// Prepare is a shell script run in the project's root before the command.
	Prepare   string   `json:"prepare,omitzero"`
	Artifacts []string `json:"artifacts,omitzero"`

	Priority Priority      `json:"priority"`
	CPUs     int           `json:"cpus"`
	Memory   int64         `json:"memory"`
	Timeout  time.Duration `json:"timeout"`
}

// TreeRef names the files of a snapshot beside its commit. Git looks at such names, not into commits
// without a parent, to tell which files the other side has already and need not be sent.
func TreeRef(ref string) string { return ref + treeSuffix }

// IsTreeRef tells such a name from a snapshot's own.
func IsTreeRef(ref string) bool { return strings.HasSuffix(ref, treeSuffix) }

const treeSuffix = "-tree"

// Format tells the hash function of a repository by one of its hashes.
func Format(hash string) string {
	if len(hash) == sha256.Size*2 {
		return "sha256"
	}
	return "sha1"
}

// Key names everything the outcome of a job depends on. Two jobs with one key are the same check of
// the same files within the same limits, whichever commit holds them.
func (job Job) Key() string {
	encoded, err := json.Marshal([]any{job.Project, job.Tree, job.Dir, job.Argv, job.Env, job.Passed, job.Prepare, job.Artifacts, job.CPUs, job.Memory, job.Timeout})
	if err != nil {
		panic(err) // Strings and maps of strings always encode.
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

type State string

const (
	Waiting  State = "waiting"
	Running  State = "running"
	Finished State = "finished"
)

// Outcome says how a run ended, beyond its exit code.
type Outcome string

const (
	Passed    Outcome = "passed"
	Failed    Outcome = "failed"
	TimedOut  Outcome = "timed out"
	OutOfMem  Outcome = "out of memory"
	Cancelled Outcome = "cancelled"
	// Broken is the worker's own fault: the command never ran.
	Broken Outcome = "broken"
)

// Run is a job as the worker keeps it.
type Run struct {
	ID       int       `json:"id"`
	Job      Job       `json:"job"`
	State    State     `json:"state"`
	Queued   time.Time `json:"queued"`
	Started  time.Time `json:"started,omitzero"`
	Finished time.Time `json:"finished,omitzero"`

	Outcome      Outcome       `json:"outcome,omitempty"`
	Exit         int           `json:"exit"`
	Problem      string        `json:"problem,omitempty"`
	PeakMemory   int64         `json:"peakMemory,omitempty"`
	CPUTime      time.Duration `json:"cpuTime,omitempty"`
	HasArtifacts bool          `json:"hasArtifacts,omitempty"`
}

// Brief is what stays of a run when its code, variables and log are gone: what ran, for how long and
// what came of it.
func (run Run) Brief() Run {
	job := run.Job
	run.Job = Job{Project: job.Project, Check: job.Check, Label: job.Label, Argv: job.Argv,
		Priority: job.Priority, CPUs: job.CPUs, Memory: job.Memory, Timeout: job.Timeout}
	return run
}

// Host is what the worker shares out among the runs, and how long it keeps a finished one.
type Host struct {
	CPUs   int           `json:"cpus"`
	Memory int64         `json:"memory"`
	Keep   time.Duration `json:"keep"`
}

// Event is one line of an answer. Exactly one field is set, apart from Offset beside Log.
type Event struct {
	Error string `json:"error,omitempty"`
	// Repo answers OpOpen: the path of the project's repository on the worker.
	Repo string `json:"repo,omitempty"`
	// Known answers OpOpen beside Repo: a run with the key that passed or is still to finish.
	Known *Run `json:"known,omitempty"`
	// Run is sent when a followed run is queued, starts and finishes. The last one is Finished.
	Run *Run `json:"run,omitempty"`
	// Ahead lists what a waiting run waits for, sent whenever that changes.
	Ahead []Run `json:"ahead,omitempty"`
	// Log is a piece of the run's output, and Offset the byte after it.
	Log    []byte `json:"log,omitempty"`
	Offset int64  `json:"offset,omitempty"`
	// Runs answers OpList, and OpFeed piece by piece.
	Runs *[]Run `json:"runs,omitempty"`
	// Host begins the answer to OpFeed.
	Host *Host `json:"host,omitempty"`
	// Artifacts is a piece of the archive.
	Artifacts []byte `json:"artifacts,omitempty"`
	// Done ends an archive, and in a feed the part that was there before it.
	Done bool `json:"done,omitempty"`
}
