package metrics

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestDirectory(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "data")
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{"outside": "not ours", "data/root": "中文", "data/nested/leaf": "abcd"} {
		if err := os.WriteFile(filepath.Join(home, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, dst := range map[string]string{"outside": "../outside", "inside": "root", "cycle": ".", "broken": "absent"} {
		if err := os.Symlink(dst, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(filepath.Join(dir, "nested", "leaf"), 1<<20); err != nil {
		t.Fatal(err)
	}
	if n, partial := Directory(dir); partial || n != (1<<20)+6 {
		t.Fatalf("total=%d partial=%v", n, partial)
	}
	for _, path := range []string{home + "/none", dir + "/cycle/", dir + "/inside", dir + "/../data"} {
		if n, partial := Directory(path); !partial || n != 0 {
			t.Errorf("path=%q total=%d partial=%v", path, n, partial)
		}
	}
}

// Inject EACCES independently of whether CI runs as root.
type unreadable struct{ fs.FS }

func (f unreadable) Open(name string) (fs.File, error) {
	if name == "denied" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return f.FS.Open(name)
}

func TestDirectoryPartial(t *testing.T) {
	files := fstest.MapFS{"denied/data": {Data: []byte("secret")}, "visible": {Data: []byte("ok")}}
	f := unreadable{files}
	if _, err := f.Open("denied"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal("fixture setup")
	}
	if n, partial := logicalBytes(f); n != 2 || !partial {
		t.Fatalf("total=%d partial=%v", n, partial)
	}
}
