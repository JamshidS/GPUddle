package job

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Zip archives a file, or the contents of a folder, into dst. An empty src
// gives an empty archive.
func Zip(src, dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	add := func(path, name string) error {
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		w, err := zw.Create(filepath.ToSlash(name))
		if err != nil {
			return err
		}
		_, err = io.Copy(w, in)
		return err
	}
	if src != "" {
		st, err := os.Stat(src)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			err = add(src, filepath.Base(src))
		} else {
			err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
				if err != nil || !d.Type().IsRegular() {
					return err
				}
				rel, err := filepath.Rel(src, p)
				if err != nil {
					return err
				}
				return add(p, rel)
			})
		}
		if err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return f.Close()
}

// Unzip extracts into dir and refuses names that would leave it.
func Unzip(src, dir string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, e := range zr.File {
		name := filepath.FromSlash(e.Name)
		if !filepath.IsLocal(name) || !e.Mode().IsRegular() {
			return fmt.Errorf("unsafe entry %q in archive", e.Name)
		}
		if err := extract(e, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func extract(e *zip.File, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	r, err := e.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}
