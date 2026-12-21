package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The files of a case that aren't the pipeline's.
const (
	rootFile     = "azure-pipelines.yml"
	caseMeta     = "case.json"
	expectedYAML = "expected.yml"
	expectedErr  = "expected.error"
)

// Case is a folder of cases/ with azure-pipelines.yml.
type Case struct {
	Name  string            // its path from cases/, with slashes
	Dir   string            // its folder
	Files map[string]string // the pipeline's files, real, by the server's names: /azure-pipelines.yml
	// Parameters are those the run is started with (case.json).
	Parameters map[string]string
}

// single reports whether the case has no file but azure-pipelines.yml: it is
// sent as it is, with no branch.
func (c Case) single() bool { return len(c.Files) == 1 }

// Discover returns the cases under root whose names start with one of
// prefixes, or all, their files unmasked by m. A case that can't be read is
// in failed, with why, and not in cases.
func Discover(root string, prefixes []string, m *Masker) (cases []Case, failed map[string]error, err error) {
	failed = map[string]error{}
	err = filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if _, err := os.Stat(filepath.Join(dir, rootFile)); err != nil {
			return nil // not a case
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if len(prefixes) == 0 || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
			c := Case{Name: name, Dir: dir, Files: map[string]string{}}
			if err := c.read(m); err != nil {
				failed[name] = err
			} else {
				cases = append(cases, c)
			}
		}
		return filepath.SkipDir // its folders are its files
	})
	return cases, failed, err
}

// read reads the case's files and parameters. One that masking doesn't give
// back as it is can't be asked about.
func (c *Case) read(m *Masker) error {
	unmask := func(what, text string) (string, error) {
		real := m.Unmask(text)
		if m.Mask(real) != text {
			return "", fmt.Errorf("%s: its masked names can't be told back into the real ones", what)
		}
		return real, nil
	}
	data, err := os.ReadFile(filepath.Join(c.Dir, caseMeta))
	switch {
	case err == nil:
		var meta struct {
			TemplateParameters map[string]string `json:"templateParameters"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			return fmt.Errorf("%s: %w", caseMeta, err)
		}
		for name, value := range meta.TemplateParameters {
			if meta.TemplateParameters[name], err = unmask(caseMeta, value); err != nil {
				return err
			}
		}
		c.Parameters = meta.TemplateParameters
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	root, err := os.OpenRoot(c.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if path == d.Name() && slices.Contains([]string{caseMeta, expectedYAML, expectedErr}, path) {
			return nil
		}
		data, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		real, err := unmask(path, strings.ReplaceAll(string(data), "\r\n", "\n"))
		c.Files["/"+path] = real
		return err
	})
}
