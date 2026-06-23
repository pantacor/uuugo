// Package imgfmt loads image files referenced by scripts, transparently
// handling the "archive.zip/inner" path-within-archive syntax and whole-file
// decompression (.gz/.bz2). It is the native, focused replacement for libuuu's
// buffer.cpp/zip.cpp/tar.cpp for the core boot/flash flows. zstd is not pulled
// in to keep the build dependency-free; add it if a flow needs it.
package imgfmt

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Resolver loads named files into memory.
type Resolver interface {
	Get(name string) ([]byte, error)
}

// FS resolves files relative to a base directory, with archive + decompression.
type FS struct {
	BaseDir string
}

// NewFS returns a filesystem resolver rooted at dir ("" => current directory).
func NewFS(dir string) *FS { return &FS{BaseDir: dir} }

// archiveExts are recognized container extensions for the "name.ext/inner" form.
var archiveExts = []string{".zip", ".tar"}

// Get loads name, resolving archive-member paths and decompressing by extension.
func (f *FS) Get(name string) ([]byte, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.Trim(name, "\"")

	// Detect "<archive>.<ext>/<member>" (case-insensitive, rightmost match).
	if arc, member, ok := splitArchivePath(name); ok {
		data, err := f.readArchiveMember(arc, member)
		if err != nil {
			return nil, err
		}
		return decompressByName(member, data)
	}

	data, err := os.ReadFile(f.resolve(name))
	if err != nil {
		return nil, err
	}
	return decompressByName(name, data)
}

func (f *FS) resolve(name string) string {
	if filepath.IsAbs(name) || f.BaseDir == "" {
		return name
	}
	return filepath.Join(f.BaseDir, name)
}

// splitArchivePath finds the rightmost "<...ext>/" boundary and splits.
func splitArchivePath(name string) (archive, member string, ok bool) {
	lower := strings.ToLower(name)
	best := -1
	var bestExt string
	for _, ext := range archiveExts {
		needle := ext + "/"
		if i := strings.LastIndex(lower, needle); i > best {
			best = i
			bestExt = ext
		}
	}
	if best < 0 {
		return "", "", false
	}
	cut := best + len(bestExt)
	return name[:cut], name[cut+1:], true
}

func (f *FS) readArchiveMember(archive, member string) ([]byte, error) {
	path := f.resolve(archive)
	lower := strings.ToLower(archive)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return readZipMember(path, member)
	case strings.HasSuffix(lower, ".tar"):
		return readTarMember(path, member)
	}
	return nil, fmt.Errorf("imgfmt: unsupported archive %q", archive)
}

func readZipMember(path, member string) ([]byte, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	member = strings.TrimPrefix(member, "/")
	for _, zf := range r.File {
		if zf.Name == member || strings.EqualFold(zf.Name, member) {
			rc, err := zf.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(rc)
		}
	}
	return nil, fmt.Errorf("imgfmt: %q not found in %q", member, path)
}

func readTarMember(path, member string) ([]byte, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	tr := tar.NewReader(fh)
	member = strings.TrimPrefix(member, "/")
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Name == member || strings.EqualFold(hdr.Name, member) {
			return io.ReadAll(tr)
		}
	}
	return nil, fmt.Errorf("imgfmt: %q not found in %q", member, path)
}

// decompressByName decompresses data based on the file extension.
func decompressByName(name string, data []byte) ([]byte, error) {
	switch {
	case strings.HasSuffix(strings.ToLower(name), ".gz"):
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		return io.ReadAll(zr)
	case strings.HasSuffix(strings.ToLower(name), ".bz2"):
		return io.ReadAll(bzip2.NewReader(bytes.NewReader(data)))
	case strings.HasSuffix(strings.ToLower(name), ".zst"):
		return nil, fmt.Errorf("imgfmt: zstd (.zst) not supported in this build")
	}
	return data, nil
}

// MemResolver is an in-memory resolver for tests.
type MemResolver map[string][]byte

// Get returns the bytes registered for name.
func (m MemResolver) Get(name string) ([]byte, error) {
	name = strings.Trim(strings.ReplaceAll(name, "\\", "/"), "\"")
	if b, ok := m[name]; ok {
		return b, nil
	}
	return nil, fmt.Errorf("imgfmt: %q not found", name)
}
