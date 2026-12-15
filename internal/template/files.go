package template

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/azplint/azplint/internal/expr"
)

// Template files. An item of a list of steps, jobs or stages, or of variables,
// can be "template: file", with parameters: the file's items go in its place.
// The file has its own parameters, and sees no variables but the server's.

// Repository is where the pipeline's files are.
type Repository struct {
	Files fs.FS // paths without a leading slash
	// URL, Branch and Version name the repository in the error for a file
	// that isn't there.
	URL, Branch, Version string
}

const (
	maxFiles = 100 // the most files one pipeline can read, itself included
	// maxOpens is how many templates azplint opens in all. A file that refers
	// to itself many times would make it work for ever.
	maxOpens = 1000
	// maxNesting is how deep azplint follows templates. The server's limit is
	// on the depth of objects, which the files' contents add to (100 in
	// all); this many files stay well below it.
	maxNesting = 10
)

// fileState is what all the files of one pipeline share.
type fileState struct {
	read   map[string]bool       // the files read, by path
	data   map[string][]byte     // their contents, read once
	fileOf map[*yaml.Node]string // the file of the nodes that templates gave
	// failed: an error was found while expanding, after which the server
	// opens no more templates.
	failed     bool
	opens      int // the templates opened
	lastOpened int // the turn of the walk in which the last one was opened
	// closedAfter, if not 0, is a turn of the walk after which no template
	// opens: there is an error of reading at it (Env.readSectionWith).
	closedAfter int
}

// endError is an error after which the server lists no other.
type endError struct{ msg string }

func (e *endError) Error() string { return e.msg }

// ends reports whether err ends the list of errors.
func ends(err error) bool {
	_, ok := errors.AsType[*endError](err)
	return ok
}

// errObjectReference is the server's error when a template it reads leaves it
// with nothing.
var errObjectReference = &endError{"Object reference not set to an instance of an object."}

// isTemplateRef reports whether an item of a list refers to a template: a
// mapping whose first key is template.
func isTemplateRef(n *yaml.Node) bool {
	return n.Kind == yaml.MappingNode && len(n.Content) >= 2 && n.Content[0].Value == "template"
}

// readTemplateRef reads a reference to a template: the file, which can't be
// empty, and the parameters, a mapping (nil if there are none). Before
// anything is evaluated it only checks them.
func (env *Env) readTemplateRef(n *yaml.Node) (file string, parameters *yaml.Node, err error) {
	_, err = env.readMapping(n, func(key, value *yaml.Node) (*yaml.Node, error) {
		switch key.Value {
		case "template":
			v, err := env.readText(value, true)
			if err == nil {
				file = v.Value
			}
			return v, err
		case "parameters":
			parameters = value
			return nil, env.expectMapping(value)
		}
		return nil, env.errorf(key, msgUnexpectedValue, key.Value)
	})
	return file, parameters, err
}

// checkTemplateRef checks a reference to a template before anything is
// evaluated.
func (env *Env) checkTemplateRef(n *yaml.Node) (*yaml.Node, error) {
	_, _, err := env.readTemplateRef(n)
	return nil, err
}

// listTemplate expands the template that an item of a list of the given
// section refers to, and returns its items, expanded and not read yet.
func (env *Env) listTemplate(item *yaml.Node, section string) (*yaml.Node, error) {
	keys := []string{"parameters", section}
	if section == "jobs" {
		keys = append(keys, "phases") // the old name of jobs
	}
	t, root, err := env.openTemplate(item, keys...)
	if t == nil || err != nil {
		return sequenceNode(), err
	}
	n := child(root, section)
	if phases := child(root, "phases"); phases != nil {
		n = phases
	}
	if n == nil {
		return sequenceNode(), nil
	}
	return t.expandSection(n, section)
}

// expandSection expands steps, jobs or stages of a template, and notes that
// what it gives comes from the template's file.
func (env *Env) expandSection(n *yaml.Node, section string) (*yaml.Node, error) {
	var expanded *yaml.Node
	var err error
	if section == "steps" {
		expanded, err = env.inList("steps").expand(n)
	} else {
		expanded, err = env.expandJobs(n, section == "stages")
	}
	env.record(expanded)
	return expanded, err
}

