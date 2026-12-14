package expr

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The cases in cases/expr are made from the lists in cases-src/expr. Each
// sets one or more pipeline variables to ${{ expression }}. The expected
// output was captured from Azure Pipelines: expected.yml holds the resulting
// values, or expected.error the error for a case with a single expression.
//
// The cases in cases/template/gen/yaml have the same form. They check how the
// defaults of parameters are read from YAML.

const casesDir = "../../cases"

var exprCases = []string{"expr", "template/gen/yaml"}

// templateCases need the template package: they have directives, or expressions
// in steps. Its test runs them.
var templateCases = []string{
	"yaml_style_double_quote_slash", "yaml_use_after_other", "yaml_use_each_key", "yaml_use_each_list",
	"yaml_use_each_value", "yaml_use_if_object", "yaml_use_in_step",
}

var (
	wholeExprRE = regexp.MustCompile(`(?s)^\$\{\{\s*(.*?)\s*\}\}$`)
	// The file and the position in it, which the expression engine
	// doesn't know.
	errorPrefixRE = regexp.MustCompile(`^\S+(?: \(Line: \d+, Col: \d+\))?: `)
)

type exprVar struct{ name, expr string }

func TestOracleExpressions(t *testing.T) {
	checked := 0
	walk := func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "azure-pipelines.yml" {
			return err
		}
		dir := filepath.Dir(path)
		if slices.Contains(templateCases, filepath.Base(dir)) {
			return nil
		}
		name, err := filepath.Rel(casesDir, dir)
		if err != nil {
			return err
		}
		t.Run(filepath.ToSlash(name), func(t *testing.T) {
			vars, ctx, err := readCase(t, path)
			wantErr, wantVals := readExpected(t, dir)
			if err != nil {
				// The server can add a line of its own trouble after such an
				// error: "Object reference not set to an instance of an object."
				want, _, _ := strings.Cut(wantErr, "\n")
				if err.Error() != want {
					t.Errorf("reading parameters: got error %q, server says %q", err, want)
				}
				checked++
				return
			}
			if wantErr != "" && len(vars) != 1 {
				t.Fatalf("a case that expects an error must have one expression, has %d", len(vars))
			}
			for _, v := range vars {
				got, err := evalToString(v.expr, ctx)
				switch {
				case wantErr != "" && err == nil:
					t.Errorf("${{ %s }} = %q, server says error: %s", v.expr, got, wantErr)
				case wantErr != "" && err.Error() != wantErr:
					t.Errorf("${{ %s }}\n got error: %s\nwant error: %s", v.expr, err, wantErr)
				case wantErr == "" && err != nil:
					t.Errorf("${{ %s }}: unexpected error: %v", v.expr, err)
				case wantErr == "" && got != wantVals[v.name]:
					t.Errorf("${{ %s }} = %q, server says %q", v.expr, got, wantVals[v.name])
				}
				checked++
			}
		})
		return nil
	}
	for _, dir := range exprCases {
		if err := filepath.WalkDir(filepath.Join(casesDir, dir), walk); err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Fatal("no expression was checked")
	}
	t.Logf("%d expressions checked", checked)
}

// evalToString evaluates src and converts the result to the string the
// server puts into a variable.
func evalToString(src string, ctx *Context) (string, error) {
	e, err := Parse(src, ParseOptions{NamedValues: []string{"parameters", "variables"}})
	if err != nil {
		return "", err
	}
	v, err := e.Evaluate(ctx)
	if err != nil {
		return "", err
	}
	if err := v.Used(); err != nil {
		return "", err
	}
	switch v.Kind() {
	case KindArray:
		return "", errors.New("A sequence was not expected")
	case KindObject:
		return "", errors.New("A mapping was not expected")
	}
	s, _ := v.AsString()
	return s, nil
}

// readCase returns the variables of a case, in order, and the values its
// expressions can use: parameters, from their defaults, and variables, which
// is empty while a variable is being read.
// The error is that of a default the server rejects.
func readCase(t *testing.T, path string) ([]exprVar, *Context, error) {
	t.Helper()
	var doc struct {
		Parameters []struct {
			Name    string    `yaml:"name"`
			Type    string    `yaml:"type"`
			Default yaml.Node `yaml:"default"`
		} `yaml:"parameters"`
		Variables yaml.Node `yaml:"variables"`
	}
	readYAML(t, path, &doc)

	params := NewParameters()
	for _, p := range doc.Parameters {
		v := Str(p.Default.Value)
		if p.Type != "string" {
			var err error
			if v, err = FromYAML(&p.Default); err != nil {
				return nil, nil, err
			}
		}
		params.Set(p.Name, v)
	}
	ctx := &Context{NamedValues: map[string]Value{
		"parameters": ObjectOf(params),
		"variables":  ObjectOf(NewVariables()),
	}}

	var vars []exprVar
	// A mapping node holds its keys and values in turn.
	for i := 0; i+1 < len(doc.Variables.Content); i += 2 {
		name, value := doc.Variables.Content[i].Value, doc.Variables.Content[i+1].Value
		m := wholeExprRE.FindStringSubmatch(value)
		if m == nil {
			t.Fatalf("variable %s is not a single ${{ }} expression: %s", name, value)
		}
		vars = append(vars, exprVar{name, m[1]})
	}
	if len(vars) == 0 {
		t.Fatal("no variables")
	}
	return vars, ctx, nil
}

// readExpected returns the error the server gave, or the value of each
// variable.
func readExpected(t *testing.T, dir string) (wantErr string, wantVals map[string]string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "expected.error"))
	if err == nil {
		// The first line is the type of the error, the rest the message.
		// Another error after it starts with the name of the file.
		_, msg, ok := strings.Cut(strings.TrimRight(string(data), "\n"), "\n")
		if !ok {
			t.Fatalf("bad expected.error: %q", data)
		}
		msg, _, _ = strings.Cut(msg, "\n/")
		return errorPrefixRE.ReplaceAllString(msg, ""), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	var doc struct {
		Variables []struct {
			Name  string    `yaml:"name"`
			Value yaml.Node `yaml:"value"` // a node keeps the text as written
		} `yaml:"variables"`
	}
	readYAML(t, filepath.Join(dir, "expected.yml"), &doc)
	wantVals = map[string]string{}
	for _, v := range doc.Variables {
		wantVals[v.Name] = v.Value.Value
	}
	return "", wantVals
}

func readYAML(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
