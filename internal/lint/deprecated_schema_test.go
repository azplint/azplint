package lint

import (
	"slices"
	"strings"
	"testing"

	"github.com/azplint/azplint/internal/schema"
)

// schemaDeprecated are the messages of the forms the server's schema marks
// deprecated, with the message the rule deprecated gives for them.
var schemaDeprecated = map[string]string{
	"This option is deprecated, use `jobs` instead":                                               msgUseJobs,
	"This option is deprecated, use `job` (inside `jobs`) instead":                                msgUseJob,
	"This option is deprecated, use pool instead":                                                 msgUsePool,
	"This option is deprecated, use `pool` under `jobs` instead":                                  msgUsePool, // the queue of a phase
	"This option is deprecated, use pool:server instead":                                          msgUsePoolServer,
	"This option is deprecated, use `publish` instead":                                            msgUsePublish,
	"This location is deprecated, `checkoutOptions` should be a peer of the `repository` keyword": msgCheckoutPeer,
}

// deprecatedForms are files that use a deprecated form of the schema, by its
// place there.
var deprecatedForms = map[string]string{
	"phases":              "phases:\n- phase: a\n  steps: [{script: x}]\n",
	"phase":               "phases:\n- phase: a\n  steps: [{script: x}]\n",
	"pipeline":            "phases:\n- phase: a\n  steps: [{script: x}]\n",
	"phaseQueueTarget":    "phases:\n- phase: a\n  queue: q\n  steps: [{script: x}]\n",
	"phase{phase}.queue":  "phases:\n- phase: a\n  queue: q\n  steps: [{script: x}]\n",
	"phase{phase}.server": "phases:\n- phase: a\n  server: true\n  steps: [{script: x}]\n",
	"jobsTemplate.phases": "phases:\n- phase: a\n  steps: [{script: x}]\n",
	"repositoryResource{repository}.checkoutOptions": "resources:\n  repositories:\n  - repository: r\n    type: git\n    name: r\n    checkoutOptions: {clean: true}\nsteps: [{script: x}]\n",
	"step{upload}.upload":                            "steps:\n- upload: x\n",
}

// deprecatedRoot are the forms of the root, in each of its places
// (pipeline, pipelinePR, ...).
var deprecatedRoot = map[string]string{
	"phases": "phases:\n- phase: a\n  steps: [{script: x}]\n",
	"queue":  "queue: q\nsteps: [{script: x}]\n",
	"server": "server: true\nsteps: [{script: x}]\n",
}

// TestSchemaDeprecated: the rule deprecated reports every form the server's
// schema marks deprecated (internal/schema); one the server adds fails here.
func TestSchemaDeprecated(t *testing.T) {
	for _, u := range schema.Known() {
		rest, ok := strings.CutPrefix(u, "deprecated ")
		if !ok {
			continue
		}
		at, msg, _ := strings.Cut(rest, ": ")
		want, ok := schemaDeprecated[msg]
		if !ok {
			t.Errorf("%s: a message the rule deprecated doesn't know", u)
			continue
		}
		src, ok := deprecatedForms[at]
		if place, key, cut := strings.Cut(at, "."); !ok && cut && strings.HasPrefix(place, "pipeline") {
			src, ok = deprecatedRoot[key]
		}
		if !ok {
			t.Errorf("%s: no file that uses it: add one to deprecatedForms", u)
			continue
		}
		sources := map[string][]byte{"/azure-pipelines.yml": []byte(src)}
		l := &linter{opts: Options{Sources: sources}, sources: readSources(sources)}
		l.deprecated()
		if !slices.ContainsFunc(l.findings, func(f Finding) bool { return f.Message == want }) {
			t.Errorf("%s: not reported in\n%s", u, src)
		}
	}
}
