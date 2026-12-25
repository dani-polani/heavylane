package client

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
)

// recent is how many finished runs a list shows.
const recent = 10

// List shows what runs, what waits and what finished last.
func List(settings config.Client, asJSON bool, terminal Terminal) error {
	answer, err := ask(settings, proto.Request{Op: proto.OpList})
	if err != nil {
		return err
	}
	runs := *answer.Runs
	if asJSON {
		return json.NewEncoder(terminal.Out).Encode(runs)
	}
	finished := 0
	for _, run := range slices.Backward(runs) {
		if run.State == proto.Finished {
			finished++
		}
	}
	table := tabwriter.NewWriter(terminal.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "RUN\tSTATE\tPROJECT\tCHECK\tBRANCH\tTIME\tMEMORY\tCOMMAND")
	for _, run := range runs {
		if run.State == proto.Finished {
			finished--
			if finished >= recent {
				continue
			}
		}
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", run.ID, status(run), run.Job.Project, run.Job.Check,
			run.Job.Label, timing(run), memory(run), strings.Join(run.Job.Argv, " "))
	}
	return table.Flush()
}

// Cancel stops a run, whoever follows it.
func Cancel(settings config.Client, run int) error {
	_, err := ask(settings, proto.Request{Op: proto.OpCancel, Run: run})
	return err
}

func status(run proto.Run) string {
	if run.State == proto.Finished {
		return fmt.Sprintf("%s %s ago", run.Outcome, ago(run.Finished))
	}
	return string(run.State)
}

func timing(run proto.Run) string {
	limit := span(run.Job.Timeout)
	switch {
	case run.State == proto.Waiting:
		return span(time.Since(run.Queued)) + " in the queue"
	case run.State == proto.Running:
		return span(time.Since(run.Started)) + " of " + limit
	case run.Started.IsZero():
		return "-"
	}
	return span(run.Finished.Sub(run.Started)) + " of " + limit
}

func memory(run proto.Run) string {
	limit := config.FormatSize(run.Job.Memory)
	if run.PeakMemory == 0 {
		return limit
	}
	return config.FormatSize(run.PeakMemory) + " of " + limit
}

func describe(run proto.Run) string {
	return fmt.Sprintf("check %q: %s, %d cores, %s, at most %s", run.Job.Check, run.State,
		run.Job.CPUs, config.FormatSize(run.Job.Memory), span(run.Job.Timeout))
}

func ago(moment time.Time) string { return span(time.Since(moment)) }

// span writes a duration to the second, or to the minute from an hour up.
func span(duration time.Duration) string {
	if duration >= time.Hour {
		return strings.TrimSuffix(duration.Round(time.Minute).String(), "0s")
	}
	return duration.Round(time.Second).String()
}
