package template

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/azplint/azplint/internal/schema"
)

// schemaPlace is where a test puts a key of the schema: in a mapping of the
// entries base, which stands for @ in the pipeline, or in t.yml.
type schemaPlace struct {
	pipeline, template string
	base               []string
}

// places are the places of the schema, by the names units.txt gives them.
var places = map[string]schemaPlace{
	"task{task}":                      {"steps: [@]", "", []string{"task: CmdLine@2", "inputs: {script: x}"}},
	"taskBase":                        {"steps: [@]", "", []string{"task: CmdLine@2", "inputs: {script: x}"}},
	"pipeline":                        {"@", "", []string{"steps: [{script: x}]"}},
	"pipelineAnyBase":                 {"@", "", []string{"steps: [{script: x}]"}},
	"pipelineBase":                    {"@", "", []string{"steps: [{script: x}]"}},
	"pipelinePR":                      {"@", "", []string{"steps: [{script: x}]"}},
	"pipelineParameters":              {"@", "", []string{"steps: [{script: x}]"}},
	"pipelineSchedules":               {"@", "", []string{"steps: [{script: x}]"}},
	"pipelineTrigger":                 {"@", "", []string{"steps: [{script: x}]"}},
	"resources":                       {"resources: @\nsteps: [{script: x}]", "", []string{}},
	"trigger":                         {"trigger: @\nsteps: [{script: x}]", "", []string{}},
	"triggerBranchFilter":             {"trigger: {branches: @}\nsteps: [{script: x}]", "", []string{}},
	"includeExcludeFilters":           {"trigger: {paths: @}\nsteps: [{script: x}]", "", []string{}},
	"includeExcludeStringFilters":     {"trigger: {tags: @}\nsteps: [{script: x}]", "", []string{}},
	"pr":                              {"pr: @\nsteps: [{script: x}]", "", []string{}},
	"schedule{cron}":                  {"schedules: [@]\nsteps: [{script: x}]", "", []string{"cron: '0 0 * * *'", "branches: {include: [main]}"}},
	"extends":                         {"extends: @", "steps: [{script: x}]", []string{"template: t.yml"}},
	"extendsTemplate":                 {"extends: {template: t.yml}", "@", []string{"steps: [{script: x}]"}},
	"extendsTemplateBase":             {"extends: {template: t.yml}", "@", []string{"steps: [{script: x}]"}},
	"parametersTemplate":              {"extends: {template: t.yml}", "@", []string{"steps: [{script: x}]"}},
	"stepsTemplate":                   {"steps: [{template: t.yml}]", "@", []string{}},
	"jobsTemplate":                    {"jobs: [{template: t.yml}]", "@", []string{"jobs: [{job: j, steps: [{script: x}]}]"}},
	"stagesTemplate":                  {"stages: [{template: t.yml}]", "@", []string{"stages: [{stage: s, jobs: [{job: j, steps: [{script: x}]}]}]"}},
	"variablesTemplate":               {"variables: [{template: t.yml}]\nsteps: [{script: x}]", "@", []string{}},
	"stage{stage}":                    {"stages: [@]", "", []string{"stage: s", "jobs: [{job: j, steps: [{script: x}]}]"}},
	"stage{template}":                 {"stages: [@]", "stages: [{stage: s, jobs: [{job: j, steps: [{script: x}]}]}]", []string{"template: t.yml"}},
	"check":                           {"stages: [{stage: s, checks: [@], jobs: [{job: j, steps: [{script: x}]}]}]", "", []string{}},
	"job{job}":                        {"jobs: [@]", "", []string{"job: j", "steps: [{script: x}]"}},
	"job{deployment}":                 {"jobs: [@]", "", []string{"deployment: d", "environment: e", "strategy: {runOnce: {deploy: {steps: [{script: x}]}}}"}},
	"job{template}":                   {"jobs: [@]", "jobs: [{job: j, steps: [{script: x}]}]", []string{"template: t.yml"}},
	"jobWorkspace":                    {"jobs: [{job: j, workspace: @, steps: [{script: x}]}]", "", []string{}},
	"jobStrategy":                     {"jobs: [{job: j, strategy: @, steps: [{script: x}]}]", "", []string{}},
	"jobContainer":                    {"jobs: [{job: j, container: @, steps: [{script: x}]}]", "", []string{"image: x"}},
	"readOnlyMounts":                  {"jobs: [{job: j, container: {image: x, mountReadOnly: @}, steps: [{script: x}]}]", "", []string{}},
	"explicitResources":               {"jobs: [{job: j, uses: @, steps: [{script: x}]}]", "", []string{}},
	"pool":                            {"jobs: [{job: j, pool: @, steps: [{script: x}]}]", "", []string{}},
	"deploymentEnvironment":           {"jobs: [{deployment: d, environment: @, strategy: {runOnce: {deploy: {steps: [{script: x}]}}}}]", "", []string{"name: e"}},
	"deploymentStrategy":              {"jobs: [{deployment: d, environment: e, strategy: @}]", "", []string{}},
	"runOnceDeploymentStrategy":       {"jobs: [{deployment: d, environment: e, strategy: {runOnce: @}}]", "", []string{"deploy: {steps: [{script: x}]}"}},
	"rollingDeploymentStrategy":       {"jobs: [{deployment: d, environment: e, strategy: {rolling: @}}]", "", []string{"deploy: {steps: [{script: x}]}"}},
	"canaryDeploymentStrategy":        {"jobs: [{deployment: d, environment: e, strategy: {canary: @}}]", "", []string{"increments: [10]", "deploy: {steps: [{script: x}]}"}},
	"deployHook":                      {"jobs: [{deployment: d, environment: e, strategy: {runOnce: {deploy: @}}}]", "", []string{"steps: [{script: x}]"}},
	"preDeployHook":                   {"jobs: [{deployment: d, environment: e, strategy: {runOnce: {preDeploy: @, deploy: {steps: [{script: x}]}}}}]", "", []string{"steps: [{script: x}]"}},
	"routeTrafficHook":                {"jobs: [{deployment: d, environment: e, strategy: {runOnce: {routeTraffic: @, deploy: {steps: [{script: x}]}}}}]", "", []string{"steps: [{script: x}]"}},
	"postRouteTrafficHook":            {"jobs: [{deployment: d, environment: e, strategy: {runOnce: {postRouteTraffic: @, deploy: {steps: [{script: x}]}}}}]", "", []string{"steps: [{script: x}]"}},
	"onSuccessOrFailureHook":          {"jobs: [{deployment: d, environment: e, strategy: {runOnce: {on: @, deploy: {steps: [{script: x}]}}}}]", "", []string{}},
	"onFailureHook":                   {"jobs: [{deployment: d, environment: e, strategy: {runOnce: {on: {failure: @}, deploy: {steps: [{script: x}]}}}}]", "", []string{"steps: [{script: x}]"}},
	"onSuccessHook":                   {"jobs: [{deployment: d, environment: e, strategy: {runOnce: {on: {success: @}, deploy: {steps: [{script: x}]}}}}]", "", []string{"steps: [{script: x}]"}},
	"phase{phase}":                    {"phases: [@]", "", []string{"phase: p", "steps: [{script: x}]"}},
	"phase{template}":                 {"phases: [@]", "phases: [{phase: p, steps: [{script: x}]}]", []string{"template: t.yml"}},
	"phaseQueueTarget":                {"phases: [{phase: p, queue: @, steps: [{script: x}]}]", "", []string{}},
	"phaseServerTarget":               {"phases: [{phase: p, server: @, steps: [{task: Delay@1, inputs: {delayForMinutes: '0'}}]}]", "", []string{}},
	"phaseTargetWorkspace":            {"phases: [{phase: p, queue: {workspace: @}, steps: [{script: x}]}]", "", []string{}},
	"step{script}":                    {"steps: [@]", "", []string{"script: x"}},
	"step{bash}":                      {"steps: [@]", "", []string{"bash: x"}},
	"step{pwsh}":                      {"steps: [@]", "", []string{"pwsh: x"}},
	"step{powershell}":                {"steps: [@]", "", []string{"powershell: x"}},
	"step{checkout}":                  {"steps: [@]", "", []string{"checkout: self"}},
	"step{download}":                  {"steps: [@]", "", []string{"download: current"}},
	"step{downloadBuild}":             {"steps: [@]", "", []string{"downloadBuild: b"}},
	"step{getPackage}":                {"steps: [@]", "", []string{"getPackage: p"}},
	"step{publish}":                   {"steps: [@]", "", []string{"publish: x"}},
	"step{upload}":                    {"steps: [@]", "", []string{"upload: x"}},
	"step{reviewApp}":                 {"steps: [@]", "", []string{"reviewApp: r"}},
	"step{template}":                  {"steps: [@]", "steps: [{script: x}]", []string{"template: t.yml"}},
	"stepTarget":                      {"steps: [{script: x, target: @}]", "", []string{}},
	"variable{name}":                  {"variables: [@]\nsteps: [{script: x}]", "", []string{"name: v"}},
	"variable{group}":                 {"variables: [@]\nsteps: [{script: x}]", "", []string{"group: g"}},
	"variable{template}":              {"variables: [@]\nsteps: [{script: x}]", "variables: []", []string{"template: t.yml"}},
	"pipelineTemplateParameter{name}": {"parameters: [@]\nsteps: [{script: x}]", "", []string{"name: p", "default: d"}},
	"templateParameter{name}":         {"steps: [{template: t.yml}]", "parameters: [@]\nsteps: [{script: x}]", []string{"name: p", "default: d"}},
	"containerBase":                   {"resources: {containers: [@]}\nsteps: [{script: x}]", "", []string{"container: c", "image: x"}},
	"containerResource{container}":    {"resources: {containers: [@]}\nsteps: [{script: x}]", "", []string{"container: c", "image: x"}},
	"containerResourceTrigger":        {"resources: {containers: [{container: c, type: ACR, azureSubscription: s, resourceGroup: g, registry: r, repository: p, trigger: @}]}\nsteps: [{script: x}]", "", []string{}},
	"repositoryResource{repository}":  {"resources: {repositories: [@]}\nsteps: [{script: x}]", "", []string{"repository: r", "type: git", "name: r"}},
	"legacyResource{repo}":            {"resources: [@]\nsteps: [{script: x}]", "", []string{"repo: self"}},
	"repositoryCheckoutOptions":       {"resources: {repositories: [{repository: r, type: git, name: r, checkoutOptions: @}]}\nsteps: [{script: x}]", "", []string{}},
	"buildResource{build}":            {"resources: {builds: [@]}\nsteps: [{script: x}]", "", []string{"build: b", "type: Jenkins", "connection: c", "source: s"}},
	"packageResource{package}":        {"resources: {packages: [@]}\nsteps: [{script: x}]", "", []string{"package: p", "type: Npm", "connection: c", "name: n"}},
	"pipelineResource{pipeline}":      {"resources: {pipelines: [@]}\nsteps: [{script: x}]", "", []string{"pipeline: p", "source: s"}},
	"pipelineResourceTrigger":         {"resources: {pipelines: [{pipeline: p, source: s, trigger: @}]}\nsteps: [{script: x}]", "", []string{}},
	"webhookResource{webhook}":        {"resources: {webhooks: [@]}\nsteps: [{script: x}]", "", []string{"webhook: w", "connection: c"}},
	"webhookFilter{path}":             {"resources: {webhooks: [{webhook: w, connection: c, filters: [@]}]}\nsteps: [{script: x}]", "", []string{"path: p", "value: v"}},
}

