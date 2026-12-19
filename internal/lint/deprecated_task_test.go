package lint

import (
	"slices"
	"testing"
	"time"

	"github.com/azplint/azplint/internal/tasks"
)

func TestDeprecatedTask(t *testing.T) {
	const (
		idA = "00000000-0000-0000-0000-00000000000a"
		idB = "00000000-0000-0000-0000-00000000000b"
		idC = "00000000-0000-0000-0000-00000000000c"
	)
	defer func(f func() time.Time) { now = f }(now)
	now = func() time.Time { return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC) }
	list := tasks.NewList([]tasks.Version{
		{ID: idA, Name: "Old", Major: 1, Agent: true, Deprecated: true, Retired: "2026-05-01"},
		{ID: idA, Name: "Old", Major: 2, Agent: true, Deprecated: true, Retired: "2026-11-24"},
		{ID: idA, Name: "Old", Major: 3, Agent: true, Deprecated: true},
		{ID: idA, Name: "New", Major: 4, Agent: true},
		{ID: idA, Name: "New", Major: 5, Agent: true},
		{ID: idB, Name: "Alone", Major: 1, Agent: true, Deprecated: true},
		{ID: idC, Name: "Live", Major: 1, Agent: true},
	})
	src := inJob(`
steps:
- task: Old@1
- task: old@2
- task: Old@3
  inputs:
    x: y
- task: New@5
- task: Alone@1
- task: Live@1
`)
	var got []string
	for _, f := range lintString(t, src, list) {
		if f.Rule == "deprecated-task" {
			if f.Severity != Warning {
				t.Errorf("%s: severity %s", f.Message, f.Severity)
			}
			got = append(got, f.Message)
		}
	}
	want := []string{
		"Old@1 was retired on 2026-05-01: it still runs, but may stop. Use New@5.",
		"old@2 is deprecated, and retires on 2026-11-24. Use New@5.",
		"Old@3 is deprecated. Use New@5.",
		"Alone@1 is deprecated, and has no newer version.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}
