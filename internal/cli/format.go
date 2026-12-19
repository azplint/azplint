package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/azplint/azplint/internal/lint"
)

// The formats of lint's output (--format):
//   - text, for people, and for editors and problem matchers that read
//     file:line:col;
//   - github, for a step of GitHub Actions: workflow commands that put each
//     finding on its line of the pull request;
//   - azure, for a step of Azure Pipelines: ##vso[task.logissue] lines that
//     put each finding in the run's summary with its file and line;
//   - json, for scripts;
//   - sarif (2.1.0), for GitHub code scanning and other SARIF viewers.
//
// text, github and azure print a finding repeated at one place once
// (collapse); json and sarif keep them all. json lists the suppressed ones
// too; sarif leaves them out: GitHub code scanning opens an alert for a result
// whatever its suppressions say (probed with kind inSource, and with status
// accepted).
var formats = []string{"text", "github", "azure", "json", "sarif"}

// writeFormat prints the findings, named and sorted as writeFindings does, in
// format.
func writeFormat(w io.Writer, format string, res lint.Result) error {
	// A write that fails is an error (Flush), not findings lost with exit
	// code 0.
	b := bufio.NewWriter(w)
	switch format {
	case "github":
		for _, f := range collapse(res.Findings) {
			// ::error file=f,line=1,col=2,title=rule::message
			props := "file=" + ghProperty(f.File)
			if f.Line > 0 {
				props += fmt.Sprintf(",line=%d,col=%d", f.Line, f.Col)
			}
			props += ",title=" + ghProperty(f.Rule)
			fmt.Fprintf(b, "::%s %s::%s\n", f.Severity, props, ghData(withWhere(f)))
		}
	case "azure":
		for _, f := range collapse(res.Findings) {
			// The agent shows the issue as "file(line,col): error rule:
			// message", so the rule isn't repeated. Without a line it shows
			// "file(,): ...", so the file goes in the message then.
			props := "type=" + string(f.Severity)
			msg := withWhere(f)
			if f.Line > 0 {
				props += fmt.Sprintf(";sourcepath=%s;linenumber=%d;columnnumber=%d;code=%s",
					vsoProperty(f.File), f.Line, f.Col, vsoProperty(f.Rule))
			} else {
				msg = f.File + ": " + f.Rule + ": " + msg
			}
			fmt.Fprintf(b, "##vso[task.logissue %s]%s\n", props, vsoData(msg))
		}
	case "json":
		if err := encode(b, struct {
			Findings   []jsonFinding `json:"findings"`
			Suppressed []jsonFinding `json:"suppressed"`
		}{toJSON(res.Findings), toJSON(res.Suppressed)}); err != nil {
			return err
		}
	case "sarif":
		if err := encode(b, sarif(res)); err != nil {
			return err
		}
	default:
		for _, f := range collapse(res.Findings) {
			place := f.File
			if f.Line > 0 {
				place = fmt.Sprintf("%s:%d:%d", f.File, f.Line, f.Col)
			}
			fmt.Fprintf(b, "%s: %s: %s: %s\n", place, f.Severity, f.Rule, withWhere(f))
		}
	}
	return b.Flush()
}

// withWhere is a finding's message after its pipeline and its where, if it
// has them: [prod] job 'deploy': ...
func withWhere(f lint.Finding) string {
	where := f.Where
	if f.Pipeline != "" {
		where = strings.TrimSpace("[" + f.Pipeline + "] " + where)
	}
	if where == "" {
		return f.Message
	}
	return where + ": " + f.Message
}

// encode writes v as indented JSON, with < and > as they are.
func encode(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// ghData escapes the message of a GitHub workflow command, as the runner
// unescapes it: % first, then CR and LF.
func ghData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

// ghProperty escapes a property value of a GitHub workflow command: as data,
// and : and , too, which end it.
func ghProperty(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C").Replace(s)
}

// vsoData escapes the message of an Azure Pipelines logging command, as the
// agent unescapes it: % first, then CR and LF.
func vsoData(s string) string {
	return strings.NewReplacer("%", "%AZP25", "\r", "%0D", "\n", "%0A").Replace(s)
}

// vsoProperty escapes a property value of a logging command: as data, and ;
// and ] too, which end a property and the properties.
func vsoProperty(s string) string {
	return strings.NewReplacer("%", "%AZP25", "\r", "%0D", "\n", "%0A", ";", "%3B", "]", "%5D").Replace(s)
}

// jsonFinding is a finding in --format json.
type jsonFinding struct {
	File       string `json:"file"`
	Repository string `json:"repository,omitempty"` // the alias of another repository
	Line       int    `json:"line,omitempty"`
	Column     int    `json:"column,omitempty"`
	Severity   string `json:"severity"`
	Rule       string `json:"rule"`
	Where      string `json:"where,omitempty"`
	Message    string `json:"message"`
	Pipeline   string `json:"pipeline,omitempty"` // its name in the configuration
}

func toJSON(found []lint.Finding) []jsonFinding {
	out := []jsonFinding{} // [], not null, when there are none
	for _, f := range found {
		out = append(out, jsonFinding{f.File, f.Repository, f.Line, f.Col, string(f.Severity), f.Rule, f.Where, f.Message, f.Pipeline})
	}
	return out
}

// sarif gives the findings as a SARIF 2.1.0 log with one run.
func sarif(res lint.Result) any {
	type m = map[string]any
	var rules []m
	index := map[string]int{}
	for _, r := range slices.Concat(lint.Rules, []string{lint.InvalidPipeline}) {
		level := "warning"
		if r == lint.InvalidPipeline {
			level = "error"
		}
		index[r] = len(rules)
		rules = append(rules, m{
			"id":                   r,
			"shortDescription":     m{"text": lint.RuleHelp[r]},
			"defaultConfiguration": m{"level": level},
		})
	}
	results := []m{}
	for _, f := range res.Findings {
		loc := m{"artifactLocation": m{"uri": sarifURI(f.File, f.Repository != "")}}
		if f.Line > 0 {
			loc["region"] = m{"startLine": f.Line, "startColumn": f.Col}
		}
		r := m{
			"ruleId":    f.Rule,
			"ruleIndex": index[f.Rule],
			"level":     string(f.Severity),
			"message":   m{"text": withWhere(f)},
			"locations": []m{{"physicalLocation": loc}},
		}
		if f.Pipeline != "" {
			r["properties"] = m{"pipeline": f.Pipeline}
		}
		results = append(results, r)
	}
	driver := m{"name": "azplint", "informationUri": "https://github.com/azplint/azplint", "version": buildVersion(), "rules": rules}
	return m{
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json",
		"version": "2.1.0",
		"runs":    []m{{"tool": m{"driver": driver}, "results": results}},
	}
}

// sarifURI gives a file's name as a URI reference: a path from the working
// directory as it is, escaped; a full path as a file URI. A file of another
// repository (other) keeps the server's name, /path@alias, without its slash.
func sarifURI(file string, other bool) string {
	esc := strings.NewReplacer("%", "%25", " ", "%20", "@", "%40", "#", "%23", "?", "%3F").Replace
	if !other && filepath.IsAbs(filepath.FromSlash(file)) {
		return "file:///" + esc(strings.TrimPrefix(filepath.ToSlash(file), "/"))
	}
	return esc(strings.TrimPrefix(file, "/"))
}
