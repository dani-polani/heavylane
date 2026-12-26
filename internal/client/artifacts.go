package client

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
)

// fetchArtifacts puts what a run left where the command would have left it here, in place of what
// an earlier run left there. Nothing here is touched before all of it has come.
func fetchArtifacts(settings config.Client, run proto.Run, artifacts []string, folder string) error {
	archive, err := os.CreateTemp("", "heavylane-artifacts-")
	if err != nil {
		return err
	}
	defer archive.Close()
	// The open file lives on without its name, and nothing stays behind however this ends.
	if err := os.Remove(archive.Name()); err != nil {
		return err
	}
	if err := download(settings, run.ID, archive); err != nil {
		return err
	}
	var came []string
	err = each(archive, func(name string, _ io.Reader) error {
		owner := slices.IndexFunc(artifacts, func(artifact string) bool { return within(name, artifact) })
		if owner < 0 {
			return fmt.Errorf("the worker sent %q, which is none of the project's artifacts", name)
		}
		if !slices.Contains(came, artifacts[owner]) {
			came = append(came, artifacts[owner])
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Names can't lead out of the folder, through links neither: the root refuses them.
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, artifact := range came {
		if err := root.RemoveAll(artifact); err != nil {
			return err
		}
	}
	return each(archive, func(name string, content io.Reader) error {
		if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
			return err
		}
		file, err := root.Create(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(file, content)
		return errors.Join(err, file.Close())
	})
}

func within(name, artifact string) bool {
	artifact = filepath.ToSlash(filepath.Clean(artifact))
	return filepath.IsLocal(name) && path.Clean(name) == name && (name == artifact || strings.HasPrefix(name, artifact+"/"))
}

func download(settings config.Client, run int, into io.Writer) error {
	connection, err := connect(settings, proto.Request{Op: proto.OpArtifacts, Run: run})
	if err != nil {
		return err
	}
	defer connection.close()
	for {
		event, err := connection.next()
		if err != nil || event.Done {
			return err
		}
		if _, err := into.Write(event.Artifacts); err != nil {
			return err
		}
	}
}

// each goes through the files of an archive from its start.
func each(archive io.ReadSeeker, visit func(name string, content io.Reader) error) error {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	decompressed, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	packed := tar.NewReader(decompressed)
	for {
		header, err := packed.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(header.Name, packed); err != nil {
			return err
		}
	}
}
