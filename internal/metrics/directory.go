package metrics

import (
	"io/fs"
	"math"

	"github.com/yinger650/HarnessOS/internal/manageddir"
)

// Directory sums regular files' logical bytes without traversing links.
// Call at the one-minute directory cadence. A partial sum is a lower bound.
func Directory(path string) (bytes int64, partial bool) {
	root, err := manageddir.Open(path, false)
	if err != nil {
		return 0, true
	}
	defer root.Close()
	return logicalBytes(root.FS())
}

func logicalBytes(tree fs.FS) (bytes int64, partial bool) {
	err := fs.WalkDir(tree, ".", func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			partial = true
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > math.MaxInt64-bytes {
			partial = true
			return nil
		}
		bytes += info.Size()
		return nil
	})
	return bytes, partial || err != nil
}
