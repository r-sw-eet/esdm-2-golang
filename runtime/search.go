package runtime

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed all:search
var searchFiles embed.FS

// Search are the runtime files of the query parameters (0008) and the search index (0009), by their path in the app:
// only an app with a constraint, a sort or a search index carries them.
func Search(module string) (map[string]string, error) {
	out := map[string]string{}
	err := fs.WalkDir(searchFiles, "search", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := searchFiles.ReadFile(path)
		if err != nil {
			return err
		}
		out[strings.TrimSuffix(strings.TrimPrefix(path, "search/"), ".txt")] = strings.ReplaceAll(string(text), Module, module)
		return nil
	})
	return out, err
}
