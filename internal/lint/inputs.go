package lint

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/tasks"
)

// The rules on the inputs of a task, against its definition:
//
//   - unknown-input: an input the task doesn't declare, by name or alias,
//     in any case. The agent passes a task only the inputs it declares, for
//     every kind of task (agent runs 862-864), so a misspelt input never
//     reaches it, and the task runs with its default instead. The server
//     doesn't check inputs when it expands.
//   - input-type: a boolean or int input whose value can't be one.
//   - unknown-option: a pick list or radio whose value isn't one of its
//     options.
//
// The definitions are the organization's with --org, else those built into
// azplint. A task can gain inputs within a major version (about 17 a year
// over the built-in tasks), so a finding against the built-in ones is a
// warning only: a pipeline mustn't fail because azplint is older than a task.

// inputs checks the inputs of a step that is a task. where names the step.
func (l *linter) inputs(step *yaml.Node, where string) {
	_, inputs := pair(step, "inputs")
	task, def := l.task(step)
	if def == nil || inputs == nil || inputs.Kind != yaml.MappingNode {
		return
	}
	switch def.ID {
	case tasks.CheckoutID, tasks.DownloadID, tasks.PublishID:
		return // the server writes their inputs
	}
	source := "from the tasks built into azplint; if the task has changed since, lint with --org"
	if l.sure {
		source = "from the organization's tasks"
	}
	checked := fmt.Sprintf("(%s@%d, %s.)", def.Name, def.Major, source)
	// The list may be older than the task: before a finding, it is asked
	// for again, once.
	refreshed := func() bool {
		if !l.tasks.Refresh() {
			return false
		}
		_, fresh := l.task(step)
		if fresh != nil {
			def = fresh
		}
		return fresh != nil
	}
	for i := 0; i+1 < len(inputs.Content); i += 2 {
		key, value := inputs.Content[i], inputs.Content[i+1]
		in := declared(def, key.Value)
		if in == nil && refreshed() {
			in = declared(def, key.Value)
		}
		if in == nil {
			msg := withSuggestion(fmt.Sprintf("%s has no input '%s'", task.Value, key.Value), key.Value, inputNames(def))
			l.add(key, Finding{Rule: "unknown-input", Severity: severity(l.sure), Where: where,
				Message: msg + " The agent never passes it to the task. " + checked})
			continue
		}
		rule, certain, msg := checkValue(def, in, value)
		if rule != "" && refreshed() {
			if in = declared(def, key.Value); in == nil {
				continue // gone from the task since
			}
			rule, certain, msg = checkValue(def, in, value)
		}
		if rule != "" {
			l.add(value, Finding{Rule: rule, Severity: severity(certain && l.sure), Where: where,
				Message: fmt.Sprintf("%s input '%s' %s %s", task.Value, key.Value, msg, checked)})
		}
	}
}

func severity(certain bool) Severity {
	if certain {
		return Error
	}
	return Warning
}

// declared returns the input a step names, by its name or an alias, in any
// case, or nil if the task has none of that name.
func declared(def *tasks.Version, name string) *tasks.Input {
	for i, in := range def.Inputs {
		if strings.EqualFold(in.Name, name) || hasFold(in.Aliases, name) {
			return &def.Inputs[i]
		}
	}
	return nil
}

// inputNames are the names and aliases of a task's inputs, in the order the
// definition declares them.
func inputNames(def *tasks.Version) []string {
	var names []string
	for _, in := range def.Inputs {
		names = append(append(names, in.Name), in.Aliases...)
	}
	return names
}

// looseOptions are the inputs, "task.input" in lower case, whose options the
// task doesn't hold to. appType of AzureFunctionApp and AzureWebApp:
// taskparameters.ts takes it as free text and only looks for "Linux" in it,
// so workflowapp, as Microsoft's documentation writes it for Logic Apps
// Standard, deploys as a Windows app.
var looseOptions = map[string]bool{
	"azurefunctionapp.apptype": true,
	"azurewebapp.apptype":      true,
}

// javaVersion is a JDK version as jdkVersionOption takes it beyond its
// options: java-common's findJavaHome drops a leading "1." and looks for
// JAVA_HOME_<major>_<arch>, so 17 works as 1.17 does.
var javaVersion = regexp.MustCompile(`^(1\.)?[0-9]+(\.[0-9]+)*$`)

