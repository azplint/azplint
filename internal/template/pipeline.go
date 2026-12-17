// Package template expands a pipeline file into the pipeline the server runs.
package template

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
	"github.com/azplint/azplint/internal/yamlout"
)

// Expand reads the YAML of a pipeline file and expands it as the server does.
// The server first checks the whole file, with each expression standing for
// any value. Only if it finds no error does it evaluate the expressions. A
// syntax error is a *YAMLError; a second document is an error the server lists
// after those of the first.
func Expand(data []byte, env *Env) (*yaml.Node, error) {
	root, secondDocument, err := decodeFile(data)
	switch {
	case err == io.EOF: // the server is left with nothing
		return nil, errors.Join(&Error{File: env.File, Err: errNoDocument}, &Error{Err: errObjectReference})
	case err != nil:
		return nil, err
	}
	return env.expandPipeline(root, data, secondDocument)
}

// markPlain marks the plain scalars that span lines, which yaml.v3 doesn't
// tell from computed ones (yamlout.PlainSource).
func markPlain(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.Style == 0 && strings.Contains(n.Value, "\n") {
		n.Style = yamlout.PlainSource
	}
	for _, c := range n.Content {
		markPlain(c)
	}
}

// expandPipeline expands the root of a pipeline file, whose text is data, and
// returns the pipeline as the server writes it.
func (env *Env) expandPipeline(root *yaml.Node, data []byte, secondDocument bool) (*yaml.Node, error) {
	env.shared = nil // a new pipeline: start makes what its files share
	env.start()
	env.shared.data[env.File] = data
	if env.shared.recordDepths(root, 0)+depthMargin > maxDepth {
		return nil, notImplemented("a file nested close to the server's limit of object depth")
	}
	// withSecond adds the error of a second document, which the server lists
	// after those of the first.
	withSecond := func(err error) error {
		if !secondDocument {
			return err
		}
		return errors.Join(err, env.fileError(env.File, errStreamEnd))
	}
	before := *env
	before.before = true
	if readerFailure(root, nil) != nil {
		var read errList
		if root.Kind == yaml.MappingNode { // readRoot reads a mapping only
			_, read = before.readRoot(root)
		}
		if err := readerFailed(root, read, env.File, &Error{Err: errObjectReference}); err != nil {
			return nil, err
		}
	}
	if hasExpression(root) {
		return nil, withSecond(env.notAllowed(root))
	}
	if err := env.expectMapping(root); err != nil {
		return nil, withSecond(err)
	}
	env.addRepositories(child(root, "resources"), false)
	if _, errs := before.readRoot(root); len(errs) > 0 || secondDocument {
		slices.SortStableFunc(errs, comparePlaces)
		if secondDocument { // after the errors of the first, if there is room
			errs.add(env.fileError(env.File, errStreamEnd))
		}
		return nil, firstErrors(errs)
	}
	if err := env.setParameters(child(root, "parameters")); err != nil {
		return nil, env.earlierErrors(root, err)
	}
	if err := env.webhookParameters(root); err != nil {
		return nil, err
	}
	// Repositories without expressions are checked before anything is
	// evaluated.
	res := child(root, "resources")
	early := res != nil && !hasExpressionIn(res) && earlyRepositories(root)
	if early {
		if err := env.checkRepositories(res); err != nil {
			return nil, err
		}
	}
	p, errs := env.readRoot(root)
	if len(errs) > 0 {
		return nil, firstErrors(errs)
	}
	p.repositoriesChecked = early
	return env.finish(p)
}

// earlyRepositories reports whether the repositories of resources are checked
// before anything is evaluated: resources before extends, if any, and every
// item a repository.
func earlyRepositories(root *yaml.Node) bool {
	k := keys(root)
	if e := slices.Index(k, "extends"); e >= 0 && e < slices.Index(k, "resources") {
		return false
	}
	return !slices.ContainsFunc(items(child(child(root, "resources"), "repositories")), func(r *yaml.Node) bool {
		return r.Kind != yaml.MappingNode || len(r.Content) == 0 || r.Content[0].Value != "repository"
	})
}

// earlierErrors returns the errors of the sections before the parameters, or if
// there are none err, the error of the parameters.
func (env *Env) earlierErrors(root *yaml.Node, err error) error {
	var errs errList
	errs.add(err)
	_, missing := errors.AsType[*NotImplementedError](err)
	i := slices.Index(keys(root), "parameters")
	if missing || i < 0 {
		return firstErrors(errs)
	}
	env.values["parameters"] = expr.ObjectOf(expr.NewObjectIgnoreCase()) // any name is null
	earlier := *root
	earlier.Content = root.Content[:2*i]
	if _, found := env.readRoot(&earlier); len(found) > 0 {
		errs = found
	}
	return firstErrors(errs)
}

