package yamlout

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// FuzzMarshal writes any YAML and reads it back: the structure and the text of
// every scalar must stay. Types may not: like the server, Marshal writes a
// string "true" plain, and a reader takes it for a boolean. go test runs the
// seeds; go test -fuzz=FuzzMarshal ./internal/yamlout tries new texts until
// stopped.
func FuzzMarshal(f *testing.F) {
	for _, data := range caseOutputs(f) {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var doc yaml.Node
		if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 || !marshalable(doc.Content[0]) {
			return
		}
		out := Marshal(&doc)
		if strings.HasPrefix(out, "\ufeff") {
			// Written plain, as the server does (out_str_unicode, v10), but
			// first in a file a reader takes it for a byte order mark. A
			// pipeline's output starts with a key of its root.
			return
		}
		var back yaml.Node
		if err := yaml.Unmarshal([]byte(out), &back); err != nil {
			t.Fatalf("the output doesn't read back: %v\n%s", err, out)
		}
		if diff := compare(doc.Content[0], back.Content[0], "/"); diff != "" {
			t.Fatalf("%s\nin:\n%s\nout:\n%s", diff, data, out)
		}
	})
}

// marshalable reports whether n is what Marshal takes, no aliases and only
// scalars as keys, and reads back as it was. A tab or a NEL that starts a line
// doesn't, here as from the server (out_str_lines, v13).
func marshalable(n *yaml.Node) bool {
	switch n.Kind {
	case yaml.AliasNode:
		return false
	case yaml.ScalarNode:
		for line := range strings.Lines(n.Value) {
			if strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "\u0085") {
				return false
			}
		}
	case yaml.MappingNode:
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Kind != yaml.ScalarNode {
				return false
			}
		}
	}
	for _, c := range n.Content {
		if !marshalable(c) {
			return false
		}
	}
	return true
}

// compare returns where a and b first differ in kind, size or text.
func compare(a, b *yaml.Node, path string) string {
	switch {
	case a.Kind != b.Kind:
		return fmt.Sprintf("%s: kind %v, read back as %v", path, a.Kind, b.Kind)
	case a.Kind == yaml.ScalarNode && a.Value != b.Value && !asServer(a.Value, b.Value):
		return fmt.Sprintf("%s: %q, read back as %q", path, a.Value, b.Value)
	case len(a.Content) != len(b.Content):
		return fmt.Sprintf("%s: %d items, read back as %d", path, len(a.Content), len(b.Content))
	}
	for i := range a.Content {
		if diff := compare(a.Content[i], b.Content[i], fmt.Sprintf("%s%d/", path, i)); diff != "" {
			return diff
		}
	}
	return ""
}

// asServer reports whether a text that reads back changed is one the server
// writes so too, as its cases show.
func asServer(text, back string) bool {
	// A line break alone is ">2" and an empty line, which reads as nothing
	// (out_str_lines, v01).
	return text == "\n" && back == ""
}

// caseOutputs are a sample of the server's outputs, the seeds: every 20th.
func caseOutputs(f *testing.F) [][]byte {
	var out [][]byte
	i := 0
	err := filepath.WalkDir(casesDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "expected.yml" {
			return err
		}
		i++
		if i%20 != 1 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out = append(out, data)
		return nil
	})
	if err != nil {
		f.Fatal(err)
	}
	if len(out) == 0 {
		f.Fatal("no expected.yml in the cases")
	}
	return out
}
