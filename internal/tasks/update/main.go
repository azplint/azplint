// Command update writes tasks.json from the tasks of an Azure DevOps
// organization. Run it from the root of azplint:
//
//	AZURE_DEVOPS_ORG=https://dev.azure.com/name AZURE_DEVOPS_TOKEN=... go run ./internal/tasks/update
//
// The organization must be on https. Tasks that it has from extensions are
// left out.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/azplint/azplint/internal/azdo"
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
	client, err := azdo.New(org, "", token)
	if err != nil {
		return err
	}
	versions, _, err := client.Tasks(false, 0) // without those of extensions
	if err != nil {
		return err
	}
	if len(versions) < minTasks {
		return fmt.Errorf("the server gave %d tasks, want at least %d", len(versions), minTasks)
	}
	data, err := tasks.Write(versions)
	if err != nil {
		return err
	}
	return os.WriteFile(listFile, data, 0o644) //nolint:gosec // G306: a file of the repository, readable by all
}
