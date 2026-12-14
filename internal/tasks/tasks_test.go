package tasks

import (
	"bytes"
	"slices"
	"testing"
)

func TestVersions(t *testing.T) {
	const id = "6c731c3c-3c68-459a-a5c9-bde6e6595b5b"
	list := NewList([]Version{{ID: id, Name: "Bash", Major: 3}, {ID: id, Name: "ShellScript", Major: 2}})
	majors := func(task string) []int {
		var out []int
		for _, v := range list.Versions(task) {
			out = append(out, v.Major)
		}
		return out
	}
	for _, name := range []string{
		"Bash", "bash", "ShellScript", id, "6C731C3C-3C68-459A-A5C9-BDE6E6595B5B",
		"6c731c3c3c68459aa5c9bde6e6595b5b", "{" + id + "}", "(" + id + ")",
	} {
		if got := majors(name); !slices.Equal(got, []int{3, 2}) {
			t.Errorf("Versions(%q) = %v, want 3 and 2", name, got)
		}
	}
	for _, name := range []string{"", "Bas", "{" + id, "urn:uuid:" + id, "6c731c3c-3c68-459a-a5c9bde6e6595b5b"} {
		if got := majors(name); got != nil {
			t.Errorf("Versions(%q) = %v, want none", name, got)
		}
	}
}

func TestBuiltin(t *testing.T) {
	versions, err := Read(builtinJSON)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Write(versions)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, builtinJSON) {
		t.Error("tasks.json changes when it is read and written again")
	}

	find := func(task string, major int) Version {
		for _, v := range Builtin().Versions(task) {
			if v.Major == major {
				return v
			}
		}
		t.Fatalf("no %s@%d", task, major)
		return Version{}
	}
	// The tasks that steps of other kinds become.
	for task, major := range map[string]int{
		"CmdLine": 2, "Bash": 3, "PowerShell": 2, "ReviewApp": 0, "PublishPipelineArtifact": 1,
		CheckoutID: 1, DownloadID: 1,
	} {
		if !find(task, major).Agent {
			t.Errorf("%s@%d doesn't run on agents", task, major)
		}
	}
	if delay := find("Delay", 1); delay.Agent || !delay.Server {
		t.Error("Delay@1 must run on the server only")
	}
	bash := find("Bash", 3)
	i := slices.IndexFunc(bash.Inputs, func(in Input) bool { return in.Name == "targetType" })
	if i < 0 || !slices.Equal(bash.Inputs[i].Options, []string{"filePath", "inline"}) {
		t.Errorf("the inputs of Bash@3: %+v", bash.Inputs)
	}
}
