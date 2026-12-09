package runtime

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed all:external
var externalFiles embed.FS

// External are the runtime files of the external systems (0010), by their path in the app: only an app with an
// external system carries them.
func External(module string) (map[string]string, error) {
	out := map[string]string{}
	err := fs.WalkDir(externalFiles, "external", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := externalFiles.ReadFile(path)
		if err != nil {
			return err
		}
		out[strings.TrimSuffix(strings.TrimPrefix(path, "external/"), ".txt")] = strings.ReplaceAll(string(text), Module, module)
		return nil
	})
	return out, err
}