// sectionReader returns the reader of steps, jobs or stages.
func (env *Env) sectionReader(section string) func(n *yaml.Node) (*yaml.Node, error) {
	switch section {
	case "jobs":
		return env.readJobs
	case "stages":
		return env.readStages
	}
	return env.readSteps
}

// variableTemplate expands a template of variables. Its variables are defined
// where it is referred to.
func (env *Env) variableTemplate(item *yaml.Node) ([]*yaml.Node, error) {
	t, root, err := env.openTemplate(item, "parameters", "variables")
	if t == nil || err != nil || child(root, "variables") == nil {
		return nil, err
	}
	out, err := t.variables(child(root, "variables"))
	if out == nil {
		return nil, err
	}
	t.record(out)
	for _, v := range out.Content {
		if value := child(v, "value"); value != nil {
			env.vars.Set(text(v, "name"), expr.Str(value.Value))
		}
	}
	return out.Content, err
}

// openTemplate opens the template that item refers to, checks it, and sets its
// parameters. It returns the template's Env and its root, whose keys can only
// be those named. A nil Env and no error: the server opens no template after
// an error, and the item gives nothing.
func (env *Env) openTemplate(item *yaml.Node, keys ...string) (*Env, *yaml.Node, error) {
	t, root, passed, err := env.openFile(item, keys)
	if t == nil || err != nil {
		return nil, nil, err
	}
	if err := t.templateParameters(child(root, "parameters"), passed, env); err != nil {
		env.shared.failed = true
		return nil, nil, err
	}
	return t, root, nil
}

// openFile opens the template that item refers to and checks it. It returns
// the template's Env, with its parameters not set yet, its root, and the
// parameters the caller passed. A nil Env and no error: the server opens no
// template after an error.
func (env *Env) openFile(item *yaml.Node, keys []string) (t *Env, root, passed *yaml.Node, err error) {
	expanded, err := env.expand(item)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := env.expectMapping(expanded); err != nil {
		return nil, nil, nil, err
	}
	file, passed, err := env.readTemplateRef(expanded)
	switch {
	case err != nil:
		return nil, nil, nil, err
	case file == "": // extends without a template
		return nil, nil, nil, env.fileError(env.File, errObjectReference)
	case env.Repository == nil:
		return nil, nil, nil, notImplemented("templates without the files of the repository")
	case env.shared.failed || env.walk != nil && env.shared.closedAfter > 0 && env.walk.turns > env.shared.closedAfter:
		return nil, nil, nil, nil
	case env.nesting >= maxNesting:
		return nil, nil, nil, notImplemented(fmt.Sprintf("templates nested more than %d deep", maxNesting))
	}
	if env.shared.opens++; env.shared.opens > maxOpens {
		return nil, nil, nil, notImplemented(fmt.Sprintf("more than %d templates", maxOpens))
	}
	if env.walk != nil {
		env.shared.lastOpened = env.walk.turns
	}
	p, root, err := env.load(file)
	if err != nil {
		env.shared.failed = true
		return nil, nil, nil, err
	}

	t = &Env{
		File:         p,
		System:       env.System,
		WarnTask:     env.WarnTask,
		Organization: env.Organization,
		Repository:   env.Repository,
		shared:       env.shared,
		walk:         env.walk,
		nesting:      env.nesting + 1,
	}
	t.start()
	before := *t
	before.before = true
	if errs := before.checkTemplate(root, keys); len(errs) > 0 {
		env.shared.failed = true
		slices.SortStableFunc(errs, comparePlaces)
		return nil, nil, nil, errs.limited().err()
	}
	return t, root, passed, nil
}

