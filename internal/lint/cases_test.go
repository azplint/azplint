package lint

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestCases lints every pipeline the server expanded. The probes pass
// inputs the task doesn't declare, or values a boolean, an int or a list of
// options doesn't take, only where that is what they probe (task_in_*), or
// as a placeholder (x, or the input's first letter) where they probe
// something else; the inputs the server writes for the shortcuts (script,
// bash, pwsh, ...) are all declared ones. One output probe has a step
// condition eq(1, 1), which drops the default succeeded().
func TestCases(t *testing.T) {
	want := []string{
		"template/gen/output/out_source_steps: a",
		"template/gen/output/out_source_steps: b",
		"template/gen/output/out_source_steps: c",
		"template/gen/output/out_source_steps: Condition 'eq(1, 1)' calls no status function, so it replaces the default succeeded()",
		"template/gen/steps-root/root_task_inputs_middle: a",
		// unknown-dependency: probes that read what the job or stage can't,
		// to see that it is empty.
		"template/gen/jobs/jobs_rtv_matrix_deps: dependencies.x",
		"template/gen/jobs/jobs_rtv_parallel_deps: dependencies.x",
		"template/gen/pipeline/pipe_cond_job_10: dependencies.a",
		"template/gen/pipeline/pipe_cond_job_11: stageDependencies.s",
		"template/gen/pipeline/pipe_cond_job_12: dependencies.a",
		"template/gen/pipeline/pipe_cond_job_47: dependencies.a",
		"template/gen/pipeline/pipe_cond_stage_10: dependencies.a",
		"template/gen/pipeline/pipe_cond_stage_11: stageDependencies.s",
		"template/gen/pipeline/pipe_cond_stage_12: dependencies.a",
		"template/gen/pipeline/pipe_cond_stage_47: dependencies.a",
		"template/gen/steps-root/root_task_inputs_middle: b",
		"template/gen/steps-root/root_task_prop_00: a",
		"template/gen/steps-root/root_task_prop_01: a",
		"template/gen/pipeline/pipe_cond3_job_00: An access after succeeded() is always null",
		"template/gen/pipeline/pipe_cond3_job_01: An access after always() is always null",
		"template/gen/pipeline/pipe_cond3_job_02: An access after succeeded() is always null",
		"template/gen/pipeline/pipe_cond3_job_03: An access after always() is always null",
		"template/gen/pipeline/pipe_cond3_job_04: An access after failed() is always null",
		"template/gen/pipeline/pipe_cond3_stage_00: An access after succeeded() is always null",
		"template/gen/pipeline/pipe_cond3_stage_01: An access after always() is always null",
		"template/gen/pipeline/pipe_cond3_stage_02: An access after succeeded() is always null",
		"template/gen/pipeline/pipe_cond3_stage_03: An access after always() is always null",
		"template/gen/pipeline/pipe_cond3_stage_04: An access after failed() is always null",
		"template/gen/pipeline/pipe_cond3_step_00: An access after succeeded() is always null",
		"template/gen/pipeline/pipe_cond3_step_01: An access after always() is always null",
		"template/gen/pipeline/pipe_cond3_step_02: An access after succeeded() is always null",
		"template/gen/pipeline/pipe_cond3_step_03: An access after always() is always null",
		"template/gen/pipeline/pipe_cond3_step_04: An access after failed() is always null",
		"template/gen/tasks/task_in_by_id: scrpt",
		"template/gen/tasks/task_major_1: CmdLine@1 was retired on 2026-05-01",
		"template/gen/tasks/task_pwsh_major_1: PowerShell@1 was retired on 2026-05-01",
		"template/gen/tasks/task_renamed_dotnet_new_v1: UseDotNet@1 was retired on 2026-11-24",
		"template/gen/tasks/task_renamed_dotnet_old: DotNetCoreInstaller@1 was retired on 2026-11-24",
		"template/gen/tasks/task_renamed_three_mid: NuGetRestore@1 is deprecated. Use NuGetCommand@2.",
		"template/gen/tasks/task_in_unknown_ps: scrpt",
		"template/gen/tasks/task_unknown_input: nope",
		"template/gen/steps-root/root_bash_prop_02: warning failOnStderr=x",
		"template/gen/steps-root/root_inputs_bash_reverse: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_bash_shuffled: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_bash_with_common: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_powershell_reverse: warning errorActionPreference=e",
		"template/gen/steps-root/root_inputs_powershell_reverse: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_powershell_reverse: warning ignoreLASTEXITCODE=i",
		"template/gen/steps-root/root_inputs_powershell_shuffled: warning errorActionPreference=e",
		"template/gen/steps-root/root_inputs_powershell_shuffled: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_powershell_shuffled: warning ignoreLASTEXITCODE=i",
		"template/gen/steps-root/root_inputs_powershell_with_common: warning errorActionPreference=e",
		"template/gen/steps-root/root_inputs_pwsh_reverse: warning errorActionPreference=e",
		"template/gen/steps-root/root_inputs_pwsh_reverse: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_pwsh_reverse: warning ignoreLASTEXITCODE=i",
		"template/gen/steps-root/root_inputs_pwsh_shuffled: warning errorActionPreference=e",
		"template/gen/steps-root/root_inputs_pwsh_shuffled: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_pwsh_shuffled: warning ignoreLASTEXITCODE=i",
		"template/gen/steps-root/root_inputs_pwsh_with_common: warning errorActionPreference=e",
		"template/gen/steps-root/root_inputs_script_reverse: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_script_shuffled: warning failOnStderr=f",
		"template/gen/steps-root/root_inputs_script_with_common: warning failOnStderr=f",
		"template/gen/steps-root/root_pwsh_prop_03: warning errorActionPreference=x",
		"template/gen/steps-root/root_pwsh_prop_05: warning ignoreLASTEXITCODE=x",
		"template/gen/steps-root/root_script_prop_02: warning failOnStderr=x",
		"template/gen/pipeline/pipe_docs_name_at: run-number warning",
		"template/gen/pipeline/pipe_docs_name_backslash: run-number warning",
		"template/gen/pipeline/pipe_docs_name_colon: run-number warning",
		"template/gen/pipeline/pipe_docs_name_dot_end: run-number warning",
		"template/gen/pipeline/pipe_docs_name_dquote: run-number warning",
		"template/gen/pipeline/pipe_docs_name_gt: run-number warning",
		"template/gen/pipeline/pipe_docs_name_len255: run-number error",
		"template/gen/pipeline/pipe_docs_name_len256: run-number warning",
		"template/gen/pipeline/pipe_docs_name_lt: run-number warning",
		"template/gen/pipeline/pipe_docs_name_pipe: run-number warning",
		"template/gen/pipeline/pipe_docs_name_question: run-number warning",
		"template/gen/pipeline/pipe_docs_name_slash: run-number warning",
		"template/gen/pipeline/pipe_docs_name_star: run-number warning",
		"template/gen/tasks/task_in_bool_one: warning failOnStderr=1",
		"template/gen/tasks/task_in_bool_yes: warning failOnStderr=yes",
		"template/gen/tasks/task_in_int_bad: warning ParallelCount=lots",
		"template/gen/tasks/task_in_null: warning failOnStderr=null",
		"template/gen/tasks/task_in_picklist_bad: warning errorActionPreference=bogus",
		"template/gen/tasks/task_in_radio_bad: warning targetType=nope",
	}
	slices.Sort(want)
	var got []string
	n := 0
	position := func(n *yaml.Node) (string, int, int) { return "", n.Line, n.Column }
	err := filepath.WalkDir("../../cases", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "expected.yml" {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil // not a pipeline
		}
		n++
		dir := strings.TrimPrefix(filepath.ToSlash(filepath.Dir(p)), "../../cases/")
		for _, f := range Lint(&doc, Options{Position: position}).Findings {
			got = append(got, dir+": "+detail(f))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 1000 {
		t.Fatalf("linted %d pipelines; cases missing?", n)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// detail is what TestCases keeps of a finding: the input, or the input and
// its value.
func detail(f Finding) string {
	switch f.Rule {
	case "unknown-input":
		_, after, _ := strings.Cut(f.Message, "has no input '")
		name, _, _ := strings.Cut(after, "'")
		return name
	case "input-type", "unknown-option":
		_, after, _ := strings.Cut(f.Message, "input '")
		name, _, _ := strings.Cut(after, "'")
		_, rest, ok := strings.Cut(after, ", and '")
		if !ok {
			_, rest, _ = strings.Cut(after, "option '")
		}
		value, _, _ := strings.Cut(rest, "'")
		return string(f.Severity) + " " + name + "=" + value
	}
	if f.Rule == "run-number" {
		return f.Rule + " " + string(f.Severity)
	}
	detail, _, _ := strings.Cut(f.Message, ":")
	return detail
}
