package client

import (
	"errors"

	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
)

// Feed hands over every run the worker knows of, then each change as it happens. It returns when the
// connection breaks.
func Feed(settings config.Client, each func(proto.Event)) error {
	connection, err := connect(settings, proto.Request{Op: proto.OpFeed})
	if err != nil {
		return err
	}
	defer connection.close()
	for begun := false; ; begun = true {
		event, err := connection.next()
		if refusal := (refused{}); !begun && errors.As(err, &refusal) {
			return errors.New("the worker is older than this program and has to be updated: " + refusal.reason)
		}
		if err != nil {
			return err
		}
		each(event)
	}
}
