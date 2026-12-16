package template

import (
	"errors"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The triggers of a pipeline: trigger, pr and schedules. None of them can hold
// an expression, but a string literal.

// readTrigger reads trigger: none, which becomes "enabled: false", a list of
// branches to include, or a mapping.
func (env *Env) readTrigger(n *yaml.Node) (*yaml.Node, error) {
	return env.readTriggerOf(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "batch":
			return env.readBoolean(value)
		case "branches", "paths", "tags":
			return env.readFilter(value)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

// readPR reads pr, as readTrigger reads trigger.
func (env *Env) readPR(n *yaml.Node) (*yaml.Node, error) {
	return env.readTriggerOf(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "autoCancel", "drafts":
			return env.readBoolean(value)
		case "branches", "paths":
			return env.readFilter(value)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
}

// readTriggerOf reads a trigger whose mapping has the keys property reads.
func (env *Env) readTriggerOf(n *yaml.Node, property readPair) (*yaml.Node, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		if _, err := env.readEnum(n, "none"); err != nil {
			return nil, err
		}
		return pair("enabled", plain("false")), nil
	case yaml.SequenceNode:
		branches, err := env.readBranches(n)
		return pair("branches", branches), err
	}
	return env.readMapping(n, property)
}

// readFilter reads the branches, paths or tags to include and to exclude.
func (env *Env) readFilter(n *yaml.Node) (*yaml.Node, error) {
	return env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		if key.Value != "include" && key.Value != "exclude" {
			return nil, env.errorf(key, msgUnexpectedValue, key.Value)
		}
		return env.readTextList(value, false)
	})
}

// readSchedules reads schedules: a list of times, each with the branches it
// runs.
func (env *Env) readSchedules(n *yaml.Node) (*yaml.Node, error) {
	kinds := map[string]readPair{"cron": func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "cron":
			return env.readText(value, true)
		case "displayName":
			return env.readText(value, false)
		case "branches":
			return env.readFilter(value)
		case "always", "batch":
			return env.readBoolean(value)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	}}
	return env.readList(n, func(item *yaml.Node) (*yaml.Node, error) { return env.readFirstKey(item, kinds) })
}

// checkSchedules checks each schedule once the pipeline is read: its cron
// line, then its branches.
func (env *Env) checkSchedules(schedules *yaml.Node) errList {
	var errs errList
	for _, s := range schedules.Content {
		cron := text(s, "cron")
		switch err := checkCron(cron); {
		case err == errCronSyntax:
			errs.add(env.errorf(s, "Error while validating cron input. Improperly formed cron syntax: '%s'.", cron))
			continue
		case err != nil: // the server gives it no place
			errs.add(err)
			continue
		}
		branches := child(s, "branches")
		if len(items(child(branches, "include"))) == 0 && len(items(child(branches, "exclude"))) == 0 {
			errs.add(env.errorf(s, "Invalid Schedule schema, schedule does not have usable branch filters."))
		}
	}
	return errs
}

// cronFields are the five fields of a cron line: their range, and the names
// they take. A name is any start of one, in any case: F, mo, Ju, January
// (dfz_cron_day_one_letter, dfz_cron_day_ambiguous, dfz_cron_month_full).
var cronFields = []struct {
	min, max int
	names    []string
}{
	{0, 59, nil},
	{0, 23, nil},
	{1, 31, nil},
	{1, 12, []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}},
	{0, 6, []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}},
}

// errCronSyntax is checkCron's error for a line that isn't cron.
var errCronSyntax = errors.New("improperly formed cron syntax")

// errInt32 is checkCron's error for a number beyond an Int32. It has no place.
var errInt32 = serverErrorf("Value was either too large or too small for an Int32.")

// cronNumber reads a number of a cron line. One beyond an Int32 is an error of
// its own (cov_cron_step_big, dfz_cron_value_big, dfz_cron_range_big).
func cronNumber(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 32)
	if errors.Is(err, strconv.ErrRange) {
		return 0, errInt32
	}
	return n, err
}

// checkCron checks a cron line: five fields, each a list of *, a value or a
// range, with a step after a slash if any. A step is any integer
// (cov_cron_step_zero, cov_cron_step_negative, cov_cron_step_plus).
func checkCron(s string) error {
	fields := strings.Fields(s)
	if len(fields) != len(cronFields) {
		return errCronSyntax
	}
	for i, field := range fields {
		spec := cronFields[i]
		// value checks that v is a value of the field: a number in its range,
		// without a plus, or one of its names.
		value := func(v string) error {
			n, err := cronNumber(v)
			if err == errInt32 {
				return err
			}
			if err == nil {
				if n < int64(spec.min) || n > int64(spec.max) || v[0] == '+' {
					return errCronSyntax
				}
				return nil
			}
			for _, name := range spec.names {
				if v != "" && len(v) <= len(name) && strings.EqualFold(v, name[:len(v)]) {
					return nil
				}
			}
			return errCronSyntax
		}
		for item := range strings.SplitSeq(field, ",") {
			base, step, hasStep := strings.Cut(item, "/")
			if hasStep {
				if _, err := cronNumber(step); err == errInt32 {
					return err
				} else if err != nil {
					return errCronSyntax
				}
			}
			if base == "*" {
				continue
			}
			low, high, isRange := strings.Cut(base, "-")
			if err := value(low); err != nil {
				return err
			}
			if isRange {
				if err := value(high); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
