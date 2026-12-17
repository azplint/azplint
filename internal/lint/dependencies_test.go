package lint

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/azplint/azplint/internal/tasks"
	"github.com/azplint/azplint/internal/template"
)

// The pipelines are written as the server writes them; a stage without
// dependsOn depends on the one before it.

func TestDependencies(t *testing.T) {
	src := `
stages:
- stage: S1
  jobs:
  - job: A
    steps:
    - task: PowerShell@2
      inputs: {targetType: inline, script: x}
    - task: PowerShell@2
      inputs: {targetType: inline, script: x}
    - task: PowerShell@2
      name: s
      inputs: {targetType: inline, script: x}
  - job: C
    steps: [{task: CmdLine@2, inputs: {script: x}}]
  - job: B
    dependsOn: [A]
    variables:
    - {name: good, value: "$[ dependencies.A.outputs['s.v'] ]"}
    - {name: lower, value: "$[ dependencies.a.outputs['S.V'] ]"}
    - {name: auto, value: "$[ dependencies.A.outputs['PowerShell2.w'] ]"}
    - {name: novar, value: "$[ dependencies.A.outputs['s.nope'] ]"}
    - {name: nostep, value: "$[ dependencies.A.outputs['nope.v'] ]"}
    - {name: nojob, value: "$[ dependencies.Z.outputs['s.v'] ]"}
    - {name: notdep, value: "$[ dependencies.C.outputs['s.v'] ]"}
    - {name: form, value: "$[ dependencies.A.outputs['v'] ]"}
    - {name: plain, value: "dependencies.Z"}
    steps: [{task: CmdLine@2, inputs: {script: x}}]
  - job: D
    dependsOn: [B]
    condition: and(eq(dependencies.A.result, 'Succeeded'), eq(dependencies.C.result, 'Succeeded'))
    variables:
    - {name: anc, value: "$[ dependencies.A.outputs['s.v'] ]"}
    steps: [{task: CmdLine@2, inputs: {script: x}}]
- stage: S2
  jobs: [{job: B, steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]}]
- stage: C1
  dependsOn: [S2]
  condition: and(eq(dependencies.S1.outputs['A.s.v'], 'x'), eq(dependencies.P.result, 'Succeeded'))
  variables:
  - {name: sdep, value: "$[ stageDependencies.S2.B.outputs['s.v'] ]"}
  - {name: snotdep, value: "$[ stageDependencies.S1.A.outputs['s.v'] ]"}
  - {name: sdepform, value: "$[ dependencies.S2.outputs['B.s.v'] ]"}
  jobs:
  - job: G
    variables:
    - {name: dep, value: "$[ stageDependencies.S2.B.outputs['s.v'] ]"}
    - {name: nojob, value: "$[ stageDependencies.S2.Z.outputs['s.v'] ]"}
    - {name: nostage, value: "$[ stageDependencies.S9.A.outputs['s.v'] ]"}
    steps: [{task: CmdLine@2, inputs: {script: x}}]
- stage: P
  dependsOn: []
  jobs: [{job: P, steps: [{task: CmdLine@2, inputs: {script: x}}]}]
`
	var got []string
	for _, f := range lintString(t, src, tasks.Builtin()) {
		got = append(got, f.Where+": "+f.Message)
	}
	const empty = " It is always empty when the pipeline runs."
	want := []string{
		"stage 'S1', job 'B': dependencies.A.outputs['nope.v']: job 'A' has no step named 'nope'." + empty,
		"stage 'S1', job 'B': dependencies.Z: there is no job 'Z' in stage 'S1'." + empty,
		"stage 'S1', job 'B': dependencies.C: job 'B' doesn't depend on job 'C' (dependsOn); only the jobs it names there can be read." + empty,
		"stage 'S1', job 'B': dependencies.A.outputs['v']: an output is named 'step.variable'." + empty,
		"stage 'S1', job 'D': dependencies.C: job 'D' doesn't depend on job 'C' (dependsOn), directly or through other jobs." + empty,
		"stage 'S1', job 'D': dependencies.A: job 'D' doesn't depend on job 'A' (dependsOn); only the jobs it names there can be read." + empty,
		"stage 'C1': dependencies.P: stage 'C1' doesn't depend on stage 'P' (dependsOn), directly or through other stages." + empty,
		"stage 'C1': stageDependencies.S1: stage 'C1' doesn't depend on stage 'S1' (dependsOn); only the stages it names there can be read." + empty,
		"stage 'C1': dependencies.S2: a stage's variables can't read dependencies; stageDependencies.<stage>.<job>.outputs['<step>.<variable>'] can." + empty,
		"stage 'C1', job 'G': stageDependencies.S2.Z: there is no job 'Z' in stage 'S2'." + empty,
		"stage 'C1', job 'G': stageDependencies.S9: there is no stage 'S9'." + empty,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestStrategyOutputs follows agent run 870: a job with a strategy
// names its outputs '<leg>.<step>.<variable>'.
func TestStrategyOutputs(t *testing.T) {
	src := `
stages:
- stage: __default
  jobs:
  - job: M
    strategy: {matrix: {leg1: {x: one}, Leg2: {x: two}}}
    steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]
  - job: PL
    strategy: {parallel: 2}
    steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]
  - job: X
    strategy: {matrix: "$[ variables.m ]"}
    steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]
  - job: E
    strategy: {}
    steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]
  - job: MP
    strategy: {maxParallel: 2}
    steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]
  - job: EM
    strategy: {matrix: {}}
    steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]
  - job: P1
    strategy: {parallel: 1}
    steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]
  - job: R
    dependsOn: [M, PL, X, E, MP, EM, P1]
    variables:
    - {name: m1, value: "$[ dependencies.M.outputs['s.v'] ]"}
    - {name: m2, value: "$[ dependencies.M.outputs['M_leg1.s.v'] ]"}
    - {name: m3, value: "$[ dependencies.M.outputs['leg1.s.v'] ]"}
    - {name: m4, value: "$[ dependencies.M.outputs['Leg2.s.v'] ]"}
    - {name: m5, value: "$[ dependencies.M.outputs['leg1.nope.v'] ]"}
    - {name: p1, value: "$[ dependencies.PL.outputs['Job1.s.v'] ]"}
    - {name: p2, value: "$[ dependencies.PL.outputs['Job3.s.v'] ]"}
    - {name: x1, value: "$[ dependencies.X.outputs['any.s.v'] ]"}
    - {name: e1, value: "$[ dependencies.E.outputs['s.v'] ]"}
    - {name: e2, value: "$[ dependencies.MP.outputs['s.v'] ]"}
    - {name: e3, value: "$[ dependencies.EM.outputs['s.v'] ]"}
    - {name: e4, value: "$[ dependencies.P1.outputs['s.v'] ]"}
    steps: [{task: CmdLine@2, inputs: {script: x}}]
`
	var got []string
	for _, f := range lintString(t, src, tasks.Builtin()) {
		msg, _, _ := strings.Cut(f.Message, " It is always empty")
		got = append(got, msg)
	}
	want := []string{
		"dependencies.M.outputs['s.v']: job 'M' has a strategy, so its outputs are named '<leg>.<step>.<variable>' (its legs: leg1, Leg2).",
		"dependencies.M.outputs['M_leg1.s.v']: job 'M' has no leg 'M_leg1' (its legs: leg1, Leg2).",
		"dependencies.M.outputs['leg1.nope.v']: job 'M' has no step named 'nope'.",
		"dependencies.PL.outputs['Job3.s.v']: job 'PL' has no leg 'Job3' (its legs: Job1, Job2).",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestDeploymentOutputs: a deployment's outputs are named by the
// jobs its hooks run as, which depend on the strategy and on whether it
// runs on VMs (runs 970, 971, 973-976).
func TestDeploymentOutputs(t *testing.T) {
	src := `
stages:
- stage: S1
  jobs:
  - deployment: DEP
    environment: {name: env1}
    strategy:
      runOnce:
        preDeploy: {steps: [{task: CmdLine@2, name: p, inputs: {script: x}}]}
        deploy: {steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]}
        on: {success: {steps: [{task: CmdLine@2, name: o, inputs: {script: x}}]}}
  - deployment: ONE
    environment: {name: env1}
    strategy: {runOnce: {deploy: {steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]}}}
  - deployment: VM
    environment: {name: env1, resourceType: VirtualMachine}
    strategy: {runOnce: {deploy: {steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]}}}
  - deployment: RES
    environment: {name: env1.web}
    strategy: {runOnce: {deploy: {steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]}}}
  - deployment: ROLL
    environment: {name: env1, resourceType: VirtualMachine}
    strategy:
      rolling:
        maxParallel: 1
        deploy: {steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]}
  - deployment: CAN
    environment: {name: env1, resourceType: Kubernetes}
    strategy:
      canary:
        increments: [10, 20]
        preDeploy: {steps: [{task: CmdLine@2, name: p, inputs: {script: x}}]}
        deploy: {steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]}
  - job: R
    dependsOn: [DEP, ONE, VM, RES, ROLL, CAN]
    variables:
    - {name: d1, value: "$[ dependencies.DEP.outputs['PreDeploy.p.v'] ]"}
    - {name: d2, value: "$[ dependencies.DEP.outputs['deploy.s.v'] ]"}
    - {name: d3, value: "$[ dependencies.DEP.outputs['OnSuccess.o.v'] ]"}
    - {name: d4, value: "$[ dependencies.DEP.outputs['s.v'] ]"}
    - {name: d5, value: "$[ dependencies.DEP.outputs['DEP.s.v'] ]"}
    - {name: d6, value: "$[ dependencies.DEP.outputs['Deploy.p.v'] ]"}
    - {name: o1, value: "$[ dependencies.ONE.outputs['ONE.s.v'] ]"}
    - {name: o2, value: "$[ dependencies.ONE.outputs['Deploy.s.v'] ]"}
    - {name: v1, value: "$[ dependencies.VM.outputs['Deploy_web1.s.v'] ]"}
    - {name: v2, value: "$[ dependencies.VM.outputs['VM.s.v'] ]"}
    - {name: e1, value: "$[ dependencies.RES.outputs['RES.s.v'] ]"}
    - {name: e2, value: "$[ dependencies.RES.outputs['Deploy_web.s.v'] ]"}
    - {name: r1, value: "$[ dependencies.ROLL.outputs['deploy_WEB1.s.v'] ]"}
    - {name: r2, value: "$[ dependencies.ROLL.outputs['Deploy.s.v'] ]"}
    - {name: c1, value: "$[ dependencies.CAN.outputs['Deploy_20.s.v'] ]"}
    - {name: c2, value: "$[ dependencies.CAN.outputs['Deploy_100.s.v'] ]"}
    - {name: c3, value: "$[ dependencies.CAN.outputs['PreDeploy.p.v'] ]"}
    - {name: c4, value: "$[ dependencies.CAN.outputs['Deploy_30.s.v'] ]"}
    - {name: c5, value: "$[ dependencies.CAN.outputs['Deploy.s.v'] ]"}
    - {name: c6, value: "$[ dependencies.CAN.outputs['Deploy_10.s.v.x'] ]"}
    steps: [{task: CmdLine@2, inputs: {script: x}}]
- stage: S2
  dependsOn: [S1]
  variables:
  - {name: x1, value: "$[ stageDependencies.S1.DEP.outputs['RouteTraffic.s.v'] ]"}
  - {name: x2, value: "$[ stageDependencies.S1.DEP.outputs['Deploy.s.v'] ]"}
  jobs:
  - job: J
    steps: [{task: CmdLine@2, inputs: {script: x}}]
`
	var got []string
	for _, f := range lintString(t, src, tasks.Builtin()) {
		msg, _, _ := strings.Cut(f.Message, " It is always empty")
		got = append(got, msg)
	}
	jobs := func(dep, names string) string {
		return fmt.Sprintf("deployment '%s' runs its hooks as jobs, so its outputs are named '<job>.<step>.<variable>' (its jobs: %s).", dep, names)
	}
	dep := jobs("DEP", "PreDeploy, Deploy, OnSuccess")
	can := jobs("CAN", "PreDeploy, Deploy_10, Deploy_20, Deploy_100")
	want := []string{
		"dependencies.DEP.outputs['s.v']: " + dep,
		"dependencies.DEP.outputs['DEP.s.v']: " + dep,
		"dependencies.DEP.outputs['Deploy.p.v']: job 'Deploy' of deployment 'DEP' has no step named 'p'.",
		"dependencies.ONE.outputs['Deploy.s.v']: " + jobs("ONE", "ONE"),
		"dependencies.VM.outputs['VM.s.v']: " + jobs("VM", "Deploy_<resource>"),
		"dependencies.ROLL.outputs['Deploy.s.v']: " + jobs("ROLL", "Deploy_<resource>"),
		"dependencies.CAN.outputs['Deploy_30.s.v']: " + can,
		"dependencies.CAN.outputs['Deploy.s.v']: " + can,
		"stageDependencies.S1.DEP.outputs['RouteTraffic.s.v']: " + dep,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRuns977And978: an output's first part is a step (a leg for a
// strategy), the variable's name may hold dots; a job's condition reads
// through stageDependencies only the stages its stage names in dependsOn,
// a stage's condition none (runs 977, 978).
func TestRuns977And978(t *testing.T) {
	src := `
stages:
- stage: S1
  jobs:
  - job: J
    steps: [{task: CmdLine@2, name: s, inputs: {script: x}}]
  - job: R
    dependsOn: [J]
    variables:
    - {name: a, value: "$[ dependencies.J.outputs['s.v'] ]"}
    - {name: b, value: "$[ dependencies.J.outputs['J.s.v'] ]"}
    - {name: c, value: "$[ dependencies.J.outputs['s.v.x'] ]"}
    steps: [{task: CmdLine@2, inputs: {script: x}}]
- stage: S2
  dependsOn: [S1]
  jobs:
  - job: K
    condition: eq(stageDependencies.S1.J.outputs['s.v'], 'j')
    steps: [{task: CmdLine@2, inputs: {script: x}}]
- stage: S3
  dependsOn: [S2]
  condition: and(eq(dependencies.S1.outputs['J.s.v'], 'j'), eq(stageDependencies.S2.K.outputs['s.v'], 'k'))
  jobs:
  - job: L
    condition: eq(stageDependencies.S1.J.outputs['s.v'], 'j')
    steps: [{task: CmdLine@2, inputs: {script: x}}]
`
	var got []string
	for _, f := range lintString(t, src, tasks.Builtin()) {
		if f.Rule != "unknown-dependency" {
			continue
		}
		msg, _, _ := strings.Cut(f.Message, " It is always empty")
		got = append(got, msg)
	}
	want := []string{
		"dependencies.J.outputs['J.s.v']: job 'J' has no step named 'J'; a job without a strategy names its outputs 'step.variable'.",
		"stageDependencies.S2: a stage's condition can't read stageDependencies; dependencies.<stage>.outputs['<job>.<step>.<variable>'] can.",
		"stageDependencies.S1: stage 'S3' doesn't depend on stage 'S1' (dependsOn); only the stages it names there can be read.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestDependencySeverity: a reference in a template is a warning, in the
// pipeline's own file an error.
func TestDependencySeverity(t *testing.T) {
	files := fstest.MapFS{
		"t.yml": {Data: []byte("jobs:\n- job: k\n  variables:\n    v: $[ stageDependencies.Gone.x.outputs['s.v'] ]\n  steps:\n  - script: a\n")},
	}
	pipeline := "stages:\n- stage: A\n  jobs:\n  - template: t.yml\n- stage: B\n  dependsOn: A\n  condition: eq(dependencies.Missing.result, 'Succeeded')\n  jobs:\n  - job: j\n    steps:\n    - script: b\n"
	env := &template.Env{
		File:       "/azure-pipelines.yml",
		System:     template.SystemVariables("refs/heads/main", ""),
		Repository: &template.Repository{Files: files},
	}
	got, err := template.Expand([]byte(pipeline), env)
	if err != nil {
		t.Fatal(err)
	}
	var sev []string
	for _, f := range Lint(got, Options{File: env.File, Position: env.Position}).Findings {
		sev = append(sev, fmt.Sprintf("%s:%d %s", f.File, f.Line, f.Severity))
	}
	if want := []string{"/t.yml:4 warning", "/azure-pipelines.yml:7 error"}; !slices.Equal(sev, want) {
		t.Errorf("got %q, want %q", sev, want)
	}
}

// TestPassedToTemplate: a finding in jobs or steps passed to a template is
// where they are written, not at the template's ${{ }} that puts them in: in
// the pipeline's own file it is an error and its azplint-ignore comment
// applies. So through a template that passes them on with each, for jobs a
// template passes to another, also one with the old form of parameters, and
// for a template's default value. A value a run is started with is in no
// file: its finding is where it is used.
func TestPassedToTemplate(t *testing.T) {
	files := fstest.MapFS{
		"a.yml": {Data: []byte(`parameters:
- name: jobs
  type: jobList
- name: steps
  type: stepList
  default:
  - task: Bash@3
    inputs: {script: x, fromDefault: 1}
jobs:
- template: b.yml
  parameters:
    jobs: ${{ parameters.jobs }}
- job: Inner
  steps: ${{ parameters.steps }}
- template: b.yml
  parameters:
    jobs:
    - job: Lit
      steps:
      - task: Bash@3
        inputs: {script: x, literal: 1}
- template: c.yml
  parameters:
    jobs:
    - job: Old
      steps:
      - task: Bash@3
        inputs: {script: x, old: 1}
`)},
		// The old form of parameters, a mapping.
		"c.yml": {Data: []byte("parameters:\n  jobs: []\njobs: ${{ parameters.jobs }}\n")},
		"b.yml": {Data: []byte(`parameters:
- name: jobs
  type: jobList
jobs:
- ${{ each j in parameters.jobs }}:
  - ${{ j }}
`)},
	}
	pipeline := `extends:
  template: a.yml
  parameters:
    jobs:
    - job: A
      steps:
      - script: echo
    - job: B
      dependsOn: A
      condition: eq(dependencies.Bild.result, 'x')
      steps:
      - task: Bash@3
        inputs: {script: x, passed: 1}
    - job: C
      dependsOn: A
      # azplint-ignore: unknown-dependency
      condition: eq(dependencies.Bild.result, 'x')
      steps:
      - script: echo
`
	env := &template.Env{
		File:       "/azure-pipelines.yml",
		System:     template.SystemVariables("refs/heads/main", ""),
		Repository: &template.Repository{Files: files},
	}
	got, err := template.Expand([]byte(pipeline), env)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, f := range Lint(got, Options{File: env.File, Position: env.Position, Sources: env.Sources()}).Findings {
		found = append(found, fmt.Sprintf("%s:%d:%d %s %s", f.File, f.Line, f.Col, f.Severity, f.Rule))
	}
	slices.Sort(found)
	want := []string{
		"/a.yml:21:29 warning unknown-input",
		"/a.yml:28:29 warning unknown-input",
		"/a.yml:8:25 warning unknown-input",
		"/azure-pipelines.yml:10:18 error unknown-dependency",
		"/azure-pipelines.yml:13:29 warning unknown-input",
	}
	if !slices.Equal(found, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(found, "\n"), strings.Join(want, "\n"))
	}
}

// TestGivenParameterPlace: steps a run is started with are in no file, so a
// finding in them is at the ${{ }} that puts them in the pipeline.
func TestGivenParameterPlace(t *testing.T) {
	pipeline := `parameters:
- name: steps
  type: stepList
  default: []
steps:
- ${{ parameters.steps }}
`
	env := &template.Env{
		File:       "/azure-pipelines.yml",
		System:     template.SystemVariables("refs/heads/main", ""),
		Parameters: map[string]string{"steps": "- task: Bash@3\n  inputs: {script: x, given: 1}\n"},
		Repository: &template.Repository{Files: fstest.MapFS{}},
	}
	got, err := template.Expand([]byte(pipeline), env)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, f := range Lint(got, Options{File: env.File, Position: env.Position}).Findings {
		found = append(found, fmt.Sprintf("%s:%d %s", f.File, f.Line, f.Rule))
	}
	if want := []string{"/azure-pipelines.yml:6 unknown-input"}; !slices.Equal(found, want) {
		t.Errorf("got %q, want %q", found, want)
	}
}
