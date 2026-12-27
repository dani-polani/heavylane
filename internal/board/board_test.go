package board

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

var noon = time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)

// ended makes a run that waited and ran for so many seconds and ended some time before noon.
func ended(id int, project, check string, ago time.Duration, waited, ran int, outcome proto.Outcome) proto.Run {
	finished := noon.Add(-ago)
	started := finished.Add(-time.Duration(ran) * time.Second)
	return proto.Run{ID: id, State: proto.Finished, Outcome: outcome, Job: proto.Job{Project: project, Check: check, Argv: []string{check}},
		Queued: started.Add(-time.Duration(waited) * time.Second), Started: started, Finished: finished}
}

func TestSumsUpEachPeriodByProjectAndCheck(t *testing.T) {
	const day = 24 * time.Hour
	calledOff := proto.Run{ID: 6, State: proto.Finished, Outcome: proto.Cancelled, Job: proto.Job{Project: "blog", Check: "lint"},
		Queued: noon.Add(-time.Minute), Finished: noon.Add(-30 * time.Second)}
	finished := []proto.Run{
		ended(1, "shop", "e2e", 40*day, 0, 1000, proto.Passed),
		ended(2, "shop", "e2e", 3*day, 5, 300, proto.TimedOut),
		ended(3, "shop", "types", 3*time.Hour, 10, 20, proto.Passed),
		ended(4, "shop", "types", 2*time.Hour, 0, 40, proto.Passed),
		ended(5, "blog", "types", time.Hour, 7, 200, proto.Failed),
		calledOff,
	}
	all := periods(finished, noon)
	for at, want := range []struct {
		name                 string
		runs, buckets        int
		ran, waited, longest float64
	}{
		{"Today", 4, 24, 260, 47, 30}, {"7 days", 5, 7, 560, 52, 30}, {"30 days", 5, 30, 560, 52, 30}, {"All time", 6, 41, 1560, 52, 30},
	} {
		got := all[at]
		inBuckets, ranInBuckets := 0, 0.0
		for _, bucket := range got.Buckets {
			inBuckets += bucket.Runs
			for _, ran := range bucket.Ran {
				ranInBuckets += ran
			}
		}
		if got.Name != want.name || got.All.Runs != want.runs || len(got.Buckets) != want.buckets || got.All.Ran != want.ran ||
			got.All.Waited != want.waited || got.All.LongestWait != want.longest || inBuckets != want.runs || ranInBuckets != want.ran {
			t.Errorf("%s: %+v with %d buckets holding %d runs, want %+v", got.Name, got.All, len(got.Buckets), inBuckets, want)
		}
	}
	today := all[0]
	if today.Projects[0].Name != "blog" || today.Projects[1].Name != "shop" {
		t.Fatalf("projects %+v, want the busiest first", today.Projects)
	}
	if blog := today.Projects[0]; blog.Failed != 1 || blog.Cancelled != 1 || len(blog.Checks) != 2 {
		t.Errorf("blog: %+v", blog)
	}
	if types := today.Projects[1].Checks[0]; types.Name != "types" || types.Usual != 30 {
		t.Errorf("types: %+v, want 30 seconds usually", types)
	}
	if hour := today.Buckets[9]; hour.Runs != 1 || hour.Ran["shop"] != 20 {
		t.Errorf("9:00 has %+v", hour)
	}

	old := periods([]proto.Run{ended(1, "shop", "e2e", 100*day, 0, 1, proto.Passed)}, noon)[3]
	if old.Unit != "month" || len(old.Buckets) != 4 || old.Buckets[0].Runs != 1 {
		t.Errorf("a long history comes by %s in %d buckets, want 4 months", old.Unit, len(old.Buckets))
	}
	if none := periods(nil, noon); none[3].All.Runs != 0 || len(none[3].Buckets) != 1 {
		t.Errorf("no history: %+v", none[3])
	}
}