// definitions are where a test puts the values of a definition: the place
// and the key of one that takes them.
var definitions = map[string][2]string{
	"boolean":                       {"stage{stage}", "isSkippable"},
	"buildResourceTrigger":          {"buildResource{build}", "trigger"},
	"checkType":                     {"check", "type"},
	"containerArtifactType":         {"containerResource{container}", "type"},
	"containerResourceTrigger":      {"containerResource{container}", "trigger"},
	"legacyRepoResourceAlias":       {"legacyResource{repo}", "repo"},
	"lockBehavior":                  {"stage{stage}", "lockBehavior"},
	"packageResourceTrigger":        {"packageResource{package}", "trigger"},
	"pipelineResourceTrigger":       {"pipelineResource{pipeline}", "trigger"},
	"pipelineTemplateParameterType": {"pipelineTemplateParameter{name}", "type"},
	"pr":                            {"pipeline", "pr"},
	"stageTrigger":                  {"stage{stage}", "trigger"},
	"templateParameterType":         {"templateParameter{name}", "type"},
	"trigger":                       {"pipeline", "trigger"},
	"variableRestrictions":          {"stepTarget", "settableVariables"},
}

// anyKey are the places that take any key, as the server does.
var anyKey = map[string]string{
	"pool":                           "a mapping keeps any key (findings, pool)",
	"containerBase":                  "a container keeps the keys it doesn't read, as the server does",
	"containerResource{container}":   "a container keeps the keys it doesn't read, as the server does",
	"repositoryResource{repository}": "a repository keeps the keys it doesn't read (readRepositoryResource)",
}

