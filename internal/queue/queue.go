// Package queue decides which waiting run starts next. It only computes: the worker holds the runs.
package queue

import (
	"slices"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

const (
	// climb is how long a run waits to count as one priority higher, so nothing waits forever
	// behind a stream of more important runs.
	climb = 10 * time.Minute
	// patience is how long smaller runs may overtake one that doesn't fit yet. After it they wait
	// too, and the cores they would have taken add up for the one in front.
	patience = 5 * time.Minute
)

// Capacity is what runs share.
type Capacity struct {
	CPUs   int
	Memory int64
}

// Holds reports whether a job fits.
func (capacity Capacity) Holds(job proto.Job) bool {
	return job.CPUs <= capacity.CPUs && job.Memory <= capacity.Memory
}

// Without returns what is left beside the running jobs.
func (capacity Capacity) Without(running []proto.Run) Capacity {
	for _, run := range running {
		capacity.CPUs -= run.Job.CPUs
		capacity.Memory -= run.Job.Memory
	}
	return capacity
}

// Order returns the waiting runs in the order they are served: by priority, which grows with the
// wait, then by arrival.
func Order(waiting []proto.Run, now time.Time) []proto.Run {
	level := func(run proto.Run) int { return int(run.Job.Priority) + int(now.Sub(run.Queued)/climb) }
	ordered := slices.Clone(waiting)
	slices.SortFunc(ordered, func(a, b proto.Run) int {
		if difference := level(b) - level(a); difference != 0 {
			return difference
		}
		return a.ID - b.ID
	})
	return ordered
}

// Next returns the run to start now, if any fits.
func Next(waiting, running []proto.Run, capacity Capacity, now time.Time) (proto.Run, bool) {
	free := capacity.Without(running)
	for _, run := range Order(waiting, now) {
		if free.Holds(run.Job) {
			return run, true
		}
		if now.Sub(run.Queued) >= patience {
			break
		}
	}
	return proto.Run{}, false
}
