package logs

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strconv"
	"sync"
	"syscall"

	"github.com/yinger650/HarnessOS/internal/manageddir"
)

const (
	fileLimit = 10 << 20
	fileCount = 5
)

func fileName(index int) string { return "service." + strconv.Itoa(index) + ".log" }

// Keep concurrent readers from opening the same file twice during a rename.
// Normal append operations need no rotation lock.
var rotation sync.RWMutex

func privateFile(info os.FileInfo) bool {
	stat := info.Sys().(*syscall.Stat_t)
	return info.Mode().IsRegular() && info.Mode().Perm() == 0600 && stat.Nlink == 1 &&
		stat.Uid == uint32(os.Geteuid()) && info.Size() <= fileLimit
}

// openFile checks identity on the opened descriptor as well as the name.
// Rejecting hard links prevents access to private files outside the root.
func openFile(root *os.Root, index int, write bool) (*os.File, int64, error) {
	name := fileName(index)
	flags := os.O_RDONLY | syscall.O_NONBLOCK
	if write {
		flags = os.O_WRONLY | os.O_APPEND | syscall.O_NONBLOCK
	}
	before, err := root.Lstat(name)
	if write && os.IsNotExist(err) {
		flags |= os.O_CREATE | os.O_EXCL
	} else if err != nil {
		return nil, 0, err
	} else if !privateFile(before) {
		return nil, 0, os.ErrPermission
	}
	f, err := root.OpenFile(name, flags, 0600)
	if err != nil {
		return nil, 0, err
	}
	after, err := f.Stat()
	if err != nil || !privateFile(after) || (before != nil && !os.SameFile(before, after)) {
		f.Close()
		return nil, 0, os.ErrPermission
	}
	return f, after.Size(), nil
}

type rotatingSink struct {
	root        *os.Root
	current     *os.File
	size, limit int64
}

func openSink(dir string, limit int64) (*rotatingSink, error) {
	root, err := manageddir.Open(dir, true)
	if err != nil {
		return nil, err
	}
	f, size, err := openFile(root, 0, true)
	if err != nil {
		root.Close()
		return nil, err
	}
	return &rotatingSink{root: root, current: f, size: size, limit: limit}, nil
}

func (s *rotatingSink) rotate() error {
	rotation.Lock()
	defer rotation.Unlock()
	if err := s.current.Close(); err != nil {
		return err
	}
	s.current = nil
	for i := fileCount - 2; i >= 0; i-- {
		if err := s.root.Rename(fileName(i), fileName(i+1)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	var err error
	s.current, s.size, err = openFile(s.root, 0, true)
	return err
}

func (s *rotatingSink) Write(data []byte) (int, error) {
	if int64(len(data)) > s.limit {
		return 0, os.ErrInvalid
	}
	if s.size+int64(len(data)) > s.limit {
		if err := s.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := s.current.Write(data)
	s.size += int64(n)
	return n, err
}

func (s *rotatingSink) Close() error {
	var err error
	if s.current != nil {
		err = s.current.Close()
	}
	return errors.Join(err, s.root.Close())
}

// Tail reads up to n complete, already redacted lines in chronological order,
// including previous rotations and runs. It never reads unrelated filenames.
func Tail(dir string, n int) ([]string, error) {
	if n < 1 || n > 500 {
		return nil, os.ErrInvalid
	}
	rows := make([]string, 0, n)
	root, err := manageddir.Open(dir, false)
	if os.IsNotExist(err) {
		return rows, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rotation.RLock()
	defer rotation.RUnlock()
	for index := 0; index < fileCount && len(rows) < n; index++ {
		f, size, err := openFile(root, index, false)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// Read one extra byte for the delimiter BEFORE a maximum-size line.
		length := min(size, int64((n-len(rows))*(maxLine+1)+1))
		raw := make([]byte, length)
		_, err = f.ReadAt(raw, size-length)
		f.Close()
		if err != nil {
			return nil, err
		}
		for end := bytes.LastIndexByte(raw, '\n'); end >= 0 && len(rows) < n; {
			start := bytes.LastIndexByte(raw[:end], '\n')
			if start < 0 && length < size {
				break
			}
			rows = append(rows, string(raw[start+1:end]))
			end = start
		}
	}
	slices.Reverse(rows)
	return rows, nil
}
