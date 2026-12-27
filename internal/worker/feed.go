package worker

import (
	"slices"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

const (
	// batch is the most runs one event of a feed carries.
	batch = 500
	// beat is how often a feed looks at what the running ones use.
	beat = time.Second
)

// pulse is the part of a run that changes.
type pulse struct {
	state    proto.State
	priority proto.Priority
	peak     int64
	cpu      time.Duration
}

func pulseOf(run proto.Run) pulse {
	return pulse{state: run.State, priority: run.Job.Priority, peak: run.PeakMemory, cpu: run.CPUTime}
}

// feed sends every run in brief, then each one again whenever it changes, until the client goes away.
func (client *client) feed() error {
	worker := client.worker
	host := proto.Host{CPUs: worker.capacity.CPUs, Memory: worker.capacity.Memory, Keep: worker.keep}
	if err := client.out.Encode(proto.Event{Host: &host}); err != nil {
		return nil // The client is gone.
	}
	gone := make(chan struct{})
	go func() {
		var request proto.Request
		_ = client.in.Decode(&request) // Nothing more is asked here, so it ends with the connection.
		close(gone)
	}()

	sent := map[int]pulse{}
	for first := true; ; first = false {
		worker.mutex.Lock()
		changed := worker.changed
		worker.mutex.Unlock()
		// The living runs are read before the history, so one forgotten in between comes twice and not never.
		var news []proto.Run
		for _, run := range worker.list() {
			if now := pulseOf(run); sent[run.ID] != now {
				sent[run.ID] = now
				news = append(news, run.Brief())
			}
		}
		if first {
			var past []proto.Run
			err := worker.history(func(run proto.Run) error {
				past = append(past, run)
				return nil
			})
			if err != nil {
				return client.refuse(err)
			}
			news = append(past, news...)
		}
		for piece := range slices.Chunk(news, batch) {
			if err := client.out.Encode(proto.Event{Runs: &piece}); err != nil {
				return nil
			}
		}
		if first {
			if err := client.out.Encode(proto.Event{Done: true}); err != nil {
				return nil
			}
		}
		select {
		case <-gone:
			return nil
		case <-changed:
		case <-time.After(beat):
		}
	}
}