// firstErrors returns the errors the server shows. If azplint doesn't support
// something, that is the only one: the others may not be the server's.
func firstErrors(errs errList) error {
	if missing, ok := errors.AsType[*NotImplementedError](errs.err()); ok {
		return missing
	}
	return errs.limited().err()
}

// pipeline is what the root of a file gives.
type pipeline struct {
	out       *yaml.Node
	body      string     // steps, jobs or stages: what the keys so far run
	job       *yaml.Node // the job that root steps go into
	stages    *yaml.Node // the stages that root jobs or stages give
	variables *yaml.Node // nil if none
	extends   *yaml.Node // the value of extends, nil if none
	target    *yaml.Node // what a root queue or server gives the root job
	// repositoriesChecked: they were checked before anything was evaluated.
	repositoriesChecked bool
	schedules           *yaml.Node // nil if none
}

// bodyKeys are the root keys that say what a pipeline runs. A file has one.
var bodyKeys = []string{"steps", "jobs", "stages", "extends", "phases"}

// targetKeys are the root keys of which a queue or a server, the old forms of
// a pool, can't be with any other.
var targetKeys = []string{"queue", "server", "pool", "container", "services", "strategy", "workspace"}

// rootJobKeys are the properties of the job that root steps go into. With one
// of them, the pipeline runs that job, also without steps.
var rootJobKeys = []string{"container", "continueOnError", "services", "strategy", "workspace", "queue", "server"}

func (env *Env) readRoot(root *yaml.Node) (pipeline, errList) {
	p := pipeline{out: mappingNode(), job: mappingNode()}
	add(p.job, plain("job"), plain("Job"))
	seen := keySet{}
	var errs errList
	targetMet := false // a key of those a queue or a server can't be with
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if hasExpression(key) {
			errs.add(env.notAllowed(key))
			continue
		}
		if !seen.add(key.Value) {
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
			continue
		}
		if slices.Contains(targetKeys, key.Value) {
			isTarget := key.Value == "queue" || key.Value == "server"
			if targetMet && (isTarget || p.target != nil) {
				errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
				continue
			}
			targetMet = true
		}
		switch {
		case slices.Contains(bodyKeys, key.Value):
			if p.body != "" && (p.body != "steps" || key.Value != "steps") {
				errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
				continue
			}
			p.body = key.Value
		case slices.Contains(rootJobKeys, key.Value):
			if p.body != "" && p.body != "steps" {
				errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
				continue
			}
			p.body = "steps"
		}
		switch key.Value {
		case "trigger":
			trigger, found := env.readLiteral(value, (*Env).readTrigger)
			errs.add(found.err())
			add(p.out, copied(key), trigger)
		case "pr":
			pr, found := env.readLiteral(value, (*Env).readPR)
			errs.add(found.err())
			add(p.out, copied(key), pr)
		case "schedules":
			schedules, found := env.readLiteral(value, (*Env).readSchedules)
			errs.add(found.err())
			p.schedules = schedules
			add(p.out, copied(key), schedules)
		case "parameters":
			errs = append(errs, env.checkParameters(value)...)
			add(p.out, copied(key), value) // as they are written
		case "name":
			name, found := env.readSection(value, func(n *yaml.Node) (*yaml.Node, error) { return env.readText(n, false) })
			errs.add(found.err())
			add(p.out, copied(key), name)
		case "variables":
			variables, found := env.readVariables(value)
			errs.add(found.err())
			p.variables = variables
			add(p.out, copied(key), variables)
		case "steps":
			steps, found := env.readSectionWith(value, func(env *Env, n *yaml.Node) (*yaml.Node, error) {
				return env.inList("steps").expand(n)
			}, env.readSteps)
			errs.add(found.err())
			add(p.job, copied(key), steps)
		case "jobs", "phases": // phases is the old name of jobs
			// Root jobs go into a stage named __default, where the key is.
			read := env.readJobs
			if key.Value == "phases" {
				read = env.readPhases
			}
			jobs, found := env.readSectionWith(value, func(env *Env, n *yaml.Node) (*yaml.Node, error) {
				return env.expandJobs(n, false)
			}, read)
			errs.add(found.err())
			p.stages = sequenceNode(defaultStage(jobs))
			add(p.out, plain("stages"), p.stages)
		case "queue", "server":
			// The keys of the root job they stand for go before its steps.
			target, found := env.readLiteral(value, func(env *Env, n *yaml.Node) (*yaml.Node, error) {
				return env.readPhaseTarget(key.Value, n)
			})
			errs.add(found.err())
			p.target = cmp.Or(target, mappingNode())
		case "stages":
			stages, found := env.readSectionWith(value, func(env *Env, n *yaml.Node) (*yaml.Node, error) {
				return env.expandJobs(n, true)
			}, env.readStages)
			errs.add(found.err())
			p.stages = stages
			add(p.out, copied(key), stages)
		case "extends":
			// Evaluated once the other keys are read (Env.extend).
			p.extends = value
			if env.before {
				_, found := env.readSection(value, env.checkTemplateRef)
				errs.add(found.err())
			}
		case "resources":
			if env.before {
				if err := env.checkResourceExpressions(value); err != nil {
					errs.add(err)
					continue
				}
			}
			res, found := env.readSection(value, env.readResources)
			errs.add(found.err())
			if p.extends == nil { // after extends, read but not used
				add(p.out, copied(key), res)
			}
		case "pool":
			pool, found := env.readLiteral(value, (*Env).readPool)
			errs.add(found.err())
			if runsSteps(root) { // the root job's
				add(p.job, copied(key), pool)
			} else {
				add(p.out, copied(key), pool)
			}
		case "lockBehavior":
			v, found := env.readLiteral(value, func(env *Env, n *yaml.Node) (*yaml.Node, error) {
				return env.readEnum(n, "sequential", "runLatest")
			})
			errs.add(found.err())
			add(p.out, copied(key), v)
		case "appendCommitMessageToRunName":
			v, found := env.readLiteral(value, (*Env).readBoolean)
			errs.add(found.err())
			add(p.out, copied(key), v)
		case "container", "continueOnError", "services", "strategy", "workspace":
			v, found := env.readLiteral(value, func(env *Env, n *yaml.Node) (*yaml.Node, error) {
				return env.rootJobProperty(key, n)
			})
			errs.add(found.err())
			add(p.job, copied(key), v)
		default:
			errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
		}
	}
	return p, errs
}

