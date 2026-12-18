package template

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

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
	// GitHub: the repository is on GitHub, whose errors name it by its
	// alias and its commit, Version.
	GitHub bool
}

// RepositoryResource is a repository of the resources of a pipeline, as it is
// written there.
type RepositoryResource struct {
	Alias, Type, Name, Ref, Endpoint string
}

// msgGitHubDir is the server's error for a path on GitHub that is a
// directory: GitHub answers with a list, which the server cuts off.
const msgGitHubDir = `Could not retrieve file content for %s from repository %s hosted on https://github.com/ using commit %s. GitHub reported the error, "Error deserializing GitHub API response: Cannot deserialize the current JSON array (e.g. [1,2,3]) into type 'Microsoft.VisualStudio.ExternalProviders.GitHub.WebApi.GitHubData+V3+ContentData' because the type requires a JSON object (e.g. {"name":"value"}) to deserialize correctly.
To fix this error either[...]`

const (
	maxFiles = 100 // the most files one pipeline can read, itself included
	// maxOpens is how many templates azplint opens in all. A file that refers
	// to itself many times would make it work for ever.
	maxOpens = 1000
	// The server fails with "Maximum object depth exceeded" past an object
	// depth of maxDepth, which the files of a chain of templates add to: each
	// by the mappings, sequences and directives open around its reference
	// (2 for a template in a list of the root, 3 with items after it, 1 for
	// extends), then the file's own nesting. The checks of a deep file can
	// fail some levels before (dep_* cases). azplint counts the depth from
	// above and doesn't expand within depthMargin of the limit.
	maxDepth    = 100
	depthMargin = 12
)

// fileState is what all the files of one pipeline share.
type fileState struct {
	read   map[string]bool       // the files read, by path
	data   map[string][]byte     // their contents, read once
	fileOf map[*yaml.Node]string // the file of the nodes that templates gave
	// from: a node an expression gave, of a value read from YAML, such as
	// the jobs passed to a template, and the node it was read from (toNode).
	from map[*yaml.Node]*yaml.Node
	// failed: an error was found while expanding, after which the server
	// opens no more templates.
	failed     bool
	opens      int // the templates opened
	lastOpened int // the turn of the walk in which the last one was opened
	// closedAfter, if not 0, is a turn of the walk after which no template
	// opens: there is an error of reading at it (Env.readSectionWith).
	closedAfter int

	// repositories are the repository resources of the pipeline, by alias in
	// upper case; opened those whose files were asked for.
	repositories map[string]*yaml.Node
	resources    []resources // the sections they come from
	root         string      // the pipeline's file
	// alias is the alias of each file read from another repository, by its
	// name, path@alias (fileAlias).
	alias map[string]string
	// resolved: the references fromHere made, taken apart.
	resolved map[string]fileRef
	opened   map[string]*Repository
	// checkedUpTo: the repositories of resources[:checkedUpTo] were checked
	// before one was opened, with the error checkErr.
	checkedUpTo int
	checkErr    error
	// depthOf is depthAt of the nodes of the files read (recordDepths).
	depthOf map[*yaml.Node]int
}

// depthAt returns how many mappings, sequences and directives are open
// around a node of a file: those around the node it was made from, if it is a
// copy. One unknown counts as deep.
func (s *fileState) depthAt(n *yaml.Node) int {
	for from := n; from != nil; from = from.Alias {
		if d, ok := s.depthOf[from]; ok {
			return d
		}
	}
	return depthMargin
}

// recordDepths records depthAt of the nodes under n, which d are open around,
// and returns how many are open inside the deepest of them.
func (s *fileState) recordDepths(n *yaml.Node, d int) int {
	s.depthOf[n] = d
	inside := d
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		inside++
	}
	deepest := inside
	for i, c := range n.Content {
		at := inside
		if n.Kind == yaml.MappingNode && i%2 == 1 && keyDirective(n.Content[i-1]) != nil {
			at++ // the directive's state
		}
		deepest = max(deepest, s.recordDepths(c, at))
	}
	return deepest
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

