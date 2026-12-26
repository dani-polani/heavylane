package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Client says how this machine reaches the worker.
type Client struct {
	// Worker is Local, or an SSH destination: a host, user@host or an alias from ~/.ssh/config.
	Worker string `toml:"worker"`
	// Command starts heavylane on a worker reached over SSH, which starts it in the home folder.
	Command string `toml:"command"`
}

// Local is the worker that runs on this same machine and is reached without SSH.
const Local = "local"

func (client Client) Local() bool { return client.Worker == Local }

// WorkerVariable overrides the worker from the settings file. Set and empty, it means no worker.
const WorkerVariable = "HEAVYLANE_WORKER"

// HereVariable set to 1 keeps a command on this machine.
const HereVariable = "HEAVYLANE_HERE"

// LoadClient reads ~/.config/heavylane/config.toml. No file means no worker.
func LoadClient() (Client, error) {
	client := Client{Command: ".local/bin/heavylane"}
	// The same place on every system. os.UserConfigDir has another one for macOS.
	folder := os.Getenv("XDG_CONFIG_HOME")
	if folder == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Client{}, err
		}
		folder = filepath.Join(home, ".config")
	}
	err := decode(filepath.Join(folder, "heavylane", "config.toml"), &client)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Client{}, err
	}
	if worker, set := os.LookupEnv(WorkerVariable); set {
		client.Worker = worker
	}
	return client, nil
}