// runsSteps reports whether the pipeline runs the root job: its first key that
// says what it runs is steps or a property of that job.
func runsSteps(root *yaml.Node) bool {
	for _, key := range keys(root) {
		switch {
		case slices.Contains(bodyKeys, key):
			return key == "steps"
		case slices.Contains(rootJobKeys, key):
			return true
		}
	}
	return false
}

// rootJobProperty reads a property of the root job. Its services may have an
// empty name, unlike a job's.
func (env *Env) rootJobProperty(key, value *yaml.Node) (*yaml.Node, error) {
	if key.Value == "services" {
		return env.readServices(value, false)
	}
	return env.jobProperty(key, value)
}

// readLiteral reads a root value where no expression is allowed, but for one
// that is a string literal.
func (env *Env) readLiteral(value *yaml.Node, read func(env *Env, n *yaml.Node) (*yaml.Node, error)) (*yaml.Node, errList) {
	var errs errList
	if !hasExpressionIn(value) {
		v, err := read(env, value)
		errs.add(err)
		return v, errs
	}
	// The server reads it as it is, and finds an expression where it meets
	// one (pipe_trigger_list_if).
	literal := *env
	literal.before, literal.literal, literal.checking = false, true, env.before
	v, err := read(&literal, value)
	if errs.add(err); len(errs) == 0 && literal.unmet {
		errs.add(env.checkNoExpressions(value)) // one the readers didn't meet
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return v, errs
}

// notLiteral returns an error if n has an expression where none can be.
func (env *Env) notLiteral(n *yaml.Node) error {
	if env.literal && hasExpression(n) {
		return env.notAllowed(n)
	}
	return nil
}

// hasExpressionIn reports whether n or anything under it has ${{ }}.
func hasExpressionIn(n *yaml.Node) bool {
	return hasExpression(n) || slices.ContainsFunc(n.Content, hasExpressionIn)
}

// readSection reads the value of a root key with read, after evaluating its
// expressions, or checks it before that.
func (env *Env) readSection(value *yaml.Node, read func(n *yaml.Node) (*yaml.Node, error)) (*yaml.Node, errList) {
	return env.readSectionWith(value, (*Env).expand, read)
}

// readSectionWith is readSection with the expressions evaluated by expand.
func (env *Env) readSectionWith(value *yaml.Node, expand func(env *Env, n *yaml.Node) (*yaml.Node, error), read func(n *yaml.Node) (*yaml.Node, error)) (*yaml.Node, errList) {
	var reading errList
	if env.before {
		_, err := read(value)
		reading.add(err)
		return nil, env.withSyntax(value, reading)
	}
	// The server reads as it evaluates, and opens no template after an error,
	// also one of reading. If one comes before a template that was opened,
	// the section is expanded again without the templates after it.
	failedBefore, readBefore := env.shared.failed, maps.Clone(env.shared.read)
	env.shared.lastOpened = 0
	out, evaluating, reading, w := env.expandAndRead(value, expand, read)
	first := -1 // the turn of the first error of reading
	for _, err := range reading {
		if turn, ok := w.turnOfError(err); ok && (first < 0 || turn < first) {
			first = turn
		}
	}
	if first >= 0 && env.shared.lastOpened > first {
		env.shared.failed, env.shared.read = failedBefore, readBefore
		env.shared.closedAfter = max(first, 1)
		out, evaluating, reading, w = env.expandAndRead(value, expand, read)
		env.shared.closedAfter = 0
	}
	return out, merge(evaluating, reading, w)
}

// expandAndRead expands a section and reads the result.
func (env *Env) expandAndRead(value *yaml.Node, expand func(env *Env, n *yaml.Node) (*yaml.Node, error), read func(n *yaml.Node) (*yaml.Node, error)) (out *yaml.Node, evaluating, reading errList, w *walk) {
	w = &walk{turnOf: map[*yaml.Node]int{}}
	env.walk = w
	expanded, err := expand(env, value)
	env.walk = nil
	evaluating.add(err)
	out, err = read(expanded)
	reading.add(err)
	return out, evaluating, reading, w
}

// checkParameters checks the declarations before anything is evaluated. Later
// setParameters reads them.
func (env *Env) checkParameters(section *yaml.Node) errList {
	if !env.before {
		return nil
	}
	strict := *env
	strict.before = false // an expression doesn't stand for anything here
	_, err := strict.readParameters(section)
	var errs errList
	errs.add(err)
	return env.withSyntax(parsedPart(section), errs)
}

func (env *Env) readVariables(value *yaml.Node) (*yaml.Node, errList) {
	var errs errList
	if env.before {
		errs.add(env.checkVariablesForm(value))
		return nil, env.withSyntax(value, errs)
	}
	out, err := env.variables(value, false)
	errs.add(err)
	return out, errs
}

// withSyntax adds the syntax errors of the expressions in n to the errors of
// reading it, which can have some of them.
func (env *Env) withSyntax(n *yaml.Node, errs errList) errList {
	syntax := env.checkSyntax(withoutValuesOf(n, rejectedKeys(errs)))
	listed := map[string]bool{}
	for _, err := range syntax {
		listed[err.Error()] = true
	}
	for _, err := range errs {
		if !listed[err.Error()] {
			syntax = append(syntax, err)
		}
	}
	return syntax
}

// rejectedKeys are the keys that errs say are unexpected. The server reads
// past their values without parsing them (dfz_unknown_key_parse_error).
func rejectedKeys(errs errList) map[*yaml.Node]bool {
	keys := map[*yaml.Node]bool{}
	for _, err := range errs { // errList.add has flattened them
		if e, ok := err.(*Error); ok && e.node != nil && hasMessage(err, fmt.Sprintf(msgUnexpectedValue, e.node.Value)) {
			keys[e.node] = true
		}
	}
	return keys
}

// withoutValuesOf is a copy of n with the values of keys left empty, for
// checkSyntax only. A node of the copy has the node it was made from as its
// Alias, for the file of its errors.
func withoutValuesOf(n *yaml.Node, keys map[*yaml.Node]bool) *yaml.Node {
	if len(keys) == 0 {
		return n
	}
	out := newCopy(n)
	if out.Alias == nil {
		out.Alias = n
	}
	out.Content = make([]*yaml.Node, len(n.Content))
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 1 && keys[n.Content[i-1]] {
			out.Content[i] = plain("")
		} else {
			out.Content[i] = withoutValuesOf(c, keys)
		}
	}
	return out
}

// finish puts the expanded pipeline together and checks it. Root steps go into
// a job named Job, in a stage named __default, written last wherever steps
// stands.
func (env *Env) finish(p pipeline) (*yaml.Node, error) {
	if p.extends != nil {
		if err := env.extend(&p); err != nil {
			return nil, err
		}
	}
	if p.target != nil {
		at := indexOf(p.job, "steps")
		if at < 0 {
			at = len(p.job.Content)
		}
		p.job.Content = slices.Insert(p.job.Content, at, p.target.Content...)
	}
	if p.body == "steps" {
		p.stages = sequenceNode(defaultStage(sequenceNode(p.job)))
		add(p.out, plain("stages"), p.stages)
	}
	if p.stages == nil {
		return nil, errNoStage
	}
	if err := env.checkPipeline(p); err != nil {
		return nil, err
	}
	return p.out, nil
}

// defaultStage is the stage that root jobs and steps go into.
func defaultStage(jobs *yaml.Node) *yaml.Node {
	stage := mappingNode()
	add(stage, plain("stage"), plain("__default"))
	add(stage, plain("jobs"), jobs)
	return stage
}
