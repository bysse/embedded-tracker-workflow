package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	mode := func(p string) os.FileMode {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode()
	}

	file := filepath.Join(dir, "sub", "f")
	if err := writeFileAtomic(file, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "one" || mode(file) != 0o644 {
		t.Errorf("new file: %q, mode %v", b, mode(file))
	}

	_ = os.Chmod(file, 0o600)
	if err := writeFileAtomic(file, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "two" || mode(file) != 0o600 {
		t.Errorf("existing file: %q, mode %v", b, mode(file))
	}

	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(link, []byte("three"), 0o644); err != nil {
		t.Fatal(err)
	}
	if mode(link)&os.ModeSymlink == 0 {
		t.Error("symlink replaced by a regular file")
	}
	if b, _ := os.ReadFile(file); string(b) != "three" {
		t.Errorf("symlink target: %q", b)
	}

	for _, d := range []string{dir, filepath.Dir(file)} {
		ents, _ := os.ReadDir(d)
		for _, ent := range ents {
			if strings.Contains(ent.Name(), ".tmp") {
				t.Errorf("leftover temp file %s", filepath.Join(d, ent.Name()))
			}
		}
	}
}

func TestExecutableResolvesSymlinks(t *testing.T) {
	p, err := executable()
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Errorf("executable() = %s, a symlink or missing (%v)", p, err)
	}
}
