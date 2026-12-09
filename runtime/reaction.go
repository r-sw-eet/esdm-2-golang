package runtime

import (
	"embed"
	"io/fs"
	"path"
	"strings"
)

//go:embed all:reaction
var reactionFiles embed.FS

// Reaction are the runtime files of the reactions, by their path in the app: the helpers of the policies (0005) in an
// app with a policy or a process manager, and with processes the engine of the process managers (0006).
func Reaction(module string, processes bool) (map[string]string, error) {
	out := map[string]string{}
	err := fs.WalkDir(reactionFiles, "reaction", func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		inApp := strings.TrimSuffix(strings.TrimPrefix(file, "reaction/"), ".txt")
		if !processes && (strings.HasPrefix(inApp, "process/") || strings.HasPrefix(path.Base(inApp), "process_")) {
			return nil
		}
		text, err := reactionFiles.ReadFile(file)
		if err != nil {
			return err
		}
		out[inApp] = strings.ReplaceAll(string(text), Module, module)
		return nil
	})
	return out, err
}
