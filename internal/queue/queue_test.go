package queue

import (
	"testing"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

var now = time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

func waiting(id, cpus int, priority proto.Priority, waited time.Duration) proto.Run {
	return proto.Run{ID: id, Queued: now.Add(-waited), Job: proto.Job{CPUs: cpus, Memory: 1, Priority: priority}}
}

func TestNext(t *testing.T) {
	const low, normal, high = proto.Low, proto.Normal, proto.High
	busy := []proto.Run{waiting(1, 10, low, 0)}
	twoRun := []proto.Run{waiting(1, 6, low, 0), waiting(2, 6, low, 0)}
	cases := []struct {
		name    string
		waiting []proto.Run
		running []proto.Run
		want    int
	}{
		{"nothing waits", nil, nil, 0},
		{"the first to come, first", []proto.Run{waiting(3, 2, normal, 0), waiting(2, 2, normal, time.Minute)}, nil, 2},
		{"a higher priority overtakes", []proto.Run{waiting(2, 2, low, time.Minute), waiting(3, 2, high, 0)}, nil, 3},
		{"ten minutes of waiting make up one priority", []proto.Run{waiting(2, 2, low, 11*time.Minute), waiting(3, 2, normal, 0)}, nil, 2},
		{"what doesn't fit waits", []proto.Run{waiting(2, 10, high, 0)}, busy, 0},
		{"a small run goes beside a big one", []proto.Run{waiting(2, 10, high, time.Minute), waiting(3, 6, low, 0)}, busy, 3},
		{"however long the big one has waited", []proto.Run{waiting(2, 10, high, time.Hour), waiting(3, 6, low, 0)}, busy, 3},
		{"but not when that would delay the big one", []proto.Run{waiting(3, 10, high, 0), waiting(4, 4, low, 0)}, twoRun, 0},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, _ := Next(test.waiting, test.running, Capacity{CPUs: 16, Memory: 100}, now)
			if got.ID != test.want {
				t.Errorf("started run %d, want %d", got.ID, test.want)
			}
		})
	}
}

func TestMemoryLimitsRunsToo(t *testing.T) {
	run := waiting(1, 1, proto.Normal, 0)
	run.Job.Memory = 60
	if _, found := Next([]proto.Run{run}, []proto.Run{run}, Capacity{CPUs: 16, Memory: 100}, now); found {
		t.Error("started a run with no memory left for it")
	}
}