func TestKnowsHowLongARunUsuallyTakes(t *testing.T) {
	other := ended(3, "shop", "e2e", time.Hour, 0, 90, proto.Passed)
	other.Job.Argv = []string{"e2e", "cart"}
	habits := habitsOf([]proto.Run{ended(1, "shop", "e2e", 3*time.Hour, 0, 10, proto.Passed), ended(2, "shop", "e2e", 2*time.Hour, 0, 2, proto.Failed), other})
	same := proto.Run{Job: proto.Job{Project: "shop", Check: "e2e", Argv: []string{"e2e"}}}
	if usual, exact := habits.usual(same); usual != 10 || !exact {
		t.Errorf("the same command takes %v, %v", usual, exact)
	}
	same.Job.Argv = []string{"e2e", "search"}
	if usual, exact := habits.usual(same); usual != 50 || exact {
		t.Errorf("another command of the check takes %v, %v", usual, exact)
	}
	same.Job.Project = "blog"
	if usual, _ := habits.usual(same); usual != 0 {
		t.Errorf("another project's check takes %v", usual)
	}
}

func TestFollowsWhatTheWorkerTells(t *testing.T) {
	board := newBoard()
	look := func(now time.Time) Live {
		t.Helper()
		board.refresh(now)
		var live Live
		if err := json.Unmarshal(board.live, &live); err != nil {
			t.Fatal(err)
		}
		return live
	}
	tell := func(runs ...proto.Run) { board.take(proto.Event{Runs: &runs}) }
	if live := look(noon); live.Ready || live.Running == nil {
		t.Errorf("before a word: %+v", live)
	}

	board.take(proto.Event{Host: &proto.Host{CPUs: 4, Memory: 1}})
	past := ended(1, "shop", "e2e", time.Hour, 0, 10, proto.Passed)
	running := proto.Run{ID: 3, State: proto.Running, Started: noon, Job: proto.Job{Project: "blog", Check: "types"}}
	low := proto.Run{ID: 4, State: proto.Waiting, Queued: noon, Job: proto.Job{Project: "shop", Priority: proto.Low}}
	high := proto.Run{ID: 5, State: proto.Waiting, Queued: noon, Job: proto.Job{Project: "shop", Priority: proto.High}}
	tell(running, low, high)
	tell(past, past)
	if live := look(noon); live.Ready || len(live.Running) != 0 {
		t.Errorf("shows half of the queue: %+v", live)
	}
	board.take(proto.Event{Done: true})
	live := look(noon)
	if !live.Ready || !slices.Equal(live.Projects, []string{"shop", "blog"}) || len(live.Running) != 1 || len(live.Finished) != 1 ||
		len(live.Waiting) != 2 || live.Waiting[0].ID != 5 {
		t.Errorf("shows %+v", live)
	}

	running.CPUTime = 6 * time.Second
	tell(running)
	if live := look(noon.Add(2 * time.Second)); live.Running[0].Cores != 3 {
		t.Errorf("6 seconds of work in 2 keep %v cores busy, want 3", live.Running[0].Cores)
	}
	running.State, running.Finished, running.Outcome = proto.Finished, noon.Add(3*time.Second), proto.Passed
	tell(running)
	if live := look(noon.Add(3 * time.Second)); len(live.Running) != 0 || live.Finished[0].ID != 3 {
		t.Errorf("after its end: %+v", live)
	}
}

func TestAnswersOnlyUnderItsOwnName(t *testing.T) {
	board := newBoard()
	board.refresh(noon)
	for host, want := range map[string]int{"localhost:7357": 200, "127.0.0.1:7357": 200, "evil.example:7357": 403, "localhost": 403} {
		request := httptest.NewRequest("GET", "/", nil)
		request.Host = host
		answer := httptest.NewRecorder()
		board.handler(7357).ServeHTTP(answer, request)
		if answer.Code != want {
			t.Errorf("%s: %s, want %d", host, http.StatusText(answer.Code), want)
		}
	}
}