// noBase are the places whose base alone doesn't expand, with why.
var noBase = map[string]string{
	"step{downloadBuild}":      "a build resource uses a service connection, which azplint doesn't expand",
	"step{getPackage}":         "a package resource uses a service connection, which azplint doesn't expand",
	"buildResource{build}":     "it uses a service connection, which azplint doesn't expand",
	"packageResource{package}": "it uses a service connection, which azplint doesn't expand",
	"webhookResource{webhook}": "it uses a service connection, which azplint doesn't expand",
	"webhookFilter{path}":      "a webhook uses a service connection, which azplint doesn't expand",
}

// differences are units the server's schema has and azplint doesn't take,
// each with why.
var differences = map[string]string{
	"key jobDecoratorSteps.steps": "the steps of a pipeline decorator's file, which isn't a pipeline: azplint doesn't read decorators",
}

// expandAt expands the place with the entries in its mapping.
func expandAt(p schemaPlace, entries []string) error {
	mapping := "{" + strings.Join(entries, ", ") + "}"
	files := fstest.MapFS{}
	if p.template != "" {
		files["t.yml"] = &fstest.MapFile{Data: []byte(strings.Replace(p.template, "@", mapping, 1))}
	}
	env := &Env{File: "/azure-pipelines.yml", System: SystemVariables("refs/heads/main", ""), Repository: &Repository{Files: files}}
	_, err := Expand([]byte(strings.Replace(p.pipeline, "@", mapping, 1)), env)
	return err
}

