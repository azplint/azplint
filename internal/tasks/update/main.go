// Command update writes tasks.json from the tasks of an Azure DevOps
// organization. Run it from the root of azplint:
//
//	AZURE_DEVOPS_ORG=https://dev.azure.com/name AZURE_DEVOPS_TOKEN=... go run ./internal/tasks/update
//
// Tasks that the organization has from extensions are left out.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/azplint/azplint/internal/tasks"
)

const listFile = "internal/tasks/tasks.json"

// minTasks is fewer than any organization has: with less, something is wrong
// with the answer.
const minTasks = 100

func main() {
	if err := update(os.Getenv("AZURE_DEVOPS_ORG"), os.Getenv("AZURE_DEVOPS_TOKEN")); err != nil {
		fmt.Fprintln(os.Stderr, "update:", err)
		os.Exit(1)
	}
}

func update(org, token string) error {
	if org == "" || token == "" {
		return errors.New("AZURE_DEVOPS_ORG and AZURE_DEVOPS_TOKEN must be set")
	}
	answer, err := getTasks(org, token)
	if err != nil {
		return err
	}
	if len(answer) < minTasks {
		return fmt.Errorf("the server gave %d tasks, want at least %d", len(answer), minTasks)
	}
	var versions []tasks.Version
	for _, t := range answer {
		if t.ContributionIdentifier == "" {
			versions = append(versions, t.version())
		}
	}
	data, err := tasks.Write(versions)
	if err != nil {
		return err
	}
	return os.WriteFile(listFile, data, 0o644)
}

// task is a version of a task in the server's answer.
type task struct {
	ID, Name               string
	Version                struct{ Major int }
	RunsOn                 []string
	Deprecated             bool
	RetiredDate            string // 2024-01-31T00:00:00Z
	Execution              map[string]any
	Inputs                 []input
	DataSourceBindings     []struct{ Target string } // inputs whose options come from a service
	ContributionIdentifier string                    // the extension it is from
}

type input struct {
	Name, Type, DefaultValue, VisibleRule string
	Aliases                               []string
	Required                              bool
	Options                               map[string]string // by value, the text shown for it
	Properties                            map[string]string
}

func getTasks(org, token string) ([]task, error) {
	url := strings.TrimSuffix(org, "/") + "/_apis/distributedtask/tasks?api-version=7.1"
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("AZURE_DEVOPS_ORG isn't a URL")
	}
	req.SetBasicAuth("", token)
	client := &http.Client{Timeout: time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// 203 and 302 are a page to sign in.
		return nil, fmt.Errorf("the server answered %s: is the token valid?", resp.Status)
	}
	var answer struct{ Value []task }
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return nil, fmt.Errorf("the list of tasks: %w", err)
	}
	return answer.Value, nil
}

// version keeps what azplint needs of a task.
func (t task) version() tasks.Version {
	v := tasks.Version{
		ID:         t.ID,
		Name:       t.Name,
		Major:      t.Version.Major,
		Agent:      slices.Contains(t.RunsOn, "Agent"),
		Server:     slices.Contains(t.RunsOn, "Server") || slices.Contains(t.RunsOn, "ServerGate"),
		Deprecated: t.Deprecated,
		Handlers:   slices.Sorted(maps.Keys(t.Execution)),
	}
	v.Retired, _, _ = strings.Cut(t.RetiredDate, "T")
	for _, in := range t.Inputs {
		kept := tasks.Input{
			Name:     in.Name,
			Aliases:  in.Aliases,
			Type:     in.Type,
			Required: in.Required && in.DefaultValue == "" && in.VisibleRule == "",
		}
		if in.Type == "string" {
			kept.Type = ""
		}
		if !t.takesOtherValues(in) {
			kept.Options = slices.Sorted(maps.Keys(in.Options))
		}
		v.Inputs = append(v.Inputs, kept)
	}
	return v
}

// takesOtherValues reports whether an input can have a value that isn't among
// its options.
func (t task) takesOtherValues(in input) bool {
	if in.Type != "pickList" && in.Type != "radio" || strings.EqualFold(in.Properties["EditableOptions"], "true") {
		return true
	}
	for _, binding := range t.DataSourceBindings {
		if binding.Target == in.Name {
			return true
		}
	}
	return false
}
