package manageddir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRejectLinksAndTraversal(t *testing.T) {
	base := t.TempDir()
	child := filepath.Join(base, "logs")
	root, err := Open(child, true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if info, err := root.Stat("."); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("new directory %v %v", info, err)
	}
	if err := root.WriteFile("inside", []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "alias")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", ".", "/", "logs", link, link + "/", link + "/.", link + "/nested", link + "/../logs", child + "/inside"} {
		if opened, err := Open(path, true); err == nil {
			opened.Close()
			t.Errorf("opened %q", path)
		}
	}
	if _, err := os.Stat(child + "/nested"); !os.IsNotExist(err) {
		t.Fatal("created through link")
	}
	if _, err := Open(child+"/missing", false); !os.IsNotExist(err) {
		t.Fatalf("unexpected missing error %v", err)
	}
	if err := os.Chmod(child, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(child, false); err == nil {
		t.Error("public directory accepted")
	}
}
