package yamlout

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const casesDir = "../../cases"

// computedRE matches the cases whose output TestComputed checks. A reader
// doesn't give some of it back as it was: a tab or a NEL at the start of a
// line, the style that was asked for.
var computedRE = regexp.MustCompile(`/out_(str|fmt|key|zero)`)

// The server's output, read and written again, gives the same bytes.
func TestRoundTrip(t *testing.T) {
	checked := 0
	err := filepath.WalkDir(casesDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "expected.yml" || computedRE.MatchString(filepath.ToSlash(path)) {
			return err
		}
		checked++
		t.Run(caseName(path), func(t *testing.T) {
			want, doc := readDoc(t, path)
			if got := Marshal(doc); got != want {
				t.Error(firstDiff(got, want))
			}
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no expected.yml found")
	}
	t.Logf("%d files checked", checked)
}

// The out_str, out_fmt, out_key and out_zero cases put texts of every kind
// into the values of variables and the keys of env. The test takes the texts
// from azure-pipelines.yml and compares what it writes with the server's
// output.
func TestComputed(t *testing.T) {
	paths, err := filepath.Glob(casesDir + "/template/gen/output/*/azure-pipelines.yml")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, path := range paths {
		if !computedRE.MatchString(filepath.ToSlash(path)) {
			continue
		}
		checked++
		t.Run(caseName(path), func(t *testing.T) {
			_, doc := readDoc(t, path)
			data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "expected.yml"))
			if err != nil {
				t.Fatal(err)
			}
			output := string(data)

			vars := child(doc.Content[0], "variables")
			if vars != nil {
				list := &yaml.Node{Kind: yaml.SequenceNode}
				for i := 0; i+1 < len(vars.Content); i += 2 {
					list.Content = append(list.Content, mapping(scalar("name"), vars.Content[i], scalar("value"), computed(t, vars.Content[i+1], vars)))
				}
				check(t, output, "", mapping(scalar("variables"), list))
			}
			step := child(doc.Content[0], "steps").Content[0]
			if env := child(step, "env"); env != nil {
				out := mapping()
				for i := 0; i+1 < len(env.Content); i += 2 {
					out.Content = append(out.Content, computed(t, env.Content[i], vars), env.Content[i+1])
				}
				check(t, output, "      ", mapping(scalar("env"), out))
			}
		})
	}
	if checked == 0 {
		t.Fatal("no case found")
	}
}

// check reports an error if the section n, indented by indent, isn't in the
// output.
func check(t *testing.T, output, indent string, n *yaml.Node) {
	t.Helper()
	section := regexp.MustCompile(`(?m)^(.)`).ReplaceAllString(Marshal(n), indent+"$1")
	header, _, _ := strings.Cut(section, "\n")
	start := strings.Index(output, "\n"+header+"\n")
	if start < 0 {
		t.Fatalf("no %q in the output", header)
	}
	if rest := output[start+1:]; !strings.HasPrefix(rest, section) {
		lines := strings.SplitAfter(rest, "\n")
		t.Error(firstDiff(section, strings.Join(lines[:min(len(lines), strings.Count(section, "\n"))], "")))
	}
}

var (
	literalRE  = regexp.MustCompile(`(?s)^\$\{\{ '((?:[^']|'')*)' \}\}$`)
	variableRE = regexp.MustCompile(`^\$\{\{ variables\.(\w+) \}\}$`)
	formatRE   = regexp.MustCompile(`(?s)^\$\{\{ format\('\{0\}', '((?:[^']|'')*)'\) \}\}$`)
)

// computed returns the scalar the server writes for source, the text of a
// variable or a key. A string literal in ${{ }} asks for no style, and neither
// does the result of format() or a variable, but if it starts with 0 it is
// single-quoted.
func computed(t *testing.T, source, vars *yaml.Node) *yaml.Node {
	t.Helper()
	if m := literalRE.FindStringSubmatch(source.Value); m != nil {
		return scalar(strings.ReplaceAll(m[1], "''", "'"))
	}
	var n *yaml.Node
	if m := formatRE.FindStringSubmatch(source.Value); m != nil {
		n = scalar(strings.ReplaceAll(m[1], "''", "'"))
	} else if m := variableRE.FindStringSubmatch(source.Value); m != nil {
		n = scalar(child(vars, m[1]).Value)
	} else if strings.Contains(source.Value, "${{") {
		t.Fatalf("can't evaluate %q", source.Value)
	} else {
		return source
	}
	if strings.HasPrefix(n.Value, "0") {
		n.Style = yaml.SingleQuotedStyle
	}
	return n
}

// Text with a line break, written plain in a file. The output can't show the
// difference: a computed text comes out folded.
func TestPlainSource(t *testing.T) {
	n := scalar("a b\nc")
	if got, want := Marshal(mapping(scalar("x"), n)), "x: >-\n  a b\n\n  c\n"; got != want {
		t.Errorf("no style: got %q, want %q", got, want)
	}
	n.Style = PlainSource
	if got, want := Marshal(mapping(scalar("x"), n)), "x: 'a b\n\n  c'\n"; got != want {
		t.Errorf("PlainSource: got %q, want %q", got, want)
	}
}

func scalar(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: s} }

func mapping(content ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Content: content}
}

func child(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func caseName(path string) string {
	name, err := filepath.Rel(casesDir, filepath.Dir(path))
	if err != nil {
		return path
	}
	return filepath.ToSlash(name)
}

func readDoc(t *testing.T, path string) (string, *yaml.Node) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return string(data), &doc
}

// firstDiff shows the first line where got and want differ.
func firstDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) && i < len(w); i++ {
		if g[i] != w[i] {
			return fmt.Sprintf("line %d:\n got %q\nwant %q", i+1, g[i], w[i])
		}
	}
	return fmt.Sprintf("got %d lines, want %d", len(g), len(w))
}
