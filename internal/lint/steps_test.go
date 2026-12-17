package lint

import (
	"slices"
	"strings"
	"testing"

	"github.com/azplint/azplint/internal/tasks"
)

// lintRules lints src against the organization's tasks and gives each
// finding of the step rules as rule, severity, where and the message up to
// cut; a readonly-variable message up to what the agent reports.
func lintRules(t *testing.T, src, cut string) []string {
	t.Helper()
	var got []string
	for _, f := range lintString(t, src, tasks.Builtin()) {
		switch f.Rule {
		case "env-shadowed", "readonly-variable", "condition-status":
			end := cut
			if f.Rule == "readonly-variable" {
				end = ". The agent"
			}
			msg, _, _ := strings.Cut(f.Message, end)
			got = append(got, f.Rule+" "+string(f.Severity)+" "+f.Where+" "+msg)
		}
	}
	return got
}

func TestStepRules(t *testing.T) {
	src := `
variables:
- {name: lower, value: v}
- {name: my.var, value: v}
- {name: ro, value: r, readonly: true}
stages:
- stage: S1
  variables:
  - {name: st, value: s}
  jobs:
  - job: A
    variables:
    - {name: jobro, value: j, readonly: true}
    steps:
    - task: CmdLine@2
      inputs: {script: x}
      env: {LOWER: a, MY_VAR: b, ST: c, Lower: d, lower_x: e, BUILD_REASON: f, OTHER: g}
    - task: CmdLine@2
      inputs: {script: x}
      # the variable's own value: no finding
      env: {Lower: $(lower), My_Var: v, BUILD_REASON: $(Build.Reason)}
    - task: Bash@3
      name: set
      inputs:
        targetType: inline
        script: |
          echo "##vso[task.setvariable variable=RO]x"
          echo "##vso[task.setvariable variable=jobro]x"
          echo "##vso[task.setvariable variable=Build.SourceBranch;]x"
          echo "##vso[task.setvariable variable=mine]x"
    - task: CmdLine@2
      condition: eq(variables.lower, 'v')
      inputs: {script: x}
    - task: CmdLine@2
      condition: and(succeeded(), eq(variables.lower, 'v'))
      inputs: {script: x}
    - task: CmdLine@2
      condition: True
      inputs: {script: x}
  - job: B
    dependsOn: A
    condition: eq(variables.lower, 'v')
    steps:
    - task: CmdLine@2
      condition: eq(1, 1)
      inputs: {script: x}
  - job: C
    dependsOn: [A]
    condition: eq(dependencies.A.result, 'Failed')
    steps:
    - task: CmdLine@2
      inputs: {script: x}
  - job: D
    condition: eq(variables.lower, 'v')
    steps:
    - task: CmdLine@2
      inputs: {script: x}
- stage: S2
  dependsOn: [S1]
  condition: eq(variables.lower, 'v')
  jobs:
  - job: E
    steps:
    - task: CmdLine@2
      inputs: {script: x}
`
	got := lintRules(t, src, ":")
	want := []string{
		"env-shadowed error job 'A', step 1 (CmdLine@2) env 'LOWER' is never seen",
		"env-shadowed error job 'A', step 1 (CmdLine@2) env 'MY_VAR' is never seen",
		"env-shadowed error job 'A', step 1 (CmdLine@2) env 'ST' is never seen",
		"env-shadowed warning job 'A', step 1 (CmdLine@2) env 'Lower' is never seen on Windows agents",
		"env-shadowed error job 'A', step 1 (CmdLine@2) env 'BUILD_REASON' is never seen",
		"readonly-variable error job 'A', step 'set' (Bash@3) Setting 'RO' fails the step: it is read-only (declared readonly at the pipeline's root)",
		"readonly-variable error job 'A', step 'set' (Bash@3) Setting 'Build.SourceBranch' fails the step: it is read-only (a predefined variable)",
		"condition-status warning job 'A', step 4 (CmdLine@2) Condition 'eq(variables.lower, 'v')' calls no status function, so it replaces the default succeeded()",
		"condition-status warning stage 'S1', job 'B' Condition 'eq(variables.lower, 'v')' calls no status function, so it replaces the default succeeded()",
		"condition-status warning stage 'S2' Condition 'eq(variables.lower, 'v')' calls no status function, so it replaces the default succeeded()",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestPredefined: a stage's readonly holds in its own jobs only; setvariable
// may change TF_BUILD; System.AccessToken isn't in the environment, so env
// may map it.
func TestPredefined(t *testing.T) {
	src := `
stages:
- stage: S
  variables:
  - {name: stro, value: s, readonly: true}
  jobs:
  - job: A
    variables:
    - {name: jro, value: j, readonly: true}
    steps:
    - task: Bash@3
      inputs:
        targetType: inline
        script: |
          echo "##vso[task.setvariable variable=stro]x"
          echo "##vso[task.setvariable variable=jro]x"
          echo "##vso[task.setvariable variable=TF_BUILD]x"
          echo "##vso[task.setvariable variable=System.JobAttempt]x"
      env: {SYSTEM_ACCESSTOKEN: $(System.AccessToken), BUILD_QUEUEDBY: x}
- stage: T
  jobs:
  - job: B
    steps:
    - task: AzureCLI@2
      inputs: {inlineScript: 'echo "##vso[task.setvariable variable=stro]x"'}
`
	got := lintRules(t, src, ". ")
	want := []string{
		"env-shadowed error job 'A', step 1 (Bash@3) env 'BUILD_QUEUEDBY' is never seen: variable 'Build.QueuedBy' is in the step's environment as BUILD_QUEUEDBY, and the agent's variables win over a step's env",
		"readonly-variable error job 'A', step 1 (Bash@3) Setting 'stro' fails the step: it is read-only (declared readonly in stage 'S')",
		"readonly-variable error job 'A', step 1 (Bash@3) Setting 'System.JobAttempt' fails the step: it is read-only (a predefined variable)",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s", strings.Join(got, "\n"))
	}
}

// TestSameValue: an env value that is the variable's own value, written
// another way, isn't shadowed.
func TestSameValue(t *testing.T) {
	src := `
variables:
- {name: config, value: $(upper)}
- {name: upper, value: Release}
- {name: other, value: $(config)}
- {name: token, value: $(System.AccessToken)}
- {name: late, value: '$[ variables.x ]'}
stages:
- stage: S
  jobs:
  - job: A
    steps:
    - task: CmdLine@2
      inputs: {script: x}
      env: {CONFIG: Release, OTHER: $(upper), TOKEN: $(System.AccessToken), UPPER: $(config), LATE: $(late), Late: x}
`
	got := lintRules(t, src, ":")
	want := []string{
		"env-shadowed warning job 'A', step 1 (CmdLine@2) env 'Late' is never seen on Windows agents",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s", strings.Join(got, "\n"))
	}
}

// TestDeploymentEnv: a deployment has Environment.Name in its environment
// (run 995); a job hasn't.
func TestDeploymentEnv(t *testing.T) {
	src := `
stages:
- stage: __default
  jobs:
  - deployment: D
    environment: {name: env1}
    strategy:
      runOnce:
        deploy:
          steps:
          - task: CmdLine@2
            inputs: {script: x}
            env: {ENVIRONMENT_NAME: x}
  - job: J
    steps:
    - task: CmdLine@2
      inputs: {script: x}
      env: {ENVIRONMENT_NAME: x}
`
	var got []string
	for _, f := range lintString(t, src, tasks.Builtin()) {
		got = append(got, f.Rule+" "+f.Where)
	}
	if want := []string{"env-shadowed job 'D', step 1 (CmdLine@2)"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

// TestStrategyEnv: each hook has its strategy's variables (runs 1029-1032):
// canary's increment only in deploy, routeTraffic and postRouteTraffic, its
// action in on.failure too; runOnce has Strategy.Name only on a virtual
// machine, the resource's name on any resource. Steps are numbered on
// through the hooks.
func TestStrategyEnv(t *testing.T) {
	src := `
stages:
- stage: __default
  jobs:
  - deployment: C
    environment: {name: env1.default}
    strategy:
      canary:
        increments: [10]
        preDeploy:
          steps:
          - task: CmdLine@2
            inputs: {script: x}
            env: {STRATEGY_INCREMENT: x, STRATEGY_CYCLENAME: y}
        deploy:
          steps:
          - task: CmdLine@2
            inputs: {script: x}
            env: {STRATEGY_INCREMENT: x}
  - deployment: O
    environment: {name: env1}
    strategy:
      runOnce:
        deploy:
          steps:
          - task: CmdLine@2
            inputs: {script: x}
            env: {STRATEGY_NAME: x, ENVIRONMENT_RESOURCENAME: y}
  - deployment: R
    environment: {name: env1}
    strategy:
      rolling:
        deploy:
          steps:
          - task: CmdLine@2
            inputs: {script: x}
            env: {STRATEGY_NAME: x, ENVIRONMENT_RESOURCENAME: y}
  - deployment: V
    environment: {name: env1, resourceName: vm1, resourceType: VirtualMachine}
    strategy:
      runOnce:
        deploy:
          steps:
          - task: CmdLine@2
            inputs: {script: x}
            env: {STRATEGY_NAME: x, ENVIRONMENT_RESOURCENAME: y}
  - deployment: K
    environment: {name: env1.default}
    strategy:
      runOnce:
        deploy:
          steps:
          - task: CmdLine@2
            inputs: {script: x}
            env: {STRATEGY_NAME: x, ENVIRONMENT_RESOURCENAME: y}
  - deployment: F
    environment: {name: env1.default}
    strategy:
      canary:
        increments: [10]
        deploy:
          steps:
          - task: CmdLine@2
            inputs: {script: x}
        on:
          failure:
            steps:
            - task: CmdLine@2
              inputs: {script: x}
              env: {STRATEGY_ACTION: x, STRATEGY_INCREMENT: y}
          success:
            steps:
            - task: CmdLine@2
              inputs: {script: x}
              env: {STRATEGY_ACTION: x}
`
	var got []string
	for _, f := range lintString(t, src, tasks.Builtin()) {
		msg, _, _ := strings.Cut(f.Message, " is never seen")
		got = append(got, f.Where+" "+msg)
	}
	want := []string{
		"job 'C', step 1 (CmdLine@2) env 'STRATEGY_CYCLENAME'",
		"job 'C', step 2 (CmdLine@2) env 'STRATEGY_INCREMENT'",
		"job 'R', step 1 (CmdLine@2) env 'STRATEGY_NAME'",
		"job 'R', step 1 (CmdLine@2) env 'ENVIRONMENT_RESOURCENAME'",
		"job 'V', step 1 (CmdLine@2) env 'STRATEGY_NAME'",
		"job 'V', step 1 (CmdLine@2) env 'ENVIRONMENT_RESOURCENAME'",
		"job 'K', step 1 (CmdLine@2) env 'ENVIRONMENT_RESOURCENAME'",
		"job 'F', step 2 (CmdLine@2) env 'STRATEGY_ACTION'",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s", strings.Join(got, "\n"))
	}
}
