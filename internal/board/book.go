package board

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

// book holds every run the worker told of.
type book struct {
	// alive are the runs that wait or run.
	alive map[int]proto.Run
	// finished is in the order the runs ended, and known has their numbers.
	finished []proto.Run
	known    map[int]bool
	// firsts has the first run of each project.
	firsts map[string]int
}

func newBook() *book {
	return &book{alive: map[int]proto.Run{}, known: map[int]bool{}, firsts: map[string]int{}}
}

func (book *book) take(run proto.Run) {
	project := run.Job.Project
	if first, seen := book.firsts[project]; !seen || run.ID < first {
		book.firsts[project] = run.ID
	}
	if run.State != proto.Finished {
		book.alive[run.ID] = run
		return
	}
	delete(book.alive, run.ID)
	if book.known[run.ID] {
		return // It was forgotten by the worker while the feed began, and came as a memory too.
	}
	book.known[run.ID] = true
	at, _ := slices.BinarySearchFunc(book.finished, run.Finished, func(other proto.Run, end time.Time) int { return other.Finished.Compare(end) })
	book.finished = slices.Insert(book.finished, at, run)
}

// projects lists them in the order they first came, so that each keeps its place for good.
func (book *book) projects() []string {
	names := slices.AppendSeq([]string{}, maps.Keys(book.firsts))
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(book.firsts[a], book.firsts[b]) })
	return names
}

// in lists the runs in a state, the oldest first.
func (book *book) in(state proto.State) []proto.Run {
	var runs []proto.Run
	for _, id := range slices.Sorted(maps.Keys(book.alive)) {
		if run := book.alive[id]; run.State == state {
			runs = append(runs, run)
		}
	}
	return runs
}
