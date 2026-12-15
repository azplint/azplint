package template

import (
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
		if err := env.notLiteral(n); err != nil {
			return nil, err
		}
		if n.Value != "none" {
			return nil, env.errorf(n, msgUnexpectedValue, n.Value)
		}
		out := mappingNode()
		add(out, plain("enabled"), plain("false"))
		return out, nil
	case yaml.SequenceNode:
		branches, err := env.readTextList(n, false)
		include := mappingNode()
		add(include, plain("include"), branches)
		out := mappingNode()
		add(out, plain("branches"), include)
		return out, err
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
		if cron := text(s, "cron"); !validCron(cron) {
			errs.add(env.errorf(s, "Error while validating cron input. Improperly formed cron syntax: '%s'.", cron))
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
// they take.
var cronFields = []struct {
	min, max int
	names    []string
}{
	{0, 59, nil},
	{0, 23, nil},
	{1, 31, nil},
	{1, 12, []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}},
	{0, 6, []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}},
}

// validCron checks a cron line: five fields, each a list of *, a value or a
// range, with a step after a slash if any.
func validCron(s string) bool {
	fields := strings.Fields(s)
	if len(fields) != len(cronFields) {
		return false
	}
	for i, field := range fields {
		spec := cronFields[i]
		value := func(v string) bool {
			if n, err := strconv.Atoi(v); err == nil {
				return n >= spec.min && n <= spec.max && v[0] != '+'
			}
			for _, name := range spec.names {
				if strings.EqualFold(v, name) {
					return true
				}
			}
			return false
		}
		for item := range strings.SplitSeq(field, ",") {
			base, step, hasStep := strings.Cut(item, "/")
			if hasStep {
				if n, err := strconv.Atoi(step); err != nil || n < 1 || step[0] == '+' {
					return false
				}
			}
			if base == "*" {
				continue
			}
			low, high, isRange := strings.Cut(base, "-")
			if !value(low) || isRange && !value(high) {
				return false
			}
		}
	}
	return true
}
