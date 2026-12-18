package template

import (
	"maps"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
	"github.com/azplint/azplint/internal/tasks"
)

// Env is what is known at a place in a file.
type Env struct {
	File string // as the server names it: "/azure-pipelines.yml"
	// System are the variables the server defines (SystemVariables).
	System map[string]string
	// Parameters are the values the run is started with.
	Parameters map[string]string
	// WarnTask, if set and Tasks is nil, is called with the error of a task
	// azplint doesn't know, and the pipeline expands all the same: the task
	// may come from an extension.
	WarnTask func(error)
	// ExtensionTasks, if Tasks is nil, are tasks of extensions, as name@major
	// (SonarQubePrepare@5): a step that names one as it is written there is
	// taken as it is, with no warning.
	ExtensionTasks []string
	// Tasks are the tasks the organization has. If nil, they are those
	// built into the server.
	Tasks *tasks.List
	// Organization is what is known of the organization and the project. If
	// nil, nothing is, and what it would check isn't checked.
	Organization *Organization
	// Repository has the files that templates are read from. If nil, a
	// template is a NotImplementedError.
	Repository *Repository
	// OpenRepository, if set, gives the files of a repository of resources,
	// for templates read from it (file@alias). The server's errors are a
	// ServerError; any other error ends the expansion as it is.
	OpenRepository func(r RepositoryResource) (*Repository, error)

	// values are the names an expression can use: parameters, variables, and
	// those of the loops around it.
	values map[string]expr.Value
	vars   *expr.Object // the value of variables, which grows with the file
	loops  map[string]loopVar

	// before: the file is checked before anything in it is evaluated, and an
	// expression stands for any value.
	before bool
	// literal: what is read can hold no expression but a string literal,
	// but where a few can (readExprText).
	literal bool
	// checking: before, kept while a literal value is read, for
	// readExprText.
	checking bool
	// unmet: a reader of a literal value took a part as it is, which may hold
	// an expression it didn't meet.
	unmet bool
	// parameter: what is read is the value of a parameter, which nothing
	// has expanded.
	parameter bool
	// tokens is set while the value of a parameter of a type of the pipeline
	// is read, which the server reads from what it parsed (tokenState).
	tokens *tokenState
	// walk, while expressions are evaluated, is the order of what is met.
	walk *walk

	shared  *fileState          // what all the files of the pipeline share
	aliases map[string][]string // the aliases of resources, by kind
	// macros replaces the macros in the name of an environment
	// (environmentMacros).
	macros func(string) (string, error)
	depth  int // the object depth the files around this one add (maxDepth)
	// list is the section whose list expand is at: steps, jobs or stages.
	// An item of it can refer to a template of that section.
	list string
}

// walk is the order in which expand meets the nodes of a file and the
// directives in it. The server reads the result as it evaluates, so this is the
// order in which it finds errors. Inside an each the same place comes again, so
// the places can't give that order.
type walk struct {
	turns  int                // a turn for each node and directive met
	turnOf map[*yaml.Node]int // the turn in which a node of the result was made
}

// step starts the next turn of the walk.
func (env *Env) step() {
	if env.walk != nil {
		env.walk.turns++
	}
}

// ended records that the mapping or sequence n ended in this turn: the server
// finds what is wrong with it as a whole, such as a key it lacks, at its end.
func (env *Env) ended(n *yaml.Node) *yaml.Node {
	if env.walk != nil {
		env.walk.turnOf[n] = env.walk.turns
	}
	return n
}

// made records that n and everything under it were made in this turn.
func (env *Env) made(n *yaml.Node) *yaml.Node {
	env.ended(n)
	for _, c := range n.Content {
		env.made(c)
	}
	return n
}

// loopVar is the variable of an each. The server puts the collection into the
// file at the each, so an expression that only names an item, such as
// ${{ item.name }}, gives a value with the place of the each. A pair of an
// object is made for each turn and has no place of its own, but its value has.
type loopVar struct {
	place  *yaml.Node
	isPair bool
}

// start sets what the expressions of a file can use.
func (env *Env) start() {
	if env.shared == nil {
		env.shared = &fileState{
			read: map[string]bool{env.File: true}, data: map[string][]byte{}, fileOf: map[*yaml.Node]string{}, from: map[*yaml.Node]*yaml.Node{},
			depthOf:      map[*yaml.Node]int{},
			repositories: map[string]*yaml.Node{}, opened: map[string]*Repository{}, alias: map[string]string{}, resolved: map[string]fileRef{},
			root: env.File,
		}
	}
	env.vars = newVariables(env.System)
	env.values = map[string]expr.Value{
		"parameters": expr.ObjectOf(expr.NewParameters()),
		"variables":  expr.ObjectOf(env.vars),
	}
}

// hasValue reports whether a name is in use, in any case.
func (env *Env) hasValue(name string) bool {
	for used := range env.values {
		if strings.EqualFold(used, name) {
			return true
		}
	}
	return false
}

// withLoop returns env with the variable of a loop.
func (env *Env) withLoop(name string, v expr.Value, l loopVar) *Env {
	inner := *env
	inner.values = maps.Clone(env.values)
	// Inside an each, a parameter that isn't declared is null and no error.
	inner.values["parameters"] = expr.ObjectOf(env.values["parameters"].Object().Lenient())
	if !expr.IsFunction(name) { // a function hides it
		inner.values[name] = v
	}
	inner.loops = maps.Clone(env.loops)
	if inner.loops == nil {
		inner.loops = map[string]loopVar{}
	}
	inner.loops[strings.ToLower(name)] = l
	return &inner
}

// withParameter returns env reading the value of a parameter, or not.
func (env *Env) withParameter(on bool) *Env {
	inner := *env
	inner.parameter = on
	return &inner
}

// inList returns env with expand at a list of the given section.
func (env *Env) inList(section string) *Env {
	inner := *env
	inner.list = section
	return &inner
}

// withOwnVariables returns env with variables of its own, which start as those
// of env: what a stage or a job defines is seen in it, and not outside it.
func (env *Env) withOwnVariables() *Env {
	inner := *env
	inner.vars = newVariables(nil)
	for name, v := range env.vars.All() {
		inner.vars.Set(name, v)
	}
	inner.values = maps.Clone(env.values)
	inner.values["variables"] = expr.ObjectOf(inner.vars)
	return &inner
}

// place returns the node whose place the value of the whole expression at n
// has (loopVar).
func (env *Env) place(e *expr.Expression, n *yaml.Node) *yaml.Node {
	name, accesses, ok := e.Reference()
	if !ok {
		return n
	}
	l, ok := env.loops[strings.ToLower(name)]
	if !ok || l.isPair && accesses == 0 {
		return n
	}
	return l.place
}
