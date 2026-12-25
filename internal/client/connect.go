// Package client sends checks to the worker over SSH and brings back what came of them.
package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
)

// connection is one request to the worker and its answer, through an ssh process.
type connection struct {
	ssh       *exec.Cmd
	in        io.WriteCloser
	out       *json.Encoder
	events    *json.Decoder
	complaint bytes.Buffer
	ended     sync.Once
}

// lost means the worker can't be reached, or the connection to it broke.
type lost struct{ reason string }

func (err lost) Error() string { return "no connection to the worker: " + err.reason }

func connect(settings config.Client, request proto.Request) (*connection, error) {
	connection := &connection{ssh: exec.Command("ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4", settings.Worker, settings.Command+" connect")}
	connection.ssh.Stderr = &connection.complaint
	// A Ctrl-C reaches the whole process group. The client has to outlive it to cancel the run.
	detach(connection.ssh)
	in, err := connection.ssh.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := connection.ssh.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := connection.ssh.Start(); err != nil {
		return nil, lost{err.Error()}
	}
	connection.in, connection.out, connection.events = in, json.NewEncoder(in), json.NewDecoder(out)
	request.Version = proto.Version
	// A write to a dead ssh fails too, and the first read then says why.
	_ = connection.out.Encode(request)
	return connection, nil
}

// next returns the next event. The worker's refusal and a lost connection are errors.
func (connection *connection) next() (proto.Event, error) {
	var event proto.Event
	if err := connection.events.Decode(&event); err != nil {
		connection.wait()
		reason := strings.TrimSpace(connection.complaint.String())
		if reason == "" {
			reason = err.Error()
		}
		return proto.Event{}, lost{reason}
	}
	if event.Error != "" {
		return proto.Event{}, errors.New(event.Error)
	}
	return event, nil
}

func (connection *connection) close() {
	connection.in.Close()
	_ = connection.ssh.Process.Kill()
	connection.wait()
}

// wait lets ssh finish its complaint, which matters here. Its exit code says nothing more.
func (connection *connection) wait() {
	connection.ended.Do(func() { _ = connection.ssh.Wait() })
}

// ask makes a request that one event answers.
func ask(settings config.Client, request proto.Request) (proto.Event, error) {
	connection, err := connect(settings, request)
	if err != nil {
		return proto.Event{}, err
	}
	defer connection.close()
	return connection.next()
}

// remote is the address git pushes to.
func remote(settings config.Client, repository string) string {
	return fmt.Sprintf("%s:%s", settings.Worker, repository)
}
