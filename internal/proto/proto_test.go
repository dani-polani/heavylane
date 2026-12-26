package proto

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTheKeyNamesWhatTheOutcomeDependsOn(t *testing.T) {
	job := Job{Project: "shop", Tree: "t", Dir: ".", Argv: []string{"make", "e2e"}, CPUs: 2, Memory: 1, Timeout: time.Minute}
	same := job
	same.Commit, same.Ref, same.Label, same.Priority = "c", "r", "main", High
	if same.Key() != job.Key() {
		t.Error("the commit, the branch or the priority changed the key")
	}
	for name, change := range map[string]func(*Job){
		"files": func(job *Job) { job.Tree = "u" }, "folder": func(job *Job) { job.Dir = "app" },
		"command": func(job *Job) { job.Argv = []string{"make e2e"} }, "variables": func(job *Job) { job.Env = map[string]string{"A": "1"} },
		"passed variables": func(job *Job) { job.Passed = map[string]string{"A": "1"} }, "artifacts": func(job *Job) { job.Artifacts = []string{"out"} },
		"cores": func(job *Job) { job.CPUs = 1 }, "memory": func(job *Job) { job.Memory = 2 }, "time": func(job *Job) { job.Timeout = time.Hour },
	} {
		other := job
		change(&other)
		if other.Key() == job.Key() {
			t.Errorf("other %s, the same key", name)
		}
	}
}

func TestTheKeyIsTheSameOnBothSides(t *testing.T) {
	for _, job := range []Job{{}, {Env: map[string]string{}, Passed: map[string]string{}, Artifacts: []string{}}, {Passed: map[string]string{"A": "<&>"}, Argv: []string{"a b"}}} {
		sent, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		var came Job
		if err := json.Unmarshal(sent, &came); err != nil {
			t.Fatal(err)
		}
		if came.Key() != job.Key() {
			t.Errorf("another key on the worker for %s", sent)
		}
	}
}
