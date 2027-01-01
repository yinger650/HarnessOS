package main

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/yinger650/HarnessOS/contracts"
)

// publisher only replaces the page it created in this private run directory.
type publisher struct {
	root          *os.Root
	name          string
	dir, previous os.FileInfo
}

func openPublisher(path string) (*publisher, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, os.ErrInvalid
	}
	dir := filepath.Dir(path)
	// Apple's standard temporary locations are aliases of /private.
	if runtime.GOOS == "darwin" && (strings.HasPrefix(dir, "/tmp/") || strings.HasPrefix(dir, "/var/")) {
		dir = "/private" + dir
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return nil, os.ErrPermission
	}
	info, err := os.Lstat(dir)
	if err != nil || !private(info) {
		return nil, os.ErrPermission
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	p := &publisher{root: root, name: filepath.Base(path), dir: info}
	if pinned, err := root.Stat("."); err != nil || !os.SameFile(info, pinned) || !p.available() {
		root.Close()
		return nil, os.ErrPermission
	}
	return p, nil
}

func private(dir os.FileInfo) bool {
	return dir.IsDir() && dir.Mode().Perm() == 0700 && int(dir.Sys().(*syscall.Stat_t).Uid) == os.Geteuid()
}

func (p *publisher) available() bool {
	dir, err := os.Lstat(p.root.Name())
	if err != nil || !private(dir) || !os.SameFile(dir, p.dir) {
		return false
	}
	info, err := p.root.Lstat(p.name)
	if p.previous == nil {
		return os.IsNotExist(err)
	}
	return err == nil && os.SameFile(info, p.previous) && info.Mode().IsRegular() &&
		info.Mode().Perm() == 0600 && info.Sys().(*syscall.Stat_t).Nlink == 1 &&
		info.Size() == p.previous.Size() && info.ModTime().Equal(p.previous.ModTime())
}

func (p *publisher) write(frame contracts.Snapshot) error {
	if !p.available() {
		return os.ErrPermission
	}
	name := ".demo-" + rand.Text()
	f, err := p.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer p.root.Remove(name)
	err = json.NewEncoder(f).Encode(frame)
	if err == nil {
		err = f.Sync()
	}
	info, statErr := f.Stat()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if statErr != nil || !p.available() {
		return os.ErrPermission
	}
	if p.previous == nil {
		// An exclusive first publication cannot overwrite a pre-existing file.
		err = p.root.Link(name, p.name)
	} else {
		err = p.root.Rename(name, p.name)
	}
	if err == nil {
		p.previous = info
	}
	return err
}