// refusedAt reports whether the error refuses value: names it in quotes, as
// "Unexpected value 'v'" and "Expected a Boolean value. Actual value: 'v'" do.
func refusedAt(err error, value string) bool {
	return err != nil && strings.Contains(err.Error(), "'"+value+"'")
}

// TestSchemaPlaces: each place expands with its base, and refuses a key it
// doesn't know, so a unit put there is read there.
func TestSchemaPlaces(t *testing.T) {
	for at, p := range places {
		if _, ok := noBase[at]; !ok {
			if err := expandAt(p, p.base); err != nil {
				t.Errorf("%s: the base doesn't expand: %v", at, err)
			}
		}
		if _, ok := anyKey[at]; !ok {
			if err := expandAt(p, append(slices.Clone(p.base), "zzUnknown: x")); !refusedAt(err, "zzUnknown") {
				t.Errorf("%s: an unknown key isn't refused: %v", at, err)
			}
		}
	}
}

// bodies are the keys of which a pipeline or a template has one.
var bodies = []string{"steps", "jobs", "stages", "extends", "phases"}

var unitRE = regexp.MustCompile(`^enum (\w+) = (.*)$|^(key|enum) ([^.\s]+)\.([^.\s]+)(?: = (.*))?$`)

// TestSchema: azplint takes every key and value of the server's schema in
// its place (internal/schema). One the server adds fails here by name, in
// the weekly pull request that updates units.txt.
func TestSchema(t *testing.T) {
	for _, u := range schema.Known() {
		if strings.HasPrefix(u, "deprecated ") {
			continue // internal/lint checks them
		}
		m := unitRE.FindStringSubmatch(u)
		if m == nil {
			t.Errorf("%s: a unit TestSchema doesn't read", u)
			continue
		}
		if why, ok := differences[u]; ok {
			t.Logf("%s: not taken: %s", u, why)
			continue
		}
		kind, at, key, value := m[3], m[4], m[5], m[6]
		if m[1] != "" { // a value of a definition
			d, ok := definitions[m[1]]
			if !ok {
				t.Errorf("%s: no key for %s: add one to definitions", u, m[1])
				continue
			}
			kind, at, key, value = "enum", d[0], d[1], m[2]
		}
		p, ok := places[at]
		if !ok {
			t.Errorf("%s: no place for %s: add it to places", u, at)
			continue
		}
		// A key may need a value of a kind: it is refused if refused with
		// each; it is unknown with any.
		vs, bad := []string{"x", "{}", "[]"}, key
		if kind == "enum" {
			vs, bad = []string{value}, value
		}
		// A body takes the place of the base's, as a pipeline has one.
		same := []string{key}
		if slices.Contains(bodies, key) {
			same = bodies
		}
		i := slices.IndexFunc(p.base, func(e string) bool {
			name, _, _ := strings.Cut(e, ":")
			return slices.Contains(same, name)
		})
		if i >= 0 && kind == "key" && strings.HasPrefix(p.base[i], key+":") {
			continue // the base has it
		}
		var err error
		for _, v := range vs {
			entries := slices.Clone(p.base)
			if i >= 0 {
				entries[i] = key + ": " + v
			} else {
				entries = append(entries, key+": "+v)
			}
			if err = expandAt(p, entries); !refusedAt(err, bad) {
				break
			}
		}
		if refusedAt(err, bad) {
			t.Errorf("%s: refused: %v", u, err)
		}
	}
}
