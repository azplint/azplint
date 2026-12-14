package template

import (
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// The checks the server makes of a pipeline once it is expanded.

var identifierRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// checkSteps checks the steps of the job named job. Errors in values come
// first and alone.
func (env *Env) checkSteps(job string, steps []*yaml.Node) error {
	var errs errList
	for _, step := range steps {
		errs.add(env.checkStepValues(step))
	}
	if len(errs) > 0 {
		return errs.limited().err()
	}

	names := keySet{}
	var checkouts []*yaml.Node
	for _, step := range steps {
		if strings.EqualFold(text(step, "enabled"), "false") {
			continue
		}
		name := text(step, "name")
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
		if text(step, "task") == checkoutTask {
			checkouts = append(checkouts, step)
		}
	}
	for _, step := range checkouts {
		errs.add(checkRepository(text(child(step, "inputs"), "repository")))
	}
	return errs.err()
}

// checkStepValues checks the values of a step that must be integers.
func (env *Env) checkStepValues(step *yaml.Node) error {
	var errs errList
	for i := 0; i+1 < len(step.Content); i += 2 {
		switch value := step.Content[i+1]; step.Content[i].Value {
		case "retryCountOnTaskFailure", "timeoutInMinutes":
			if _, err := strconv.ParseInt(value.Value, 10, 32); err != nil {
				errs.add(env.errorf(value, "Expected an integer value. Actual value: '%s'", value.Value))
			}
		}
	}
	return errs.err()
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
func checkRepository(name string) error {
	if strings.EqualFold(name, "self") || strings.EqualFold(name, "none") || strings.Contains(name, "://") {
		return nil
	}
	return serverErrorf("Checkout of repository '%s' is not supported. Only 'self', 'none', or a repository alias are supported.", name)
}
