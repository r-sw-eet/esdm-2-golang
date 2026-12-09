// Package runtime holds the files every generated app carries unchanged: the ones of both event stores and the ones of
// one store. A Go file ends in .txt here, so the generator's own build leaves it alone.
package runtime

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed all:common all:eventsourcingdb all:postgres
var files embed.FS

// Module stands for the module path of the app in an import.
const Module = "__MODULE__"

// Files are the runtime files of an app on this event store ("eventsourcingdb" or "postgres"), by their path in the
// app, with the module path of the app in place.
func Files(store, module string) (map[string]string, error) {
	out := map[string]string{}
	for _, root := range []string{"common", store} {
		err := fs.WalkDir(files, root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			text, err := files.ReadFile(path)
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