// checkTemplateValue checks the template that the value of a parameter of
// type step, job or stage, or an item of a list of them, refers to. The value
// stays the reference: expand puts what it gives where the value is used.
func (env *Env) checkTemplateValue(n *yaml.Node, section string) (*yaml.Node, error) {
	if _, err := env.withParameter(false).listTemplate(n, section); err != nil {
		return nil, err
	}
	out := copiedAll(n)
	if ref := child(out, "template"); ref != nil {
		ref.Value = env.fromHere(ref.Value)
	}
	return out, nil
}

// fileAlias splits the name of this file, path@alias for a file of another
// repository, into its path and the alias. The alias is the one the file was
// read with, not what follows an @ in the name: a path may hold an @ too. A
// reference to a template is cut at its first @ (probed 2026-12-17:
// "template: pkg/@scope/t.yml" is "No repository found by name scope/t.yml"),
// but a pipeline in pkg/@scope expands, and its relative templates are read
// from that folder.
func (env *Env) fileAlias() (path, alias string) {
	alias = env.aliasOf(env.File)
	if alias == "" {
		return env.File, ""
	}
	return strings.TrimSuffix(env.File, "@"+alias), alias
}

// fromHere is a reference to a template, made in this file, as it reads from
// any other: a relative path is found from the file it is written in, also
// when a template it is passed to uses it (dfz_param_template_relative).
func (env *Env) fromHere(ref string) string {
	refPath, _, hasAlias := strings.Cut(ref, "@")
	if hasAlias || strings.HasPrefix(refPath, "/") || hasExpression(&yaml.Node{Kind: yaml.ScalarNode, Value: ref}) {
		return ref
	}
	from, fromAlias := env.fileAlias()
	p, err := resolvePath(path.Dir(from), refPath)
	if err != nil {
		return ref // its error comes where it is used
	}
	resolved := p
	if fromAlias != "" {
		resolved += "@" + fromAlias
	}
	// The path may hold an @ (fileAlias): load takes it apart as made here.
	env.shared.resolved[resolved] = fileRef{p, fromAlias}
	return resolved
}

