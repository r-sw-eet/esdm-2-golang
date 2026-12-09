package emit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Project is the emitted file tree: a path relative to the app folder and its text, written in one go.
type Project struct {
	Files map[string]string
}

func (p *Project) add(path, text string) {
	if p.Files == nil {
		p.Files = map[string]string{}
	}
	p.Files[path] = text
}

// Paths are the paths of the project in order.
func (p *Project) Paths() []string {
	paths := make([]string, 0, len(p.Files))
	for path := range p.Files {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

// generatedList is the generator's own list of what it wrote, one path per line.
const generatedList = ".generated-files"

// WriteTo writes the tree and removes what the last generation wrote there and this one does not; every other file
// of the folder stays as it is.
func (p *Project) WriteTo(dir string) error {
	last, err := lastWritten(dir)
	if err != nil {
		return err
	}
	for _, path := range last {
		if _, kept := p.Files[path]; kept {
			continue
		}
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(path))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	paths := p.Paths()
	for _, path := range append(paths, generatedList) {
		text, ok := p.Files[path]
		if !ok {
			text = strings.Join(paths, "\n") + "\n"
		}
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// lastWritten are the files of the last generation; a line that leads out of the folder is none of them.
func lastWritten(dir string) ([]string, error) {
	text, err := os.ReadFile(filepath.Join(dir, generatedList))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(text), "\n") {
		if line != "" && filepath.IsLocal(line) {
			out = append(out, line)
		}
	}
	return out, nil
}
