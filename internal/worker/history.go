package worker

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/dani-polani/heavylane/internal/proto"
)

// The history is a file with a line of JSON for every run the worker has forgotten. It only grows, by
// some hundred bytes a run.
func (worker *Worker) historyPath() string { return filepath.Join(worker.root, "history.jsonl") }

// record adds a finished run to the history. The run's folder may go only after that.
func (worker *Worker) record(run proto.Run) error {
	line, err := json.Marshal(run.Brief())
	if err != nil {
		return err
	}
	file, err := os.OpenFile(worker.historyPath(), os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	torn, err := endsInside(file)
	if err == nil {
		if torn {
			line = append([]byte{'\n'}, line...)
		}
		_, err = file.Write(append(line, '\n'))
	}
	return errors.Join(err, file.Sync(), file.Close())
}

// endsInside tells whether a file ends in the middle of a line, as a crash or a full disk leaves it.
func endsInside(file *os.File) (bool, error) {
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil || size == 0 {
		return false, err
	}
	last := make([]byte, 1)
	_, err = file.ReadAt(last, size-1)
	return last[0] != '\n', err
}

// history hands over the recorded runs, the first forgotten first.
func (worker *Worker) history(each func(proto.Run) error) error {
	file, err := os.Open(worker.historyPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	lines := bufio.NewReader(file)
	for number := 1; ; number++ {
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil // A last line without its end was never recorded.
		}
		if err != nil {
			return fmt.Errorf("read the history: %w", err)
		}
		var run proto.Run
		if err := json.Unmarshal(line, &run); err != nil {
			log.Printf("line %d of the history can't be read and is left out: %v", number, err)
			continue
		}
		if err := each(run); err != nil {
			return err
		}
	}
}
