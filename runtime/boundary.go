package runtime

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed all:boundary
var boundaryFiles embed.FS

// Boundary are the runtime files of the consistency boundaries (0007), by their path in the app: the store-neutral
// core and checked writes, and the read and the append condition of one event store.
func Boundary(store, module string) (map[string]string, error) {
	out := map[string]string{}
	for _, root := range []string{"boundary/common", "boundary/" + store} {
		err := fs.WalkDir(boundaryFiles, root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			text, err := boundaryFiles.ReadFile(path)
			if err != nil {
				return err
			}
			out[strings.TrimSuffix(strings.TrimPrefix(path, root+"/"), ".txt")] = strings.ReplaceAll(string(text), Module, module)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
