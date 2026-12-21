// Command update asks Azure DevOps about the cases of cases/ and writes its
// answers, masked, as their expected results. Run it from the root of
// azplint, for all the cases or those whose names start with a prefix:
//
//	go run ./internal/capture/update [-j 4] [template/gen/steps ...]
//
// It reads AZURE_DEVOPS_ORG (https://dev.azure.com/name), AZURE_DEVOPS_PROJECT,
// AZURE_DEVOPS_TOKEN (Build: Read & execute; Code: Read & write),
// CAPTURE_PIPELINE (the id of a pipeline of the project's repository) and
// CAPTURE_NAMES (the real names the cases mask, as capture.Names in JSON).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/azplint/azplint/internal/capture"
)

func main() {
	jobs := flag.Int("j", 4, "requests at once")
	flag.Parse()
	if err := run(*jobs, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "update:", err)
		os.Exit(1)
	}
}

func run(jobs int, prefixes []string) error {
	org, project, token := os.Getenv("AZURE_DEVOPS_ORG"), os.Getenv("AZURE_DEVOPS_PROJECT"), os.Getenv("AZURE_DEVOPS_TOKEN")
	if org == "" || project == "" || token == "" {
		return errors.New("AZURE_DEVOPS_ORG, AZURE_DEVOPS_PROJECT and AZURE_DEVOPS_TOKEN must be set")
	}
	if !strings.HasPrefix(org, "https://") {
		return errors.New("AZURE_DEVOPS_ORG: want https://dev.azure.com/name")
	}
	pipeline, err := strconv.Atoi(os.Getenv("CAPTURE_PIPELINE"))
	if err != nil {
		return errors.New("CAPTURE_PIPELINE: want the id of a pipeline")
	}
	var names capture.Names
	if err := json.Unmarshal([]byte(os.Getenv("CAPTURE_NAMES")), &names); err != nil {
		return fmt.Errorf("CAPTURE_NAMES: %w", err)
	}
	return capture.Run(capture.Config{
		Org: strings.TrimSuffix(org, "/"), Project: project, Pipeline: pipeline, Token: token,
		Names: names, Cases: "cases", Prefixes: prefixes, Jobs: jobs, Log: os.Stdout,
	})
}
