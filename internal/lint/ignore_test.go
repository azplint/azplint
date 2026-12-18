package lint

import (
	"fmt"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestIgnoreComments(t *testing.T) {
	src := "a: 1 # azplint-ignore: env-shadowed\r\n" +
		"b: x#azplint-ignore: env-shadowed\n" +
		"# azplint-ignore: condition-status, env-shadowed -- a reason, with a comma\n" +
		"\n" +
		"  # azplint-ignore: input-type\n" +
		"c: 2\n" +
		"d: 3 # other # azplint-ignore: unknown-input\n" +
		"e: 4 # azplint-ignore:\n" +
		"# azplint-ignore: env-shadowed\n"
	var got []string
	for _, c := range ignoreComments([]byte(src)) {
		got = append(got, fmt.Sprintf("%d:%d>%d %v", c.line, c.col, c.target, c.rules))
	}
	want := []string{
		"1:6>1 [env-shadowed]",
		"3:1>6 [condition-status env-shadowed]",
		"5:3>6 [input-type]",
		"7:14>7 [unknown-input]",
		"8:6>8 []",
		"9:1>0 [env-shadowed]",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// TestSuppressed: a finding a comment names is suppressed, not dropped; one
// Disable turns off is in neither list.
func TestSuppressed(t *testing.T) {
	src := "variables:\n- {name: lower, value: v}\nstages:\n- stage: S\n  jobs:\n  - job: J\n    steps:\n" +
		"    - task: CmdLine@2\n      inputs: {script: x}\n" +
		"    - task: CmdLine@2\n      inputs: {script: x}\n      condition: eq(1, 1) # azplint-ignore: condition-status\n" +
		"      env: {LOWER: a}\n"
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	lint := func(disable ...string) (found, suppressed []string) {
		res := Lint(&doc, Options{
			File:     "/p.yml",
			Position: func(n *yaml.Node) (string, int, int) { return "/p.yml", n.Line, n.Column },
			Sources:  map[string][]byte{"/p.yml": []byte(src)},
			Disable:  disable,
		})
		for _, f := range res.Findings {
			found = append(found, f.Rule)
		}
		for _, f := range res.Suppressed {
			suppressed = append(suppressed, f.Rule)
		}
		return found, suppressed
	}
	if found, suppressed := lint(); !slices.Equal(found, []string{"env-shadowed"}) || !slices.Equal(suppressed, []string{"condition-status"}) {
		t.Errorf("found %q, suppressed %q", found, suppressed)
	}
	if found, suppressed := lint("env-shadowed", "condition-status"); found != nil || suppressed != nil {
		t.Errorf("disabled: found %q, suppressed %q", found, suppressed)
	}
}

// TestRuleHelp: every rule, and InvalidPipeline, has a line of help, and only
// they have one.
func TestRuleHelp(t *testing.T) {
	all := append(slices.Clone(Rules), InvalidPipeline)
	for _, r := range all {
		if RuleHelp[r] == "" {
			t.Errorf("%s has no help", r)
		}
	}
	if len(RuleHelp) != len(all) {
		t.Errorf("%d rules, %d lines of help", len(all), len(RuleHelp))
	}
}
