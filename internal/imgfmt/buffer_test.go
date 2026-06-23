package imgfmt

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestSplitArchivePath(t *testing.T) {
	arc, member, ok := splitArchivePath("dir/images.zip/flash.bin")
	if !ok || arc != "dir/images.zip" || member != "flash.bin" {
		t.Fatalf("split = %q %q %v", arc, member, ok)
	}
	if _, _, ok := splitArchivePath("plain/flash.bin"); ok {
		t.Fatal("plain path should not split")
	}
}

func TestZipMemberAndGzip(t *testing.T) {
	dir := t.TempDir()

	// Build a zip containing flash.bin.
	want := []byte("hello-bootloader-payload")
	zpath := filepath.Join(dir, "images.zip")
	zf, err := os.Create(zpath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, _ := zw.Create("flash.bin")
	w.Write(want)
	zw.Close()
	zf.Close()

	fs := NewFS(dir)
	got, err := fs.Get("images.zip/flash.bin")
	if err != nil {
		t.Fatalf("zip member: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("zip member mismatch: %q", got)
	}

	// gzip whole-file decompression by extension.
	gpath := filepath.Join(dir, "u-boot.bin.gz")
	gf, _ := os.Create(gpath)
	gw := gzip.NewWriter(gf)
	gw.Write(want)
	gw.Close()
	gf.Close()

	got, err = fs.Get("u-boot.bin.gz")
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("gzip mismatch: %q", got)
	}
}

func TestMemResolver(t *testing.T) {
	m := MemResolver{"a.bin": []byte{1, 2, 3}}
	got, err := m.Get("a.bin")
	if err != nil || !bytes.Equal(got, []byte{1, 2, 3}) {
		t.Fatalf("MemResolver: %v %v", got, err)
	}
	if _, err := m.Get("missing"); err == nil {
		t.Fatal("expected error for missing file")
	}
}
