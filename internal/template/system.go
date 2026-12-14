package template

import (
	"path"
	"slices"
	"strings"

	"github.com/azplint/azplint/internal/expr"
)

// SystemVariables returns the variables that the server defines before it
// expands a pipeline, as far as they are the same in every organization, for a
// run started by hand on a branch, such as refs/heads/main, at a commit.
func SystemVariables(branch, commit string) map[string]string {
	return map[string]string{
		"system":                                   "build",
		"system.hosttype":                          "build",
		"system.servertype":                        "Hosted",
		"system.culture":                           "en-US",
		"system.pullRequest.isFork":                "False",
		"system.jobParallelismTag":                 "Private",
		"system.enableAccessToken":                 "SecretVariable",
		"build.definitionFolderPath":               `\`,
		"build.sourceVersion":                      commit,
		"build.sourceBranch":                       branch,
		"build.sourceBranchName":                   path.Base(branch),
		"build.reason":                             "Manual",
		"build.dependencyScanningInjectionEnabled": "false",
		"build.advancedSecurityEnabled":            "false",
	}
}

// otherSystemVariables are the variables the server defines whose values depend
// on the organization or the run.
var otherSystemVariables = []string{
	"system.collectionId", "system.collectionUri", "system.teamFoundationCollectionUri", "system.taskDefinitionsUri",
	"system.teamProject", "system.teamProjectId", "system.definitionId", "system.pipelineStartTime",
	"build.definitionName", "build.definitionVersion",
	"build.repository.id", "build.repository.name", "build.repository.uri",
	"build.queuedBy", "build.queuedById", "build.requestedFor", "build.requestedForId", "build.requestedForEmail",
}

// newVariables returns the variables a file starts with. Reading one whose
// value azplint can't know is a NotImplementedError.
func newVariables(system map[string]string) *expr.Object {
	vars := expr.NewVariables()
	for name, value := range system {
		vars.Set(name, expr.Str(value))
	}
	vars.OnMissing(func(name string) error {
		if isOtherSystemVariable(name) {
			return notImplemented("the value of variables['" + name + "'], which depends on the organization or the run")
		}
		return nil
	})
	return vars
}

func isOtherSystemVariable(name string) bool {
	return slices.ContainsFunc(otherSystemVariables, func(other string) bool { return strings.EqualFold(other, name) })
}