// checkValue checks the value of an input that is a boolean, an int, or a
// fixed list of options: input-type for the first two, unknown-option for
// the last. certain is whether the value never does what it says, for any
// task. msg follows "Task input 'name'". A value that isn't a plain string,
// is empty, or has a macro or an expression in it is known only when the
// pipeline runs, and isn't checked.
//
// Who reads a boolean decides what it means (agent run 871): the Node task
// library takes only true, in any case; the PowerShell one takes 1 too. yes,
// y and on are true for neither, nor for the tasks that parse booleans
// themselves.
func checkValue(def *tasks.Version, in *tasks.Input, value *yaml.Node) (rule string, certain bool, msg string) {
	if value.Kind != yaml.ScalarNode {
		return "", false, ""
	}
	v := strings.TrimSpace(value.Value)
	if v == "" || strings.Contains(v, "$(") || strings.Contains(v, "$[") || strings.Contains(v, "${{") {
		return "", false, ""
	}
	switch {
	case in.Type == "boolean":
		r := runner(def.Handlers)
		switch strings.ToLower(v) {
		case "true", "false":
			return "", false, ""
		case "yes", "y", "on":
			// How an agent plugin or a server task reads it isn't known.
			return "input-type", r != "", fmt.Sprintf("is a boolean, and '%s' is never true: the task reads it as false, or fails. Write true.", v)
		case "1":
			if r == "node" {
				return "input-type", true, "is a boolean, and '1' is false: the task runs on Node, which reads only 'true' as true. Write true."
			}
			return "input-type", false, "is a boolean, and '1' is true for some runners (PowerShell on Windows, agent plugins) and false for others (Node). Write true."
		}
		return "input-type", false, fmt.Sprintf("is a boolean, and '%s' is neither true nor false: the task libraries read it as false, and a task that parses it itself may fail. Write true or false.", v)
	case in.Type == "int":
		if _, err := strconv.ParseInt(v, 10, 64); err == nil {
			return "", false, ""
		}
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			return "input-type", false, fmt.Sprintf("is an int, and '%s' is not a whole number: what the task makes of it is its own. Write a whole number.", v)
		}
		return "input-type", true, fmt.Sprintf("is an int, and '%s' is not a number: the task ignores it and keeps its default, or fails.", v)
	case len(in.Options) > 0:
		if looseOptions[strings.ToLower(def.Name+"."+in.Name)] ||
			(strings.EqualFold(in.Name, "jdkVersion") || strings.EqualFold(in.Name, "jdkVersionOption")) && javaVersion.MatchString(v) {
			return "", false, ""
		}
		if hasFold(in.Options, v) {
			return "", false, ""
		}
		msg = withSuggestion(fmt.Sprintf("has no option '%s'", v), v, in.Options)
		// Not certain: some tasks take values their options don't list
		// (KubernetesManifest renderType: helm2).
		return "unknown-option", false, msg + fmt.Sprintf(" Its options are %s. The task may fail, or silently do something else; a few tasks take values they don't list.", strings.Join(in.Options, ", "))
	}
	return "", false, ""
}

// runner tells from a task's handlers who reads its booleans: "node" if only
// Node runs it, "ps" if PowerShell may, "" if something else may (an agent
// plugin, a process) or nothing is known.
func runner(handlers []string) string {
	node, ps := false, false
	for _, h := range handlers {
		switch {
		case strings.HasPrefix(h, "Node"):
			node = true
		case strings.HasPrefix(h, "PowerShell"):
			ps = true
		default:
			return ""
		}
	}
	switch {
	case ps:
		return "ps"
	case node:
		return "node"
	}
	return ""
}

// withSuggestion ends msg with the candidate closest to name, if one is
// close: "; did you mean 'x'?", else with a full stop.
func withSuggestion(msg, name string, candidates []string) string {
	if s := suggest(name, candidates); s != "" {
		return msg + fmt.Sprintf("; did you mean '%s'?", s)
	}
	return msg + "."
}

// suggest returns the candidate closest to name, if one is close: at an edit
// distance of at most a third of the name, in any case. Of two as close, the
// first wins.
func suggest(name string, candidates []string) string {
	lower := strings.ToLower(name)
	best, bestDist := "", len(lower)/3+1
	for _, c := range candidates {
		if d := editDistance(lower, strings.ToLower(c)); d < bestDist {
			best, bestDist = c, d
		}
	}
	return best
}

// editDistance is the Damerau-Levenshtein distance of two strings (the
// optimal string alignment one), by bytes: a swap of neighbours counts as one
// edit.
func editDistance(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}
