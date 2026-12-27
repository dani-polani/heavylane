package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"slices"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
	"github.com/dani-polani/heavylane/internal/queue"
)

// pieceSize is the most of a log or an archive one event carries.
const pieceSize = 64 << 10

// Serve answers clients on the socket. It returns only when the socket fails.
func (worker *Worker) Serve(listener net.Listener) error {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer connection.Close()
			client := &client{worker: worker, out: json.NewEncoder(connection), in: json.NewDecoder(connection)}
			if err := client.answer(); err != nil {
				log.Printf("client: %v", err)
			}
		}()
	}
}

type client struct {
	worker *Worker
	in     *json.Decoder
	out    *json.Encoder
}

func (client *client) answer() error {
	var request proto.Request
	if err := client.in.Decode(&request); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	if request.Version != proto.Version {
		return client.refuse(fmt.Errorf("the worker speaks version %d of the protocol and the client version %d: install the same heavylane on both", proto.Version, request.Version))
	}
	worker := client.worker
	switch request.Op {
	case proto.OpOpen:
		repository, err := worker.ensureRepository(request.Project, request.Format)
		if err != nil {
			return client.refuse(err)
		}
		return client.out.Encode(proto.Event{Repo: repository, Known: worker.known(request.Key)})
	case proto.OpSubmit:
		run, err := worker.submit(*request.Job, request.Again)
		if err != nil {
			return client.refuse(err)
		}
		return client.follow(run, request.Offset, true)
	case proto.OpList:
		runs := worker.list()
		return client.out.Encode(proto.Event{Runs: &runs})
	case proto.OpFeed:
		return client.feed()
	}

	worker.mutex.Lock()
	run := worker.runs[request.Run]
	worker.mutex.Unlock()
	if run == nil {
		return client.refuse(fmt.Errorf("no run %d: runs are kept for %s", request.Run, worker.keep))
	}
	switch request.Op {
	case proto.OpAttach:
		worker.mutex.Lock()
		worker.raise(run, request.Priority)
		worker.mutex.Unlock()
		return client.follow(run, request.Offset, true)
	case proto.OpWatch:
		return client.follow(run, request.Offset, false)
	case proto.OpCancel:
		worker.mutex.Lock()
		defer worker.mutex.Unlock()
		worker.cancel(run)
		return client.out.Encode(proto.Event{Done: true})
	case proto.OpArtifacts:
		return client.sendArtifacts(run.ID)
	}
	return client.refuse(fmt.Errorf("unknown request %q", request.Op))
}

func (client *client) refuse(reason error) error {
	return client.out.Encode(proto.Event{Error: reason.Error()})
}

// follow sends a run's state and log until it finishes or the client goes away. A run waits and
// works for those who follow it with counted set.
func (client *client) follow(run *tracked, offset int64, counted bool) error {
	worker := client.worker
	cancelled := false
	if counted {
		worker.mutex.Lock()
		run.followers++
		worker.mutex.Unlock()
		defer func() { worker.leave(run, cancelled) }()
	}
	gone := make(chan bool, 1)
	go func() {
		var request proto.Request
		gone <- client.in.Decode(&request) == nil && request.Op == proto.OpCancel
	}()

	var state proto.State
	var ahead []int
	for {
		worker.mutex.Lock()
		current, changed := run.Run, worker.changed
		var before []proto.Run
		if current.State == proto.Waiting {
			before = worker.ahead(current)
		}
		worker.mutex.Unlock()

		// The state is read before the log, so a finished run's log is sent whole.
		next, err := client.sendLog(run.ID, offset)
		if err != nil {
			return err
		}
		offset = next
		if current.State != state {
			state = current.State
			if err := client.out.Encode(proto.Event{Run: &current}); err != nil {
				return nil // The client is gone, and the run goes on without it.
			}
		}
		if state == proto.Finished {
			return nil
		}
		if ids := identities(before); !slices.Equal(ids, ahead) {
			ahead = ids
			if err := client.out.Encode(proto.Event{Ahead: before}); err != nil {
				return nil
			}
		}

		select {
		case cancelled = <-gone:
			return nil
		case <-changed:
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// leave counts a follower out. One who no longer wants the run cancels it, unless others still do.
func (worker *Worker) leave(run *tracked, cancelled bool) {
	worker.mutex.Lock()
	defer worker.mutex.Unlock()
	run.followers--
	run.left = time.Now()
	if cancelled && run.followers == 0 {
		worker.cancel(run)
	}
}

// ahead lists what a waiting run waits for: the running ones, then those served before it. The
// caller holds the mutex.
func (worker *Worker) ahead(run proto.Run) []proto.Run {
	before := worker.in(proto.Running)
	slices.SortFunc(before, func(a, b proto.Run) int { return a.ID - b.ID })
	for _, other := range queue.Order(worker.in(proto.Waiting), time.Now()) {
		if other.ID == run.ID {
			break
		}
		before = append(before, other)
	}
	return before
}

func identities(runs []proto.Run) []int {
	var ids []int
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	return ids
}

func (client *client) sendLog(run int, offset int64) (int64, error) {
	log, err := os.Open(client.worker.logPath(run))
	if errors.Is(err, os.ErrNotExist) {
		return offset, nil
	}
	if err != nil {
		return offset, err
	}
	defer log.Close()
	piece := make([]byte, pieceSize)
	for {
		count, err := log.ReadAt(piece, offset)
		if count > 0 {
			offset += int64(count)
			if err := client.out.Encode(proto.Event{Log: piece[:count], Offset: offset}); err != nil {
				return offset, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return offset, nil
		}
		if err != nil {
			return offset, err
		}
	}
}

func (client *client) sendArtifacts(run int) error {
	archive, err := os.Open(client.worker.archivePath(run))
	if err != nil {
		return client.refuse(fmt.Errorf("run %d left no artifacts", run))
	}
	defer archive.Close()
	piece := make([]byte, pieceSize)
	for {
		count, err := archive.Read(piece)
		if errors.Is(err, io.EOF) {
			return client.out.Encode(proto.Event{Done: true})
		}
		if err != nil {
			return err
		}
		if err := client.out.Encode(proto.Event{Artifacts: piece[:count]}); err != nil {
			return err
		}
	}
}

// list returns every run, the oldest first.
func (worker *Worker) list() []proto.Run {
	worker.mutex.Lock()
	defer worker.mutex.Unlock()
	runs := make([]proto.Run, 0, len(worker.runs))
	for _, run := range worker.runs {
		runs = append(runs, run.Run)
	}
	slices.SortFunc(runs, func(a, b proto.Run) int { return a.ID - b.ID })
	return runs
}
