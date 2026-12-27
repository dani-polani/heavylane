// Package board shows the queue and its statistics on a page in the browser.
package board

import (
	"bytes"
	"encoding/json"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/dani-polani/heavylane/internal/client"
	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
	"github.com/dani-polani/heavylane/internal/queue"
)

const (
	// recent is how many finished runs the page lists.
	recent = 40
	// window is the time over which the cores in use are averaged.
	window = 5 * time.Second
	// pause is the time between two tries to reach the worker.
	pause = 5 * time.Second
)

// Board holds what the worker told and what the page shows of it.
type Board struct {
	mutex sync.Mutex
	host  proto.Host
	book  *book
	// arriving is the book of a new connection until all that was there before has come.
	arriving *book
	samples  map[int][]sample
	// ready is set once the worker has told everything, and problem says why it isn't heard any more.
	ready   bool
	problem string

	// covered is how many finished runs the statistics cover, and day the one they were made on.
	covered int
	day     time.Time
	habits  habits

	// live and stats are the two messages the page gets. changed is closed and replaced with each new one.
	live, stats []byte
	changed     chan struct{}
}

// sample is the processor time a run had used by a moment.
type sample struct {
	at  time.Time
	cpu time.Duration
}

// Live is the queue at this moment.
type Live struct {
	Ready bool `json:"ready"`
	// Problem says why the worker isn't heard. While it is set the rest is what it said last.
	Problem string     `json:"problem"`
	Host    proto.Host `json:"host"`
	// Projects is in the order they first came, which gives each its color and its animal for good.
	Projects []string `json:"projects"`
	Running  []Card   `json:"running"`
	// Waiting is in the order the runs are served.
	Waiting []Card `json:"waiting"`
	// Finished is the latest first.
	Finished []Card `json:"finished"`
}

// Card is a run with what the board worked out about it.
type Card struct {
	proto.Run
	// Usual is how many seconds such a run takes, zero when nothing is known. Exact tells that this very
	// command passed before, and not only another one of the same check.
	Usual float64 `json:"usual"`
	Exact bool    `json:"exact"`
	// Cores is how many a running one keeps busy.
	Cores float64 `json:"cores"`
}

func newBoard() *Board {
	return &Board{book: newBook(), samples: map[int][]sample{}, changed: make(chan struct{})}
}

// follow listens to the worker, and tries again when the connection breaks.
func (board *Board) follow(settings config.Client) {
	for {
		err := client.Feed(settings, board.take)
		board.mutex.Lock()
		board.problem = err.Error()
		board.mutex.Unlock()
		time.Sleep(pause)
	}
}

func (board *Board) take(event proto.Event) {
	board.mutex.Lock()
	defer board.mutex.Unlock()
	switch {
	case event.Host != nil:
		board.host, board.arriving = *event.Host, newBook()
	case event.Runs != nil:
		book := board.book
		if board.arriving != nil {
			book = board.arriving
		}
		for _, run := range *event.Runs {
			book.take(run)
		}
	case event.Done:
		board.book, board.arriving, board.ready, board.problem = board.arriving, nil, true, ""
	}
}

// refresh brings the messages for the page up to date.
func (board *Board) refresh(now time.Time) {
	board.mutex.Lock()
	defer board.mutex.Unlock()
	book := board.book
	stats := board.stats
	if day := midnight(now); stats == nil || len(book.finished) != board.covered || !day.Equal(board.day) {
		board.covered, board.day, board.habits = len(book.finished), day, habitsOf(book.finished)
		stats = encode(periods(book.finished, now))
	}

	live := Live{Ready: board.ready, Problem: board.problem, Host: board.host, Projects: book.projects(), Running: []Card{}, Waiting: []Card{}, Finished: []Card{}}
	running := book.in(proto.Running)
	board.sample(running, now)
	for _, run := range running {
		live.Running = append(live.Running, board.card(run))
	}
	for _, run := range queue.Order(book.in(proto.Waiting), now) {
		live.Waiting = append(live.Waiting, board.card(run))
	}
	for _, run := range slices.Backward(book.finished[max(0, len(book.finished)-recent):]) {
		live.Finished = append(live.Finished, board.card(run))
	}

	message := encode(live)
	if bytes.Equal(message, board.live) && bytes.Equal(stats, board.stats) {
		return
	}
	board.live, board.stats = message, stats
	close(board.changed)
	board.changed = make(chan struct{})
}

func (board *Board) card(run proto.Run) Card {
	usual, exact := board.habits.usual(run)
	return Card{Run: run, Usual: usual, Exact: exact, Cores: busy(board.samples[run.ID])}
}

// sample notes how much processor time the running ones have used by now.
func (board *Board) sample(running []proto.Run, now time.Time) {
	samples := map[int][]sample{}
	for _, run := range running {
		kept := slices.DeleteFunc(board.samples[run.ID], func(old sample) bool { return now.Sub(old.at) > window })
		samples[run.ID] = append(kept, sample{now, run.CPUTime})
	}
	board.samples = samples
}

// busy is how many cores were at work on average between the first sample and the last.
func busy(samples []sample) float64 {
	if len(samples) < 2 {
		return 0
	}
	first, last := samples[0], samples[len(samples)-1]
	cores := (last.cpu - first.cpu).Seconds() / last.at.Sub(first.at).Seconds()
	return float64(int(cores*10+0.5)) / 10
}

func encode(message any) []byte {
	content, err := json.Marshal(message)
	if err != nil {
		log.Panicf("encode for the page: %v", err) // Its types always encode.
	}
	return content
}
