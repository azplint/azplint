package expr

import (
	"fmt"
	"testing"
)

func TestPaths(t *testing.T) {
	opts := ParseOptions{NamedValues: []string{"dependencies", "stageDependencies", "variables"}, Functions: ConditionFunctions}
	for src, want := range map[string]string{
		`eq(dependencies.A.outputs['s.v'], 'x')`:                     `[{dependencies [A outputs s.v]}]`,
		`and(succeeded(), in(dependencies.b.result, 'Succeeded'))`:   `[{dependencies [b result]}]`,
		`stageDependencies.S1.A.outputs['s.v']`:                      `[{stageDependencies [S1 A outputs s.v]}]`,
		`dependencies[variables.j].outputs['s.v']`:                   `[{dependencies []} {variables [j]}]`,
		`dependencies.*.result`:                                      `[{dependencies []}]`,
		`format('{0}', dependencies['A'].outputs['s.v'], variables)`: `[{dependencies [A outputs s.v]} {variables []}]`,
		`split(dependencies.A.outputs['s.v'], ',')[0]`:               `[{dependencies [A outputs s.v]}]`,
	} {
		e, err := Parse(src, opts)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if got := fmt.Sprint(e.Paths()); got != want {
			t.Errorf("%s: %s, want %s", src, got, want)
		}
	}
}

func TestAccessedCalls(t *testing.T) {
	opts := ParseOptions{NamedValues: []string{"dependencies", "variables"}, Functions: ConditionFunctions}
	for src, want := range map[string]string{
		`succeeded().x`:                          `[succeeded]`,
		`always()[0]`:                            `[always]`,
		`and(succeeded(), failed()['a'].b)`:      `[failed]`,
		`not(eq(succeededOrFailed().x, ''))`:     `[succeededOrFailed]`,
		`split(variables.a, ',')[0]`:             `[split]`,
		`dependencies[canceled().x].result`:      `[canceled]`,
		`and(succeeded(), eq(variables.a, 'b'))`: `[]`,
	} {
		e, err := Parse(src, opts)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if got := fmt.Sprint(e.AccessedCalls()); got != want {
			t.Errorf("%s: %s, want %s", src, got, want)
		}
	}
}
