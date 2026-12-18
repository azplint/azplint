package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azplint/azplint/internal/lint"
)

// TestWriteFormat: each format, the escaping of workflow and logging
// commands, a finding without a line, and the suppressed ones in json only.
func TestWriteFormat(t *testing.T) {
	res := lint.Result{
		Findings: []lint.Finding{
			{Rule: "env-shadowed", Severity: lint.Error, Where: "job 'a', step 1 (Bash@3)", Message: "100% wrong;\nreally]: yes, no", File: "ci/a b.yml", Line: 3, Col: 7},
			{Rule: "deprecated", Severity: lint.Warning, Message: "phases is deprecated.", File: "azure-pipelines.yml"},
		},
		Suppressed: []lint.Finding{
			{Rule: "condition-status", Severity: lint.Warning, Message: "meant", File: "/steps.yml@shared", Line: 2, Col: 5},
		},
	}
	write := func(format string) string {
		var out strings.Builder
		if err := writeFormat(&out, format, res, func(file string) bool { return file == "/steps.yml@shared" }); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	tests := map[string]string{
		"text": "ci/a b.yml:3:7: error: env-shadowed: job 'a', step 1 (Bash@3): 100% wrong;\nreally]: yes, no\n" +
			"azure-pipelines.yml: warning: deprecated: phases is deprecated.\n",
		"github": "::error file=ci/a b.yml,line=3,col=7,title=env-shadowed::job 'a', step 1 (Bash@3): 100%25 wrong;%0Areally]: yes, no\n" +
			"::warning file=azure-pipelines.yml,title=deprecated::phases is deprecated.\n",
		"azure": "##vso[task.logissue type=error;sourcepath=ci/a b.yml;linenumber=3;columnnumber=7;code=env-shadowed]job 'a', step 1 (Bash@3): 100%AZP25 wrong;%0Areally]: yes, no\n" +
			"##vso[task.logissue type=warning]azure-pipelines.yml: deprecated: phases is deprecated.\n",
	}
	for format, want := range tests {
		if got := write(format); got != want {
			t.Errorf("%s:\ngot  %q\nwant %q", format, got, want)
		}
	}

	var j struct{ Findings, Suppressed []jsonFinding }
	if err := json.Unmarshal([]byte(write("json")), &j); err != nil {
		t.Fatal(err)
	}
	if len(j.Findings) != 2 || len(j.Suppressed) != 1 || j.Findings[0].Column != 7 || j.Suppressed[0].Rule != "condition-status" {
		t.Errorf("json: %+v", j)
	}

	var s struct {
		Version string
		Runs    []struct {
			Tool struct {
				Driver struct {
					Name  string
					Rules []struct{ ID string }
				}
			}
			Results []struct {
				RuleID    string
				RuleIndex int
				Level     string
				Locations []struct {
					PhysicalLocation struct {
						ArtifactLocation struct{ URI string }
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(write("sarif")), &s); err != nil {
		t.Fatal(err)
	}
	run := s.Runs[0]
	if s.Version != "2.1.0" || run.Tool.Driver.Name != "azplint" || len(run.Tool.Driver.Rules) != len(lint.Rules)+1 || len(run.Results) != 2 {
		t.Fatalf("sarif: %+v", s)
	}
	for _, r := range run.Results {
		if run.Tool.Driver.Rules[r.RuleIndex].ID != r.RuleID {
			t.Errorf("sarif: %s has ruleIndex %d", r.RuleID, r.RuleIndex)
		}
	}
	uri := func(i int) string { return run.Results[i].Locations[0].PhysicalLocation.ArtifactLocation.URI }
	if uri(0) != "ci/a%20b.yml" || uri(1) != "azure-pipelines.yml" || run.Results[1].Level != "warning" {
		t.Errorf("sarif results: %+v", run.Results)
	}
}

func TestSarifURI(t *testing.T) {
	for _, tt := range []struct {
		file  string
		other bool
		want  string
	}{
		{"ci/a b.yml", false, "ci/a%20b.yml"},
		{"/steps.yml@shared", true, "steps.yml%40shared"},
		{"packages/@scope/ci.yml", false, "packages/%40scope/ci.yml"},
		// Full paths, each on its own system.
		{"C:/x/build.yml", false, "file:///C:/x/build.yml"},
		{"/x/@scope/ci.yml", false, "file:///x/%40scope/ci.yml"},
	} {
		full := strings.HasPrefix(tt.want, "file:")
		if full && !filepath.IsAbs(filepath.FromSlash(tt.file)) {
			continue
		}
		if got := sarifURI(tt.file, tt.other); got != tt.want {
			t.Errorf("sarifURI(%q) = %q, want %q", tt.file, got, tt.want)
		}
	}
}

// failing is a writer that fails, as stdout does when its pipe is closed.
type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("closed") }

// TestWriteError: a write that fails is an error in every format, so lint
// doesn't exit 0 with its findings lost.
func TestWriteError(t *testing.T) {
	res := lint.Result{Findings: []lint.Finding{{Rule: "deprecated", Severity: lint.Warning, Message: "phases is deprecated.", File: "azure-pipelines.yml"}}}
	for _, format := range formats {
		if err := writeFormat(failing{}, format, res, func(string) bool { return false }); err == nil {
			t.Errorf("%s: no error", format)
		}
	}
}
