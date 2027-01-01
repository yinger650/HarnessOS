package onepage

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/yinger650/HarnessOS/contracts"
)

const maxBytes = 64 << 10

var invalid = errors.New("invalid native page")

var schema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	const uri = "https://hos.dev/v1/onepage.schema.json"
	var doc any
	if err := json.Unmarshal([]byte(contracts.SnapshotSchema), &doc); err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(uri, doc); err != nil {
		return nil, err
	}
	return c.Compile(uri)
})

// json.Unmarshal silently accepts duplicate keys. Check decoded keys within
// each object, including escape-equivalent spellings, before building a map.
func unique(d *json.Decoder, depth int) bool {
	if depth > 8 {
		return false
	}
	tok, err := d.Token()
	if err != nil {
		return false
	}
	if tok != json.Delim('{') && tok != json.Delim('[') {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		if tok == json.Delim('{') {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
		}
		if !unique(d, depth+1) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

func decode(raw []byte) (*contracts.Snapshot, error) {
	if !utf8.Valid(raw) || !unique(json.NewDecoder(bytes.NewReader(raw)), 0) {
		return nil, invalid
	}
	s, err := schema()
	if err != nil {
		return nil, invalid
	}
	var document map[string]any
	if json.Unmarshal(raw, &document) != nil || s.Validate(document) != nil {
		return nil, invalid
	}
	var frame contracts.Snapshot
	if json.Unmarshal(raw, &frame) != nil {
		return nil, invalid
	}
	return &frame, nil
}

func owned(info *syscall.Stat_t) bool { return int(info.Uid) == os.Geteuid() }

func privateDir(info os.FileInfo) bool {
	return info.IsDir() && info.Mode().Perm()&0077 == 0 && owned(info.Sys().(*syscall.Stat_t))
}

func safeFile(info os.FileInfo) bool {
	stat := info.Sys().(*syscall.Stat_t)
	return info.Mode().IsRegular() && info.Mode().Perm()&0022 == 0 &&
		owned(stat) && stat.Nlink == 1 && info.Size() <= maxBytes
}

// read binds the private run directory once. A service may atomically replace
// the frame, but a rename during the read cannot mix the two files.
func (r *Reader) read() (*contracts.Snapshot, error) {
	if !filepath.IsAbs(r.path) || filepath.Clean(r.path) != r.path {
		return nil, invalid
	}
	dir, name := filepath.Dir(r.path), filepath.Base(r.path)
	parent, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !privateDir(parent) ||
		(r.parent != nil && !os.SameFile(parent, r.parent)) {
		return nil, invalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, invalid
	}
	defer root.Close()
	pinned, err := root.Stat(".")
	if err != nil || !privateDir(pinned) || !os.SameFile(pinned, parent) {
		return nil, invalid
	}
	r.parent = pinned
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !safeFile(before) {
		return nil, invalid
	}
	// O_NONBLOCK also covers a FIFO swapped in after Lstat.
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !safeFile(opened) || !os.SameFile(before, opened) {
		return nil, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(raw) > maxBytes || int64(len(raw)) != opened.Size() {
		return nil, invalid
	}
	after, err := root.Lstat(name)
	if err != nil || !safeFile(after) || !os.SameFile(opened, after) || after.Size() != opened.Size() ||
		!after.ModTime().Equal(opened.ModTime()) {
		return nil, invalid
	}
	current, err := os.Lstat(dir)
	if err != nil || !privateDir(current) || !os.SameFile(parent, current) {
		return nil, invalid
	}
	return decode(raw)
}
