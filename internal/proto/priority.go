package proto

import "fmt"

// Priority orders the runs that wait. It is written as a word in settings and on the wire.
type Priority int

const (
	Low Priority = iota
	Normal
	High
)

var priorityNames = []string{"low", "normal", "high"}

func (priority Priority) String() string { return priorityNames[priority] }

func (priority Priority) MarshalText() ([]byte, error) { return []byte(priority.String()), nil }

func (priority *Priority) UnmarshalText(text []byte) error {
	for value, name := range priorityNames {
		if name == string(text) {
			*priority = Priority(value)
			return nil
		}
	}
	return fmt.Errorf("priority %q: want low, normal or high", text)
}
