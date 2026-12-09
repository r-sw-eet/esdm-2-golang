package model

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// LoadDirectory reads every `.yaml` and `.yml` file under dir, in the order of their paths, and gives every
// mapping document that is not empty.
func LoadDirectory(dir string) ([]*pure.Object, error) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, &DirectoryMissingError{Dir: dir}
	}
	var files []string
	err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", path, err)
		}
		name := entry.Name()
		if entry.Type().IsRegular() && (strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var documents []*pure.Object
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("failed to read %s: %w", file, err)
		}
		name, err := filepath.Rel(dir, file)
		if err != nil {
			name = file
		}
		read, err := ParseMappings(string(source), name)
		if err != nil {
			return nil, err
		}
		documents = append(documents, read...)
	}
	return documents, nil
}

// Load reads a model folder and resolves it with the default options.
func Load(dir string) (*Model, error) {
	documents, err := LoadDirectory(dir)
	if err != nil {
		return nil, err
	}
	return CreateModel(documents, Options{})
}
