package template

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/azplint/azplint/internal/tasks"
)

// TestFreshTasks: a task that isn't in Tasks is looked for once more in the
// list as it is now, also in a template.
func TestFreshTasks(t *testing.T) {
	old := []tasks.Version{{ID: "1", Name: "Old", Major: 1, Agent: true}}
	fresh := append(old, tasks.Version{ID: "2", Name: "New", Major: 1, Agent: true})
	for _, tt := range []struct {
		name  string
		step  string
		list  []tasks.Version // what Fresh gives
		calls int
		want  string // a part of the error, "" for none
	}{
		{"known", "Old@1", fresh, 0, ""},
		{"new", "New@1", fresh, 1, ""},
		{"missing", "Gone@1", fresh, 1, "A task is missing"},
		{"can't ask", "New@1", nil, 1, "A task is missing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			list := tasks.NewList(old)
			list.Fresh = func() []tasks.Version { calls++; return tt.list }
			env := &Env{
				File:       "/azure-pipelines.yml",
				System:     SystemVariables("refs/heads/main", ""),
				Repository: &Repository{Files: fstest.MapFS{"t.yml": {Data: []byte("steps:\n- task: " + tt.step + "\n")}}},
				Tasks:      list,
			}
			// The second step is in a template: its env is a copy.
			data := "steps:\n- task: " + tt.step + "\n- template: t.yml\n"
			_, err := Expand([]byte(data), env)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if tt.want == "" && got != "" || !strings.Contains(got, tt.want) {
				t.Errorf("error %q, want %q", got, tt.want)
			}
			if calls != tt.calls {
				t.Errorf("Fresh called %d times, want %d", calls, tt.calls)
			}
		})
	}
}
