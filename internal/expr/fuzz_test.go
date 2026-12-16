package expr

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// runtimeOptions are those the template package parses runtime expressions
// with: a job's condition (checkJobCondition) and a variable's $[ ]
// (parseRuntimeVariable).
var runtimeOptions = []ParseOptions{
	{NamedValues: []string{"variables", "dependencies", "stageDependencies", "pipeline"}, Functions: ConditionFunctions},
	{NamedValues: []string{"variables", "pipeline", "resources"}, Functions: VariableRuntimeFunctions},
}

// FuzzParse parses any text and, as ${{ }}, evaluates it: a mistake must be an
// error, never a panic. Kind 0 is ${{ }}; 1 and 2 are runtime expressions
// (runtimeOptions), which only the server evaluates. go test runs the seeds;
// go test -fuzz=FuzzParse ./internal/expr tries new texts until stopped.
func FuzzParse(f *testing.F) {
	for _, s := range caseExpressions(f) {
		for kind := range uint8(len(runtimeOptions) + 1) {
			f.Add(s, kind)
		}
	}
	vars := NewVariables()
	vars.Set("Build.Reason", Str("Manual"))
	ctx := &Context{NamedValues: map[string]Value{
		"parameters": fuzzParameters(f),
		"variables":  ObjectOf(vars),
	}}
	f.Fuzz(func(t *testing.T, src string, kind uint8) {
		if kind == 0 {
			_, _ = evalToString(src, ctx)
			return
		}
		_, _ = Parse(src, runtimeOptions[int(kind-1)%len(runtimeOptions)])
	})
}

// caseExpressions are the expressions of the cases, the seeds.
func caseExpressions(f *testing.F) []string {
	re := regexp.MustCompile(`(?s)\$\{\{(.*?)\}\}`)
	seen := map[string]bool{}
	var out []string
	for _, dir := range exprCases {
		err := filepath.WalkDir(filepath.Join(casesDir, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ".yml" {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range re.FindAllStringSubmatch(string(data), -1) {
				if s := strings.TrimSpace(m[1]); !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
			return nil
		})
		if err != nil {
			f.Fatal(err)
		}
	}
	if len(out) == 0 {
		f.Fatal("no expression in the cases")
	}
	return out
}

// fuzzParameters are parameters of each type for the expressions to use, in
// the container the template package gives them (NewParameters).
func fuzzParameters(f *testing.F) Value {
	var n yaml.Node
	src := "{arr: [a, 1], obj: {a: 1, B: x}, nested: {list: [x, [y, z]]}, str: abc, num: 5, bool: true, empty: {}}"
	if err := yaml.Unmarshal([]byte(src), &n); err != nil {
		f.Fatal(err)
	}
	v, err := FromYAML(n.Content[0])
	if err != nil {
		f.Fatal(err)
	}
	params := NewParameters()
	for key, value := range v.Object().All() {
		params.Set(key, value)
	}
	return ObjectOf(params)
}
