package expr

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The cases in cases/expr are made from the lists in cases-src/expr. Each
// sets one or more pipeline variables to ${{ expression }}. The expected
// output was captured from Azure Pipelines: expected.yml holds the resulting
// values, or expected.error the error for a case with a single expression.

const exprCasesDir = "../../cases/expr"

var (
	wholeExprRE = regexp.MustCompile(`(?s)^\$\{\{\s*(.*?)\s*\}\}$`)
	// The file and the position in it, which the expression engine
	// doesn't know.
	errorPrefixRE = regexp.MustCompile(`^\S+(?: \(Line: \d+, Col: \d+\))?: `)
)

type exprVar struct{ name, expr string }

func TestOracleExpressions(t *testing.T) {
	passed, skipped := 0, 0
	err := filepath.WalkDir(exprCasesDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "azure-pipelines.yml" {
			return err
		}
		dir := filepath.Dir(path)
		name, err := filepath.Rel(exprCasesDir, dir)
		if err != nil {
			return err
		}
		t.Run(filepath.ToSlash(name), func(t *testing.T) {
			vars, ctx := readCase(t, path)
			wantErr, wantVals := readExpected(t, dir)
			if wantErr != "" && len(vars) != 1 {
				t.Fatalf("a case that expects an error must have one expression, has %d", len(vars))
			}
			for _, v := range vars {
				got, err := evalToString(v.expr, ctx)
				var ni *NotImplementedError
				switch {
				case errors.As(err, &ni):
					skipped++
					continue
				case wantErr != "" && err == nil:
					t.Errorf("${{ %s }} = %q, server says error: %s", v.expr, got, wantErr)
				case wantErr != "" && err.Error() != wantErr:
					t.Errorf("${{ %s }}\n got error: %s\nwant error: %s", v.expr, err, wantErr)
				case wantErr == "" && err != nil:
					t.Errorf("${{ %s }}: unexpected error: %v", v.expr, err)
				case wantErr == "" && got != wantVals[v.name]:
					t.Errorf("${{ %s }} = %q, server says %q", v.expr, got, wantVals[v.name])
				}
				passed++
			}
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if passed == 0 {
		t.Fatal("no expression was checked")
	}
	t.Logf("%d expressions checked, %d skipped: not implemented yet", passed, skipped)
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
func readCase(t *testing.T, path string) ([]exprVar, *Context) {
	t.Helper()
	var doc struct {
		Parameters []struct {
			Name    string    `yaml:"name"`
			Default yaml.Node `yaml:"default"`
		} `yaml:"parameters"`
		Variables yaml.Node `yaml:"variables"`
	}
	readYAML(t, path, &doc)

	params := NewParameters()
	for _, p := range doc.Parameters {
		params.Set(p.Name, testValue(t, &p.Default))
	}
	ctx := &Context{NamedValues: map[string]Value{
		"parameters": ObjectOf(params),
		"variables":  ObjectOf(NewObjectIgnoreCase()),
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
	return vars, ctx
}

// testValue converts the default of a parameter, as far as the cases need.
func testValue(t *testing.T, n *yaml.Node) Value {
	t.Helper()
	switch n.Kind {
	case yaml.SequenceNode:
		items := make([]Value, len(n.Content))
		for i, c := range n.Content {
			items[i] = testValue(t, c)
		}
		return ArrayOf(items...)
	case yaml.MappingNode:
		obj := NewObject()
		for i := 0; i+1 < len(n.Content); i += 2 {
			obj.Set(n.Content[i].Value, testValue(t, n.Content[i+1]))
		}
		return ObjectOf(obj)
	}
	switch n.Tag {
	case "!!str":
		return Str(n.Value)
	case "!!bool":
		return Bool(n.Value == "true")
	case "!!int":
		num, _ := parseNumberLiteral(n.Value)
		return Num(num)
	}
	t.Fatalf("a parameter default of type %s isn't supported here", n.Tag)
	return Value{}
}

// readExpected returns the error the server gave, or the value of each
// variable.
func readExpected(t *testing.T, dir string) (wantErr string, wantVals map[string]string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "expected.error"))
	if err == nil {
		// The first line is the type of the error, the second the message.
		lines := strings.Split(string(data), "\n")
		if len(lines) < 2 {
			t.Fatalf("bad expected.error: %q", data)
		}
		return errorPrefixRE.ReplaceAllString(lines[1], ""), nil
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