// checkTemplate checks a template file before anything in it is evaluated: its
// keys, which can only be keys, and what they hold.
func (env *Env) checkTemplate(root *yaml.Node, keys []string) errList {
	var errs errList
	if hasExpression(root) {
		errs.add(env.notAllowed(root))
		return errs
	}
	if err := env.expectMapping(root); err != nil {
		errs.add(err)
		return errs
	}
	seen := keySet{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		switch {
		case hasExpression(key):
			errs.add(env.notAllowed(key))
		case !seen.add(key.Value):
			errs.add(env.errorf(key, msgAlreadyDefined, key.Value))
		case !slices.Contains(keys, key.Value):
			errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
		case key.Value == "parameters":
			if value.Kind == yaml.SequenceNode {
				errs = append(errs, env.checkParameters(value)...)
			}
		case key.Value == "phases": // the old name of jobs
			_, found := env.readSection(value, env.readPhases)
			errs = append(errs, found...)
		case key.Value == "resources":
			errs.add(notImplemented("resources"))
		case key.Value == "trigger":
			_, found := env.readLiteral(value, (*Env).readTrigger)
			errs = append(errs, found...)
		case key.Value == "extends":
			_, found := env.readSection(value, env.checkTemplateRef)
			errs = append(errs, found...)
		case key.Value == "variables":
			var found errList
			found.add(env.checkVariablesForm(value))
			errs = append(errs, env.withSyntax(value, found)...)
		default:
			_, found := env.readSection(value, env.sectionReader(key.Value))
			errs.add(found.err())
		}
	}
	return errs
}

// templateParameters sets the parameters of a template: section is its
// parameters (nil if none), passed the values the caller gave (nil if none).
// Declared as a list, they are checked as a pipeline's, with the errors of
// passed values in the caller's file. Without a list, any value is taken: the
// old form, a mapping, gives defaults.
func (env *Env) templateParameters(section, passed *yaml.Node, caller *Env) error {
	if section == nil || section.Kind == yaml.MappingNode {
		values := expr.NewObjectIgnoreCase()
		for _, pairs := range []*yaml.Node{section, passed} {
			for i := 0; pairs != nil && i+1 < len(pairs.Content); i += 2 {
				values.Set(pairs.Content[i].Value, untyped(pairs.Content[i+1]))
			}
		}
		env.values["parameters"] = expr.ObjectOf(values)
		return nil
	}
	declared, err := env.readParameters(section)
	if err != nil {
		return err
	}
	names := keySet{}
	for _, p := range declared {
		names.add(p.name)
	}
	var errs errList
	given := map[string]*yaml.Node{} // by folded name
	for i := 0; passed != nil && i+1 < len(passed.Content); i += 2 {
		key, value := passed.Content[i], passed.Content[i+1]
		if !names[expr.FoldKey(key.Value)] {
			errs.add(caller.errorf(value, "Unexpected parameter '%s'", key.Value))
			continue
		}
		given[expr.FoldKey(key.Value)] = value
	}
	values := expr.NewParameters()
	for _, p := range declared {
		var v expr.Value
		var err error
		if n, ok := given[expr.FoldKey(p.name)]; ok {
			p.defaultValue = n
			v, err = caller.defaultValue(p)
		} else if p.defaultValue != nil {
			v, err = env.defaultValue(p)
		} else {
			err = serverErrorf("A value for the '%s' parameter must be provided.", p.name)
		}
		errs.add(err)
		values.Set(p.name, v)
	}
	env.values["parameters"] = expr.ObjectOf(values)
	return errs.err()
}

// record notes that the nodes under n come from the file of env, so that the
// errors found when they are read name it. Nodes of a template inside it are
// noted already.
func (env *Env) record(n *yaml.Node) {
	if n == nil {
		return
	}
	if _, ok := env.shared.fileOf[n]; ok {
		return // a template inside noted it, and all under it
	}
	env.shared.fileOf[n] = env.File
	for _, c := range n.Content {
		env.record(c)
	}
}

