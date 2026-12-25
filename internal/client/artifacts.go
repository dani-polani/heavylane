package client

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path"

	"github.com/dani-polani/heavylane/internal/config"
	"github.com/dani-polani/heavylane/internal/proto"
)

// fetchArtifacts puts what a run left where the command would have left it here, in place of what
// an earlier run left there.
func fetchArtifacts(settings config.Client, run proto.Run, folder string) error {
	connection, err := connect(settings, proto.Request{Op: proto.OpArtifacts, Run: run.ID})
	if err != nil {
		return err
	}
	defer connection.close()
	reader, writer := io.Pipe()
	go func() {
		for {
			event, err := connection.next()
			if err == nil && event.Done {
				err = io.EOF
			}
			if err != nil {
				writer.CloseWithError(err)
				return
			}
			if _, err := writer.Write(event.Artifacts); err != nil {
				return
			}
		}
	}()
	defer reader.Close()

	// Names in the archive can't lead out of the folder: the root refuses them.
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, artifact := range run.Job.Artifacts {
		if err := root.RemoveAll(artifact); err != nil {
			return err
		}
	}
	return unpack(reader, root)
}

func unpack(archive io.Reader, root *os.Root) error {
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
		if err := root.MkdirAll(path.Dir(header.Name), 0o755); err != nil {
			return err
		}
		file, err := root.Create(header.Name)
		if err != nil {
			return err
		}
		if _, err := io.Copy(file, packed); err != nil {
			file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
}
