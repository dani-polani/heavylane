package worker

import (
	"testing"

	"github.com/dani-polani/heavylane/internal/proto"
)

func TestPlaceholdersInSettings(t *testing.T) {
	job := proto.Job{CPUs: 6}
	for text, want := range map[string]string{
		"shop-{lane}":                 "shop-2",
		"localhost:{port+90}/{lane}":  "localhost:21290/2",
		"--jobs={cpus}":               "--jobs=6",
		`{"json": "{other} ${HOME}"}`: `{"json": "{other} ${HOME}"}`,
		"port=5; echo ${port}":        "port=5; echo ${port}",
	} {
		if got := expand(text, 2, job); got != want {
			t.Errorf("%q became %q, want %q", text, got, want)
		}
	}
}

func TestTheLowestFreeLaneIsTaken(t *testing.T) {
	if lane := freeLane(map[int]bool{0: true, 2: true}); lane != 1 {
		t.Errorf("took lane %d, want 1", lane)
	}
}