// load reads the template file ref, as a file refers to it: from the directory
// of that file, or from the root of the repository if it starts with a slash.
// It returns the file's path and its root.
func (env *Env) load(ref string) (string, *yaml.Node, error) {
	if strings.Contains(ref, "@") {
		return "", nil, notImplemented("a template in another repository")
	}
	p, err := resolvePath(path.Dir(env.File), ref)
	if err != nil {
		return "", nil, env.fileError(env.File, err)
	}
	if !env.shared.read[p] && len(env.shared.read) >= maxFiles {
		return "", nil, env.fileError(env.File, &endError{fmt.Sprintf("The maximum file count of %d has been exceeded. Reduce the number of files included by your YAML pipeline.", maxFiles)})
	}
	data, ok := env.shared.data[p] // read once
	if !ok {
		data, err = readExact(env.Repository.Files, strings.TrimPrefix(p, "/"))
		if err == nil {
			env.shared.data[p] = data
		}
	}
	if err != nil {
		r := env.Repository
		msg := fmt.Sprintf("File %s not found in repository %s branch %s version %s.", p, r.URL, r.Branch, r.Version)
		if r.URL == "" { // azplint doesn't know where the repository is
			msg = fmt.Sprintf("File %s not found in the repository.", p)
		}
		return "", nil, env.fileError(env.File, &endError{msg})
	}
	env.shared.read[p] = true
	root, err := decodeFile(data)
	if err == io.EOF {
		// The server is left with nothing, and fails in the file that refers
		// to it.
		return "", nil, errors.Join(
			env.fileError(p, serverErrorf("Expected document start parse event")),
			env.fileError(env.File, errObjectReference))
	}
	if e, ok := errors.AsType[*YAMLError](err); ok {
		e.File = p
	}
	if err != nil {
		return "", nil, err
	}
	if what := missingYAML(root); what != "" {
		return "", nil, notImplemented(what)
	}
	return p, root, nil
}

// decodeFile reads the one document of a file and returns its root, with the
// plain scalars that span lines marked and ${{ 'text' }} replaced. A file
// without a document is io.EOF; a syntax error a *YAMLError.
func decodeFile(data []byte) (*yaml.Node, error) {
	if !utf8.Valid(data) {
		return nil, notImplemented("a file that isn't UTF-8")
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, second yaml.Node
	if err := dec.Decode(&doc); err == io.EOF {
		return nil, err
	} else if err != nil {
		return nil, &YAMLError{Err: err}
	}
	if err := dec.Decode(&second); err == nil {
		return nil, notImplemented("a file with more than one document")
	} else if err != io.EOF {
		return nil, &YAMLError{Err: err}
	}
	root := doc.Content[0]
	markPlain(root)
	replaceLiterals(root)
	return root, nil
}

// fileError is an error of a whole file, in the walk as errorAt makes errors.
func (env *Env) fileError(file string, err error) error {
	e := &Error{File: file, Err: err}
	if env.walk != nil {
		e.turn = env.walk.turns
	}
	return e
}

// resolvePath returns the path of the file ref from the directory dir. A path
// that starts with a slash is from the root; backslashes are slashes; empty
// parts and "." are dropped, and ".." goes up, but not above the root.
func resolvePath(dir, ref string) (string, error) {
	ref = strings.ReplaceAll(ref, `\`, "/")
	joined := ref
	if !strings.HasPrefix(ref, "/") {
		joined = dir + "/" + ref
	}
	var parts []string
	for part := range strings.SplitSeq(joined, "/") {
		switch part {
		case "", ".":
		case "..":
			if len(parts) == 0 {
				return "", &endError{fmt.Sprintf("The file path %s is invalid", joined)}
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, part)
		}
	}
	return "/" + strings.Join(parts, "/"), nil
}

// readExact reads the file p. Every name in its path must match with case, as
// on the server, also where the file system ignores case.
//
// The server reads the files of git and follows no symbolic link: a link to a
// file is a file that holds the link's text. Following links could also read
// files outside the repository.
func readExact(files fs.FS, p string) ([]byte, error) {
	dir := "."
	names := strings.Split(p, "/")
	for i, name := range names {
		entries, err := fs.ReadDir(files, dir)
		if err != nil {
			return nil, err
		}
		at := slices.IndexFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name })
		if at < 0 {
			return nil, fs.ErrNotExist
		}
		dir = path.Join(dir, name)
		mode := entries[at].Type()
		if i < len(names)-1 { // a directory on the way
			if !mode.IsDir() {
				return nil, fs.ErrNotExist
			}
			continue
		}
		switch {
		case mode.IsRegular():
			return fs.ReadFile(files, dir)
		case mode&fs.ModeSymlink != 0:
			target, err := fs.ReadLink(files, dir)
			return []byte(strings.ReplaceAll(target, `\`, "/")), err
		}
	}
	return nil, fs.ErrNotExist // a directory, or something else
}
