package template

import (
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
	"github.com/azplint/azplint/internal/tasks"
)

// The checks the server makes of a pipeline once it is expanded.

var (
	identifierRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	taskRE       = regexp.MustCompile(`^[^@]+@[0-9]+(\.[0-9]+\.[0-9]+)?$`)
)

// checkValues checks the values of steps that must be integers, and the form
// of their tasks. The server goes on only if there are no such errors.
func (env *Env) checkValues(steps []*yaml.Node) errList {
	var errs errList
	for _, step := range steps {
		for i := 0; i+1 < len(step.Content); i += 2 {
			value := step.Content[i+1]
			switch step.Content[i].Value {
			case "task":
				if !taskRE.MatchString(value.Value) || !versionFits(value.Value) {
					errs.add(env.errorf(value, "Task reference must be in the format <NAME>@<MAJOR_VERSION> or <NAME>@<MAJOR_VERSION.MINOR_VERSION.PATCH_VERSION>. For example MyTask@2 or MyTask@2.3.1. The following task reference format is invalid: '%s'", value.Value))
				}
			case "retryCountOnTaskFailure", "timeoutInMinutes":
				if _, err := strconv.ParseInt(value.Value, 10, 32); err != nil {
					errs.add(env.errorf(value, "Expected an integer value. Actual value: '%s'", value.Value))
				}
			}
		}
	}
	return errs
}

// versionFits reports whether the numbers in the version of a task fit in an
// Int32.
func versionFits(task string) bool {
	_, version, _ := strings.Cut(task, "@")
	for part := range strings.SplitSeq(version, ".") {
		if _, err := strconv.ParseInt(part, 10, 32); err != nil {
			return false
		}
	}
	return true
}

// checkSteps checks the tasks, conditions, names and repositories of the steps
// of the job named job.
func (env *Env) checkSteps(job string, steps []*yaml.Node) error {
	var errs, repositoryErrs errList // the server lists repositories last
	names := keySet{}
	for _, step := range steps {
		if strings.EqualFold(text(step, "enabled"), "false") {
			continue
		}
		name := text(step, "name")
		task, err := findTask(text(step, "task"), job, name)
		if err == nil && !task.Agent {
			// The server gives the full version, which changes with its releases.
			errs.add(serverErrorf("Job %s: Step %s references task '%s' at version '%d' which is not valid for the given job target.", job, name, task.Name, task.Major))
			continue // nothing else of the step is checked
		}
		if err != nil && env.WarnTask == nil {
			errs.add(err)
			continue
		}
		if err != nil {
			env.WarnTask(err)
		}

		if condition := text(step, "condition"); condition != "" {
			if err := checkCondition(condition); err != nil {
				errs.add(serverErrorf("Job %s: Step %s specifies condition %s which is not valid. Reason: %v", job, name, condition, err))
			}
		}
		if name != "" && !identifierRE.MatchString(name) {
			errs.add(serverErrorf("Job %s: Step %s has an invalid name. Valid names may only contain alphanumeric characters and '_' and may not start with a number.", job, name))
			continue // its repository isn't checked
		}
		if name != "" && !names.add(name) {
			errs.add(serverErrorf("Job %s: The step name %s appears more than once. Step names must be unique within a job.", job, name))
		}
		if task.ID == tasks.CheckoutID {
			repositoryErrs.add(checkRepository(child(step, "inputs")))
		}
	}
	errs.add(repositoryErrs.err())
	return errs.err()
}

// findTask finds the task a step asks for. The server knows major versions
// only: no task has the version 2.0.0.
func findTask(task, job, step string) (tasks.Version, error) {
	name, version, _ := strings.Cut(task, "@")
	versions := tasks.Builtin().Versions(name)
	if len(versions) == 0 || strings.Contains(version, ".") {
		return tasks.Version{}, serverErrorf("A task is missing. The pipeline references a task called '%s'. This usually indicates the task isn't installed, and you may be able to install it from the Marketplace: https://marketplace.visualstudio.com. (Task version %s, job '%s', step '%s'.)", name, version, job, step)
	}
	major, _ := strconv.Atoi(version) // checkValues has checked it
	for _, v := range versions {
		if v.Major == major {
			return v, nil
		}
	}
	return tasks.Version{}, serverErrorf("A task is missing. The pipeline references a task called '%s' with version '%s'. This indicates that the specific task version can not be found. (job '%s', step '%s'.)", name, version, job, step)
}

// checkCondition checks the condition of a step. Any name is right in it.
func checkCondition(condition string) error {
	if strings.TrimSpace(condition) == "" {
		// The server names a space, whatever the whitespace is.
		return &expr.ParseError{Err: expr.ErrUnrecognizedValue, Token: " ", Pos: 1, Expr: condition}
	}
	_, err := expr.Parse(condition, expr.ParseOptions{SyntaxOnly: true})
	return err
}

// checkRepository checks the repository of a checkout: self, none, or one
// given in place, such as git://project/repository.
func checkRepository(inputs *yaml.Node) error {
	if inputs == nil {
		return nil
	}
	for i := 0; i+1 < len(inputs.Content); i += 2 {
		if !strings.EqualFold(inputs.Content[i].Value, "repository") {
			continue
		}
		name := inputs.Content[i+1].Value
		if !strings.EqualFold(name, "self") && !strings.EqualFold(name, "none") && !strings.Contains(name, "://") {
			return serverErrorf("Checkout of repository '%s' is not supported. Only 'self', 'none', or a repository alias are supported.", name)
		}
	}
	return nil
}