// fileRef is a reference to a template that fromHere made: the path, and the
// alias of its repository ("" for the one of the file that uses it).
type fileRef struct{ path, alias string }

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
	expanded, err := t.expandSection(n, section)
	if err != nil {
		return expanded, err
	}
	switch expanded.Kind {
	case yaml.ScalarNode: // an expression gave a string (dfz_tpl_steps_part_expr, dfz_tpl_jobs_part_expr)
		return sequenceNode(), t.errorf(expanded, msgUnexpectedValue, expanded.Value)
	case yaml.MappingNode: // the server gets lost in it (dfz_tpl_steps_expr_mapping)
		return sequenceNode(), notImplemented("a mapping that an expression gives in place of the " + section + " of a template")
	}
	return expanded, nil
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
// where it is referred to: variablesList records them.
func (env *Env) variableTemplate(item *yaml.Node) ([]*yaml.Node, error) {
	t, root, err := env.openTemplate(item, "parameters", "variables")
	if t == nil || err != nil || child(root, "variables") == nil {
		return nil, err
	}
	out, err := t.variables(child(root, "variables"), false)
	if out == nil {
		return nil, err
	}
	t.record(out)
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
	}
	if env.shared.opens++; env.shared.opens > maxOpens {
		return nil, nil, nil, notImplemented(fmt.Sprintf("more than %d templates", maxOpens))
	}
	if env.walk != nil {
		env.shared.lastOpened = env.walk.turns
	}
	p, root, second, err := env.load(file)
	var secondDocument error // listed after the errors of the first
	if second {
		secondDocument = env.fileError(p, errStreamEnd)
	}
	if err != nil {
		env.shared.failed = true
		return nil, nil, nil, err
	}
	// The depth at which the file is read: what is open around its
	// reference, and one more for an item after it, but for extends.
	cost := env.shared.depthAt(item)
	if !slices.Equal(keys, extendsKeys) {
		cost++
	}
	if env.depth+cost+env.shared.recordDepths(root, 0)+depthMargin > maxDepth {
		return nil, nil, nil, notImplemented("templates nested close to the server's limit of object depth")
	}

	t = &Env{
		File:           p,
		System:         env.System,
		WarnTask:       env.WarnTask,
		Tasks:          env.Tasks,
		Organization:   env.Organization,
		Repository:     env.Repository,
		OpenRepository: env.OpenRepository,
		shared:         env.shared,
		walk:           env.walk,
		depth:          env.depth + cost,
	}
	t.start()
	before := *t
	before.before = true
	errs := before.checkTemplate(root, keys)
	// The server is left with nothing, and fails in the file that refers to it.
	if err := readerFailed(root, errs, p, env.fileError(env.File, errObjectReference)); err != nil {
		env.shared.failed = true
		return nil, nil, nil, err
	}
	if len(errs) > 0 || secondDocument != nil {
		env.shared.failed = true
		slices.SortStableFunc(errs, comparePlaces)
		errs.add(secondDocument) // after the errors of the first, if there is room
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
		case !slices.Contains(keys, key.Value),
			key.Value == "phases" && seen.has("jobs"), key.Value == "jobs" && seen.has("phases"):
			errs.add(env.errorf(key, msgUnexpectedValue, key.Value))
		case key.Value == "parameters":
			if value.Kind == yaml.SequenceNode {
				errs = append(errs, env.checkParameters(value)...)
			}
		case key.Value == "phases": // the old name of jobs
			_, found := env.readSection(value, env.readPhases)
			errs = append(errs, found...)
		case key.Value == "resources":
			if err := env.checkResourceExpressions(value); err != nil {
				errs.add(err)
				continue
			}
			_, found := env.readSection(value, env.readResources)
			errs = append(errs, found...)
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
		// As below, the values' nodes are of the files they are written in.
		env.record(section)
		caller.record(passed)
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
		// The value is put where the parameter is used, but its nodes are
		// of the file it is written in: Position names them so.
		if n, ok := given[expr.FoldKey(p.name)]; ok {
			p.defaultValue = n
			caller.record(n)
			v, err = caller.defaultValue(p)
		} else if p.defaultValue != nil {
			env.record(p.defaultValue)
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

// aliasOf gives the alias a file of the pipeline was read with, as the
// reference spells it, "" for a file of the pipeline's own repository. The
// file is named as Position names it, path@alias for another repository; a
// path may hold an @ too, so this is how to tell.
func (env *Env) aliasOf(file string) string {
	if env.shared == nil {
		return ""
	}
	return env.shared.alias[file]
}

// RepositoryOf gives the repository a file of the pipeline was read from, by
// its alias as resources declare it, "" for the pipeline's own. A reference
// may spell the alias in other letter case: t.yml@SHARED reads from shared.
func (env *Env) RepositoryOf(file string) string {
	alias := env.aliasOf(file)
	if alias == "" {
		return ""
	}
	if item, ok := env.shared.repositories[strings.ToUpper(alias)]; ok {
		return text(item, "repository")
	}
	return alias
}

// Sources returns the text of the files the pipeline was read from, the
// pipeline's own and its templates', by their names as the server gives them,
// with what isn't UTF-8 replaced, as the server does.
func (env *Env) Sources() map[string][]byte {
	sources := map[string][]byte{}
	if env.shared != nil {
		for name, data := range env.shared.data {
			sources[name] = validUTF8(data)
		}
	}
	return sources
}

// load reads the template file ref, as a file refers to it: from the directory
// of that file, or from the root of the repository if it starts with a slash.
// It returns the file's path and its root.
//
// A file of another repository is path@alias, as the server names it. A
// reference without an alias is to the repository of the file that makes it,
// and @self to the pipeline's.
//
// secondDocument reports a second document in the file, whose error the
// server lists after those of the first (errStreamEnd).
func (env *Env) load(ref string) (p string, root *yaml.Node, secondDocument bool, err error) {
	from, fromAlias := env.fileAlias()
	refPath, alias, hasAlias := strings.Cut(ref, "@")
	if r, ok := env.shared.resolved[ref]; ok {
		refPath, alias, hasAlias = r.path, r.alias, r.alias != ""
	}
	if !hasAlias {
		alias = fromAlias
	} else if strings.EqualFold(alias, "self") {
		alias = ""
	}
	dir := path.Dir(from)
	if !strings.EqualFold(alias, fromAlias) {
		dir = "" // the root of the other repository
	}
	p, err = resolvePath(dir, refPath)
	if err != nil {
		return "", nil, false, env.fileError(env.File, err)
	}
	repo, filePath := env.Repository, p
	if alias != "" {
		if repo, err = env.repository(alias); err != nil {
			return "", nil, false, err
		}
		p += "@" + alias
		env.shared.alias[p] = alias
	}
	if !env.shared.read[p] && len(env.shared.read) >= maxFiles {
		return "", nil, false, env.fileError(env.File, &endError{fmt.Sprintf("The maximum file count of %d has been exceeded. Reduce the number of files included by your YAML pipeline.", maxFiles)})
	}
	data, ok := env.shared.data[p] // read once
	if !ok {
		data, err = readExact(repo.Files, strings.TrimPrefix(filePath, "/"))
		if err == nil {
			env.shared.data[p] = data
		}
	}
	if err != nil {
		msg := fmt.Sprintf("File %s not found in repository %s branch %s version %s.", filePath, repo.URL, repo.Branch, repo.Version)
		switch {
		case repo.GitHub && errors.Is(err, errIsDir):
			msg = fmt.Sprintf(msgGitHubDir, filePath, alias, repo.Version)
		case repo.GitHub:
			msg = fmt.Sprintf(`Could not find %s in repository %s hosted on https://github.com/ using commit %s. GitHub reported the error, "Not Found"`, filePath, alias, repo.Version)
		case repo.URL == "": // azplint doesn't know where the repository is
			msg = fmt.Sprintf("File %s not found in the repository.", filePath)
		}
		return "", nil, false, env.fileError(env.File, &endError{msg})
	}
	env.shared.read[p] = true
	root, secondDocument, err = decodeFile(data)
	if err == io.EOF {
		// The server is left with nothing, and fails in the file that refers
		// to it.
		return "", nil, false, errors.Join(env.fileError(p, errNoDocument), env.fileError(env.File, errObjectReference))
	}
	if e, ok := errors.AsType[*YAMLError](err); ok {
		e.File = p
	}
	if err != nil {
		return "", nil, false, err
	}
	return p, root, secondDocument, nil
}

// errNoDocument is the server's error for a file without a document: empty, or
// only comments.
var errNoDocument = serverErrorf("Expected document start parse event")

// errStreamEnd is the server's error for a file with a second document.
var errStreamEnd = &endError{"Expected stream end parse event"}

// documentStartRE finds a line that starts a document.
var documentStartRE = regexp.MustCompile(`(?m)^---(\s|$)`)

// hasSecondDocument reports whether data starts a document after the first:
// a --- that isn't the one the first starts with, after comments, blank lines
// and directives.
func hasSecondDocument(data []byte) bool {
	starts := len(documentStartRE.FindAllIndex(data, -1))
	for line := range strings.Lines(string(data)) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "%") {
			continue
		}
		if documentStartRE.MatchString(line) {
			starts-- // the first document's own
		}
		break
	}
	return starts > 0
}

