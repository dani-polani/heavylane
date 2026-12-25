package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Client says how this machine reaches the worker.
type Client struct {
	// Worker is an SSH destination: a host, user@host or an alias from ~/.ssh/config.
	Worker string `toml:"worker"`
	// Command starts heavylane on the worker. SSH starts it in the home folder.
	Command string `toml:"command"`
}

// WorkerVariable overrides the worker from the settings file. Set and empty, it means no worker.
const WorkerVariable = "HEAVYLANE_WORKER"

// LoadClient reads ~/.config/heavylane/config.toml. No file means no worker.
func LoadClient() (Client, error) {
	client := Client{Command: ".local/bin/heavylane"}
	folder, err := os.UserConfigDir()
	if err != nil {
		return Client{}, err
	}
	err = decode(filepath.Join(folder, "heavylane", "config.toml"), &client)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Client{}, err
	}
	if worker, set := os.LookupEnv(WorkerVariable); set {
		client.Worker = worker
	}
	return client, nil
}
