package lint

import (
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/tasks"
)

// lintString lints a pipeline written as Expand writes one, against the
// organization's tasks, or those built into azplint if list is nil.
func lintString(t *testing.T, src string, list *tasks.List) []Finding {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	return Lint(&doc, Options{
		File:     "/azure-pipelines.yml",
		Position: func(n *yaml.Node) (string, int, int) { return "/azure-pipelines.yml", n.Line, n.Column },
		Tasks:    list,
	}).Findings
}

// inJob puts steps, written as a pipeline's steps:, in a job, as the server
// writes a pipeline.
func inJob(steps string) string {
	steps = strings.TrimPrefix(strings.TrimLeft(steps, "\n"), "steps:\n")
	return "stages:\n- stage: __default\n  jobs:\n  - job: Job\n    steps:\n    " +
		strings.ReplaceAll(strings.TrimRight(steps, "\n"), "\n", "\n    ") + "\n"
}

func TestUnknownInput(t *testing.T) {
	src := `
stages:
- stage: s
  jobs:
  - job: build
    steps:
    - task: Bash@3
      inputs: {targetType: inline, SCRIPT: a, scrpt: b, workingDir: c}
    - task: bash@3
      name: second
      inputs: {zzz: 1}
    - task: PowerShell@2
      inputs: {errorActionPreference: stop, ErrorActionPreference: stop}
    - task: AzureCLI@2
      inputs: {azureSubscription: x, connectedServiceNameARM: y, scriptType: bash}
    - task: 6c731c3c-3c68-459a-a5c9-bde6e6595b5b@3
      inputs: {targetype: inline}
  - deployment: dep
    strategy:
      runOnce:
        deploy:
          steps:
          - task: CmdLine@2
            inputs: {scirpt: x}
          - task: FromExtension@1
            inputs: {anything: x}
          - task: 6d15af64-176c-496d-b583-fd2ae21d4df4@1
            inputs: {repository: self, whatever: x}
`
	builtin := "from the tasks built into azplint; if the task has changed since, lint with --org"
	var got []string
	for _, f := range lintString(t, src, nil) {
		got = append(got, f.Where+": "+f.Message)
		if f.Severity != Warning {
			t.Errorf("%s: %s, want a warning: azplint may be older than the task", f.Where, f.Severity)
		}
	}
	want := []string{
		"job 'build', step 1 (Bash@3): Bash@3 has no input 'scrpt'; did you mean 'script'? The agent never passes it to the task. (Bash@3, " + builtin + ".)",
		"job 'build', step 1 (Bash@3): Bash@3 has no input 'workingDir'. The agent never passes it to the task. (Bash@3, " + builtin + ".)",
		"job 'build', step 'second' (bash@3): bash@3 has no input 'zzz'. The agent never passes it to the task. (Bash@3, " + builtin + ".)",
		"job 'build', step 5 (6c731c3c-3c68-459a-a5c9-bde6e6595b5b@3): 6c731c3c-3c68-459a-a5c9-bde6e6595b5b@3 has no input 'targetype'; did you mean 'targetType'? The agent never passes it to the task. (Bash@3, " + builtin + ".)",
		"job 'dep', step 1 (CmdLine@2): CmdLine@2 has no input 'scirpt'; did you mean 'script'? The agent never passes it to the task. (CmdLine@2, " + builtin + ".)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestSuggest(t *testing.T) {
	names := []string{"artifactName", "artifact", "targetPath", "path"}
	for in, want := range map[string]string{"artifct": "artifact", "ARTIFACTNAM": "artifactName", "targetpth": "targetPath", "pth": "path", "x": "", "publish": ""} {
		if got := suggest(in, names); got != want {
			t.Errorf("suggest(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestOrganizationTasks: the organization's definitions are sure, so what
// they don't declare is an error.
func TestOrganizationTasks(t *testing.T) {
	list := tasks.NewList([]tasks.Version{
		{ID: "11111111-2222-3333-4444-555555555555", Name: "MyExt", Major: 1, Agent: true,
			Inputs: []tasks.Input{{Name: "path", Aliases: []string{"folder"}}, {Name: "mode"}}},
		{ID: "6c731c3c-3c68-459a-a5c9-bde6e6595b5b", Name: "Bash", Major: 3, Agent: true,
			Inputs: []tasks.Input{{Name: "targetType"}, {Name: "script"}, {Name: "newInput"}}},
	})
	src := `
steps:
- task: MyExt@1
  inputs: {FOLDER: a, mdoe: b}
- task: Bash@3
  inputs: {newInput: a, filePath: b}
`
	var got []string
	for _, f := range lintString(t, inJob(src), list) {
		got = append(got, f.Message)
		if f.Severity != Error {
			t.Errorf("%s: %s, want an error: the organization's tasks are sure", f.Where, f.Severity)
		}
	}
	want := []string{
		"MyExt@1 has no input 'mdoe'; did you mean 'mode'? The agent never passes it to the task. (MyExt@1, from the organization's tasks.)",
		"Bash@3 has no input 'filePath'. The agent never passes it to the task. (Bash@3, from the organization's tasks.)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestValues: input-type and unknown-option against the organization's
// definitions: what is certain is an error, the rest a warning.
func TestValues(t *testing.T) {
	list := tasks.NewList([]tasks.Version{
		{ID: "11111111-0000-0000-0000-000000000001", Name: "N", Major: 1, Agent: true, Handlers: []string{"Node20_1"},
			Inputs: []tasks.Input{{Name: "f", Type: "boolean"}, {Name: "n", Type: "int"}, {Name: "m", Type: "pickList", Options: []string{"Continue", "Stop", "Update image"}}}},
		{ID: "11111111-0000-0000-0000-000000000002", Name: "P", Major: 1, Agent: true, Handlers: []string{"Node20_1", "PowerShell3"},
			Inputs: []tasks.Input{{Name: "f", Type: "boolean"}}},
		{ID: "11111111-0000-0000-0000-000000000003", Name: "X", Major: 1, Agent: true, Handlers: []string{"AgentPlugin"},
			Inputs: []tasks.Input{{Name: "f", Type: "boolean"}}},
	})
	src := `
steps:
- task: N@1
  inputs: {f: TRUE, n: "42", m: stop}
- task: N@1
  inputs: {f: "1", n: lots, m: stopp}
- task: N@1
  inputs: {f: yes, n: "1.5", m: update image}
- task: N@1
  inputs: {f: "no", n: "$(count)", m: "$(mode)"}
- task: N@1
  inputs: {f: "", n: "", m: [a]}
- task: P@1
  inputs: {f: "1"}
- task: P@1
  inputs: {f: on}
- task: X@1
  inputs: {f: y}
`
	var got []string
	for _, f := range lintString(t, inJob(src), list) {
		msg := f.Message[:strings.LastIndex(f.Message, " (")]
		_, msg, _ = strings.Cut(msg, "input ")
		got = append(got, string(f.Severity)+" "+f.Rule+" "+f.Where[strings.Index(f.Where, "step"):]+": "+msg)
	}
	want := []string{
		"error input-type step 2 (N@1): 'f' is a boolean, and '1' is false: the task runs on Node, which reads only 'true' as true. Write true.",
		"error input-type step 2 (N@1): 'n' is an int, and 'lots' is not a number: the task ignores it and keeps its default, or fails.",
		"warning unknown-option step 2 (N@1): 'm' has no option 'stopp'; did you mean 'Stop'? Its options are Continue, Stop, Update image. The task may fail, or silently do something else; a few tasks take values they don't list.",
		"error input-type step 3 (N@1): 'f' is a boolean, and 'yes' is never true: the task reads it as false, or fails. Write true.",
		"warning input-type step 3 (N@1): 'n' is an int, and '1.5' is not a whole number: what the task makes of it is its own. Write a whole number.",
		"warning input-type step 4 (N@1): 'f' is a boolean, and 'no' is neither true nor false: the task libraries read it as false, and a task that parses it itself may fail. Write true or false.",
		"warning input-type step 6 (P@1): 'f' is a boolean, and '1' is true for some runners (PowerShell on Windows, agent plugins) and false for others (Node). Write true.",
		"error input-type step 7 (P@1): 'f' is a boolean, and 'on' is never true: the task reads it as false, or fails. Write true.",
		"warning input-type step 8 (X@1): 'f' is a boolean, and 'y' is never true: the task reads it as false, or fails. Write true.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Against the tasks built into azplint nothing is an error.
	found := lintString(t, inJob("steps:\n- task: CopyFiles@2\n  inputs: {flattenFolders: yes, TargetFolder: t}\n"), nil)
	if len(found) != 1 || found[0].Severity != Warning {
		t.Errorf("built-in: %+v", found)
	}
}

// TestLooseOptions: appType of AzureFunctionApp and AzureWebApp is free text
// to the task, and jdkVersionOption takes any JDK version; other inputs and
// values keep to their options.
func TestLooseOptions(t *testing.T) {
	src := "steps:\n" +
		"- task: AzureFunctionApp@1\n  inputs: {azureSubscription: s, appType: workflowapp, appName: a, deploymentMethod: other}\n" +
		"- task: AzureFunctionApp@2\n  inputs: {azureSubscription: s, appType: workflowApp, appName: a}\n" +
		"- task: AzureWebApp@1\n  inputs: {azureSubscription: s, appType: webAppWindows, appName: a}\n" +
		"- task: Maven@3\n  inputs: {jdkVersionOption: '17'}\n" +
		"- task: Maven@4\n  inputs: {jdkVersionOption: '1.12'}\n" +
		"- task: Maven@3\n  inputs: {jdkVersionOption: jdk17}\n"
	var got []string
	for _, f := range lintString(t, inJob(src), nil) {
		_, input, ok := strings.Cut(f.Message, "input '")
		if !ok {
			continue // another rule's, such as deprecated-task on Maven@3
		}
		input, _, _ = strings.Cut(input, "'")
		got = append(got, f.Rule+" "+f.Where[strings.Index(f.Where, "step"):]+" "+input)
	}
	if want := []string{"unknown-option step 1 (AzureFunctionApp@1) deploymentMethod", "unknown-option step 6 (Maven@3) jdkVersionOption"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRunner(t *testing.T) {
	for _, c := range []struct {
		handlers []string
		want     string
	}{
		{[]string{"Node10", "Node16"}, "node"},
		{[]string{"PowerShell"}, "ps"},
		{[]string{"Node20_1", "PowerShell3"}, "ps"},
		{[]string{"AgentPlugin"}, ""},
		{[]string{"Node20_1", "Process"}, ""},
		{nil, ""},
	} {
		if got := runner(c.handlers); got != c.want {
			t.Errorf("runner(%v) = %q, want %q", c.handlers, got, c.want)
		}
	}
}

// TestFreshInputs: before an input finding, a list that may be old is asked
// for again, once: the task may have the input since.
func TestFreshInputs(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	old := []tasks.Version{{ID: id, Name: "MyExt", Major: 1, Agent: true, Inputs: []tasks.Input{{Name: "path"}}}}
	fresh := []tasks.Version{{ID: id, Name: "MyExt", Major: 1, Agent: true, Inputs: []tasks.Input{{Name: "path"}, {Name: "mode"}}}}
	list := tasks.NewList(old)
	calls := 0
	list.Fresh = func() []tasks.Version { calls++; return fresh }
	src := `
steps:
- task: MyExt@1
  inputs: {mode: a, other: b}
`
	var got []string
	for _, f := range lintString(t, inJob(src), list) {
		got = append(got, f.Message)
	}
	want := []string{"MyExt@1 has no input 'other'. The agent never passes it to the task. (MyExt@1, from the organization's tasks.)"}
	if !slices.Equal(got, want) || calls != 1 {
		t.Errorf("got %q, Fresh called %d times", got, calls)
	}
}