// decodeFile reads the one document of a file and returns its root, with the
// plain scalars that span lines marked and ${{ 'text' }} replaced. A file
// without a document is io.EOF; a syntax error a *YAMLError.
//
// secondDocument reports a second document, whole or not, which the server
// lists after the errors of the first (ltpl_*_second_doc_*). Text after the
// document without --- is a syntax error.
func decodeFile(data []byte) (root *yaml.Node, secondDocument bool, err error) {
	data = validUTF8(data) // what isn't UTF-8 is replaced, as the server does
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, second yaml.Node
	if err := dec.Decode(&doc); err == io.EOF {
		return nil, false, err
	} else if err != nil {
		return nil, false, &YAMLError{Err: err}
	}
	if err := dec.Decode(&second); err != io.EOF {
		if err != nil && !hasSecondDocument(data) {
			return nil, false, &YAMLError{Err: err}
		}
		secondDocument = true
	}
	root = doc.Content[0]
	markPlain(root)
	replaceLiterals(root)
	return root, secondDocument, nil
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
		case mode.IsDir():
			return nil, errIsDir
		}
	}
	return nil, fs.ErrNotExist
}

// errIsDir: the file is a directory.
var errIsDir = fmt.Errorf("is a directory: %w", fs.ErrNotExist)

// resources is a resources section with repositories.
type resources struct {
	node *yaml.Node
	// extended: of a template the pipeline extends. Its errors are in the
	// pipeline's file.
	extended bool
}

