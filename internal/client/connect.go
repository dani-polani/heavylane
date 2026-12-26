// Package client sends checks to the worker, on this machine or over SSH, and brings back what came of
// them.
package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
)

// connection is one request to the worker and its answer, through a process that reaches it: ssh, or
// this program itself when the worker is on this machine.
type connection struct {
	link      *exec.Cmd
	in        io.WriteCloser
	out       *json.Encoder
	events    *json.Decoder
	complaint bytes.Buffer
	ended     sync.Once
}

// lost means the worker can't be reached, or the connection to it broke.
type lost struct{ reason string }

func (err lost) Error() string { return "no connection to the worker: " + err.reason }

// refused is the worker's own word that it won't do what it was asked.
type refused struct{ reason string }

func (err refused) Error() string { return err.reason }

// sshCommand asks nothing, and notices within a minute that the other side is gone.
var sshCommand = []string{"ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4"}

func link(settings config.Client) (*exec.Cmd, error) {
	if settings.Local() {
		program, err := os.Executable()
		return exec.Command(program, "connect"), err
	}
	ssh := append(slices.Clone(sshCommand), "-T", "--", settings.Worker, settings.Command+" connect")
	return exec.Command(ssh[0], ssh[1:]...), nil
}

func connect(settings config.Client, request proto.Request) (*connection, error) {
	process, err := link(settings)
	if err != nil {
		return nil, err
	}
	connection := &connection{link: process}
	connection.link.Stderr = &connection.complaint
	// An ssh that shares its connection leaves a process behind, which holds on to its error output.
	connection.link.WaitDelay = time.Second
	// A Ctrl-C reaches the whole process group. The client has to outlive it to cancel the run.
	detach(connection.link)
	in, err := connection.link.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := connection.link.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := connection.link.Start(); err != nil {
		return nil, lost{err.Error()}
	}
	connection.in, connection.out, connection.events = in, json.NewEncoder(in), json.NewDecoder(out)
	request.Version = proto.Version
	// A write to a dead link fails too, and the first read then says why.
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
		return proto.Event{}, refused{event.Error}
	}
	return event, nil
}

func (connection *connection) close() {
	connection.in.Close()
	_ = connection.link.Process.Kill()
	connection.wait()
}

// wait lets the link finish its complaint, which matters here. Its exit code says nothing more.
func (connection *connection) wait() {
	connection.ended.Do(func() { _ = connection.link.Wait() })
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
	if settings.Local() {
		return repository
	}
	return fmt.Sprintf("%s:%s", settings.Worker, repository)
}
