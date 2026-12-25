// Package queue decides which waiting run starts next. It only computes: the worker holds the runs.
package queue

import (
	"slices"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

// climb is how long a run waits to count as one priority higher, so nothing waits forever behind a
// stream of more important runs.
const climb = 10 * time.Minute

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

// Next returns the run to start now, if any. When the one in front doesn't fit yet, a smaller one
// goes past it only if that doesn't delay it.
func Next(waiting, running []proto.Run, capacity Capacity, now time.Time) (proto.Run, bool) {
	ordered := Order(waiting, now)
	if len(ordered) == 0 {
		return proto.Run{}, false
	}
	free := capacity.Without(running)
	front := ordered[0]
	if free.Holds(front.Job) {
		return front, true
	}
	spare := beside(front, running, free)
	for _, run := range ordered[1:] {
		if free.Holds(run.Job) && spare.Holds(run.Job) {
			return run, true
		}
	}
	return proto.Run{}, false
}

// beside returns what will be left beside a run that doesn't fit yet, once enough of the running
// ones end for it to start. They are taken to end in the order of their time limits.
func beside(front proto.Run, running []proto.Run, free Capacity) Capacity {
	ending := slices.Clone(running)
	slices.SortFunc(ending, func(a, b proto.Run) int {
		return a.Started.Add(a.Job.Timeout).Compare(b.Started.Add(b.Job.Timeout))
	})
	for _, run := range ending {
		free.CPUs += run.Job.CPUs
		free.Memory += run.Job.Memory
		if free.Holds(front.Job) {
			break
		}
	}
	return Capacity{CPUs: free.CPUs - front.Job.CPUs, Memory: free.Memory - front.Job.Memory}
}
