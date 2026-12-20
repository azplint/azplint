// Command update writes internal/schema/units.txt from the YAML schema of an
// Azure DevOps organization. Run it from the root of azplint:
//
//	AZURE_DEVOPS_ORG=https://dev.azure.com/name AZURE_DEVOPS_TOKEN=... go run ./internal/schema/update
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/azplint/azplint/internal/azdo"
	"github.com/azplint/azplint/internal/schema"
)

const unitsFile = "internal/schema/units.txt"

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
	data, err := client.YAMLSchema()
	if err != nil {
		return err
	}
	units, err := schema.Units(data)
	if err != nil {
		return err
	}
	if len(units) < schema.MinUnits {
		return fmt.Errorf("the schema gave %d units, want at least %d", len(units), schema.MinUnits)
	}
	return os.WriteFile(unitsFile, []byte(strings.Join(units, "\n")+"\n"), 0o644) //nolint:gosec // G306: a file of the repository, readable by all
}
