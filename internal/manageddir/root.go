// Package manageddir anchors access to a private HOS directory. Callers choose
// the trusted base and service ID. Directory permissions cannot isolate code
// already running under the same UID.
package manageddir

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// Open rejects parent traversal and links, including links in ancestors. The
// returned descriptor remains anchored across renames. The caller must close it.
func Open(path string, create bool) (*os.Root, error) {
	if !filepath.IsAbs(path) || strings.Contains(path+"/", "/../") {
		return nil, os.ErrInvalid
	}
	path = filepath.Clean(path)
	if path == "/" {
		return nil, os.ErrInvalid
	}
	// Apple's temporary directories can be returned under these system aliases.
	if runtime.GOOS == "darwin" && (strings.HasPrefix(path, "/tmp/") || strings.HasPrefix(path, "/var/")) {
		path = "/private" + path
	}

	root, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(path[1:], "/") {
		child, err := openChild(root, part, create)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = child
	}
	info, err := root.Stat(".")
	if err == nil && (info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid())) {
		err = os.ErrPermission
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func openChild(parent *os.Root, name string, create bool) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if create && os.IsNotExist(err) {
		if err := parent.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		info, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrPermission
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	// Root permits in-tree relative links, so also reject replacement between
	// Lstat and OpenRoot, before creating anything under this descriptor.
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, os.ErrPermission
	}
	return root, nil
}
