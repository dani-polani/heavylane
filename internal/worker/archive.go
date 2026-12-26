package worker

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// archive packs the artifacts found in a checkout and reports whether there were any.
func archive(folder string, artifacts []string, path string) (found bool, err error) {
	file, err := os.Create(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	compressed := gzip.NewWriter(file)
	packed := tar.NewWriter(compressed)
	// Through the root no link in the checkout leads out of it.
	root, err := os.OpenRoot(folder)
	if err != nil {
		return false, err
	}
	defer root.Close()
	for _, artifact := range artifacts {
		err := fs.WalkDir(root.FS(), filepath.ToSlash(filepath.Clean(artifact)), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			found = true
			return pack(packed, root, path)
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	if err := errors.Join(packed.Close(), compressed.Close(), file.Close()); err != nil {
		return false, err
	}
	if !found {
		return false, os.Remove(path)
	}
	return true, nil
}

func pack(packed *tar.Writer, root *os.Root, path string) error {
	file, err := root.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	header := &tar.Header{Name: path, Mode: 0o644, Size: info.Size(), ModTime: info.ModTime()}
	if err := packed.WriteHeader(header); err != nil {
		return err
	}
	// A file that still grows would not fit its header.
	_, err = io.CopyN(packed, file, info.Size())
	return err
}
