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
	for _, artifact := range artifacts {
		err := filepath.WalkDir(filepath.Join(folder, artifact), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			found = true
			return pack(packed, folder, path)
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

func pack(packed *tar.Writer, folder, path string) error {
	name, err := filepath.Rel(folder, path)
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	header := &tar.Header{Name: filepath.ToSlash(name), Mode: 0o644, Size: info.Size(), ModTime: info.ModTime()}
	if err := packed.WriteHeader(header); err != nil {
		return err
	}
	_, err = io.Copy(packed, file)
	return err
}
