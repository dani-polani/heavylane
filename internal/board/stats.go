package board

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

// Tally sums up a group of finished runs. Durations go to the page in seconds.
type Tally struct {
	Name string `json:"name"`
	Runs int    `json:"runs"`
	// Failed counts what ended with an error, at a limit or by the worker's fault, and Cancelled what was
	// called off. The rest passed.
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
	// Ran is the time from start to end, Waited the time in the queue before it, and Worked the time of
	// the processor, all added up.
	Ran         float64 `json:"ran"`
	Waited      float64 `json:"waited"`
	LongestWait float64 `json:"longestWait"`
	Worked      float64 `json:"worked"`
	// Usual is the median time of the runs that passed.
	Usual float64 `json:"usual"`
	// Peak is the most memory one of them took.
	Peak   int64   `json:"peak"`
	Checks []Tally `json:"checks,omitempty"`

	passes []float64
}

func (tally *Tally) add(run proto.Run) {
	tally.Runs++
	switch run.Outcome {
	case proto.Passed:
		tally.passes = append(tally.passes, ran(run))
	case proto.Cancelled:
		tally.Cancelled++
	default:
		tally.Failed++
	}
	tally.Ran += ran(run)
	tally.Waited += waited(run)
	tally.LongestWait = max(tally.LongestWait, waited(run))
	tally.Worked += run.CPUTime.Seconds()
	tally.Peak = max(tally.Peak, run.PeakMemory)
}

func ran(run proto.Run) float64 {
	if run.Started.IsZero() {
		return 0
	}
	return run.Finished.Sub(run.Started).Seconds()
}

// waited is the time before the start. A run called off in the queue waited until then.
func waited(run proto.Run) float64 {
	if run.Started.IsZero() {
		return run.Finished.Sub(run.Queued).Seconds()
	}
	return run.Started.Sub(run.Queued).Seconds()
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(values))
	return (sorted[(len(sorted)-1)/2] + sorted[len(sorted)/2]) / 2
}

// Bucket is one column of the chart: the time each project's runs took in an hour, a day or a month.
type Bucket struct {
	Start time.Time          `json:"start"`
	Runs  int                `json:"runs"`
	Ran   map[string]float64 `json:"ran"`
}

// Period is the statistics of a stretch of time up to now.
type Period struct {
	Name string `json:"name"`
	// Unit is what a bucket spans: "hour", "day" or "month".
	Unit     string   `json:"unit"`
	All      Tally    `json:"all"`
	Projects []Tally  `json:"projects"`
	Buckets  []Bucket `json:"buckets"`
}

// longChart is the most days shown one by one. A longer history is shown by month.
const longChart = 62

// periods sums the finished runs up for each period the page offers. The runs are in order of their end.
func periods(finished []proto.Run, now time.Time) []Period {
	today := midnight(now)
	first := today
	if len(finished) > 0 {
		first = midnight(finished[0].Finished.In(now.Location()))
	}
	tomorrow := today.AddDate(0, 0, 1)
	all := span("All time", "day", first, tomorrow, finished)
	if len(all.Buckets) > longChart {
		month := time.Date(first.Year(), first.Month(), 1, 0, 0, 0, 0, now.Location())
		all = span("All time", "month", month, tomorrow, finished)
	}
	return []Period{
		span("Today", "hour", today, tomorrow, finished),
		span("7 days", "day", today.AddDate(0, 0, -6), tomorrow, finished),
		span("30 days", "day", today.AddDate(0, 0, -29), tomorrow, finished),
		all,
	}
}

func midnight(moment time.Time) time.Time {
	return time.Date(moment.Year(), moment.Month(), moment.Day(), 0, 0, 0, 0, moment.Location())
}

func span(name, unit string, from, to time.Time, finished []proto.Run) Period {
	period := Period{Name: name, Unit: unit, All: Tally{Name: "All projects"}, Buckets: buckets(unit, from, to)}
	projects := map[string]*Tally{}
	checks := map[[2]string]*Tally{}
	for _, run := range finished {
		if run.Finished.Before(from) {
			continue
		}
		job := run.Job
		period.All.add(run)
		tallyOf(projects, job.Project, job.Project).add(run)
		tallyOf(checks, [2]string{job.Project, job.Check}, job.Check).add(run)
		at, found := slices.BinarySearchFunc(period.Buckets, run.Finished, func(bucket Bucket, moment time.Time) int { return bucket.Start.Compare(moment) })
		if !found {
			at--
		}
		bucket := &period.Buckets[at]
		bucket.Runs++
		bucket.Ran[job.Project] += ran(run)
	}
	for key, tally := range checks {
		tally.Usual = median(tally.passes)
		projects[key[0]].Checks = append(projects[key[0]].Checks, *tally)
	}
	period.Projects = []Tally{}
	for _, tally := range projects {
		slices.SortFunc(tally.Checks, busiest)
		period.Projects = append(period.Projects, *tally)
	}
	slices.SortFunc(period.Projects, busiest)
	return period
}

func tallyOf[Key comparable](tallies map[Key]*Tally, key Key, name string) *Tally {
	if tallies[key] == nil {
		tallies[key] = &Tally{Name: name}
	}
	return tallies[key]
}

func busiest(a, b Tally) int {
	return cmp.Or(cmp.Compare(b.Ran, a.Ran), strings.Compare(a.Name, b.Name))
}

// buckets covers the time between two moments without gaps.
func buckets(unit string, from, to time.Time) []Bucket {
	var all []Bucket
	for start := from; start.Before(to); {
		all = append(all, Bucket{Start: start, Ran: map[string]float64{}})
		switch unit {
		case "hour":
			start = start.Add(time.Hour)
		case "day":
			start = start.AddDate(0, 0, 1)
		case "month":
			start = start.AddDate(0, 1, 0)
		}
	}
	return all
}

// habits tells how long a run is likely to take, by the latest that passed: of the same command, and
// of the same check.
type habits struct{ commands, checks map[string][]float64 }

// remembered is how many of the latest passes count.
const remembered = 9

func habitsOf(finished []proto.Run) habits {
	habits := habits{commands: map[string][]float64{}, checks: map[string][]float64{}}
	learn := func(passes map[string][]float64, key string, took float64) {
		if len(passes[key]) < remembered {
			passes[key] = append(passes[key], took)
		}
	}
	for _, run := range slices.Backward(finished) {
		if run.Outcome == proto.Passed {
			learn(habits.commands, command(run), ran(run))
			learn(habits.checks, check(run), ran(run))
		}
	}
	return habits
}

func check(run proto.Run) string { return run.Job.Project + "\x00" + run.Job.Check }
func command(run proto.Run) string {
	return check(run) + "\x00" + strings.Join(run.Job.Argv, "\x00")
}

// usual is the median of the latest passes, and exact says that they were of the very same command. Zero
// means that nothing is known.
func (habits habits) usual(run proto.Run) (seconds float64, exact bool) {
	if passes := habits.commands[command(run)]; len(passes) > 0 {
		return median(passes), true
	}
	return median(habits.checks[check(run)]), false
}