// addRepositories makes the repositories of a resources section usable in
// references to templates. An alias that repeats, ignoring case, is the
// first.
func (env *Env) addRepositories(res *yaml.Node, extended bool) {
	list := child(res, "repositories")
	if list == nil || list.Kind != yaml.SequenceNode {
		return
	}
	env.shared.resources = append(env.shared.resources, resources{res, extended})
	for _, item := range list.Content {
		alias := child(item, "repository")
		if alias == nil || alias.Kind != yaml.ScalarNode {
			continue
		}
		if _, seen := env.shared.repositories[strings.ToUpper(alias.Value)]; !seen {
			env.shared.repositories[strings.ToUpper(alias.Value)] = item
		}
	}
}

// errNoRepository: a template refers to a repository that resources don't
// have. The server gives it alone, also in a value of a parameter of type
// step and the like (dfz_steplist_param_repo_undeclared).
type errNoRepository struct{ error }

// repository opens the repository of an alias. Before the first, the server
// checks every repository of resources, and what fails there is the only
// error, in no file.
func (env *Env) repository(alias string) (*Repository, error) {
	key := strings.ToUpper(alias)
	if r, ok := env.shared.opened[key]; ok {
		return r, nil
	}
	item, ok := env.shared.repositories[key]
	if !ok {
		return nil, env.fileError(env.File, errNoRepository{serverErrorf("No repository found by name %s", alias)})
	}
	for ; env.shared.checkErr == nil && env.shared.checkedUpTo < len(env.shared.resources); env.shared.checkedUpTo++ {
		res := env.shared.resources[env.shared.checkedUpTo]
		err := env.checkRepositories(res.node)
		switch {
		case hasExpressionIn(child(res.node, "repositories")):
			// The server evaluates them first.
			env.shared.checkErr = notImplemented("a template in a repository whose resource holds an expression")
		case isNotImplemented(err):
			env.shared.checkErr = err
		case err != nil && res.extended:
			env.shared.checkErr = &Error{File: env.shared.root, Err: &endError{err.Error()}}
		case err != nil:
			env.shared.checkErr = &endError{err.Error()}
		}
	}
	if env.shared.checkErr != nil {
		return nil, env.shared.checkErr
	}
	if env.OpenRepository == nil {
		return nil, notImplemented("a template in another repository")
	}
	r, err := env.OpenRepository(RepositoryResource{
		Alias: alias, Type: text(item, "type"), Name: text(item, "name"),
		Ref: text(item, "ref"), Endpoint: text(item, "endpoint"),
	})
	if _, ok := errors.AsType[ServerError](err); ok { // such as a ref that isn't there: it ends the list
		return nil, env.fileError(env.File, &endError{err.Error()})
	}
	if err != nil { // not the server's: the files couldn't be had
		return nil, err
	}
	env.shared.opened[key] = r
	return r, nil
}
