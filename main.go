// Command azplint expands and lints Azure Pipelines YAML locally.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/azplint/azplint/internal/template"
	"github.com/azplint/azplint/internal/yamlout"
)

const usage = `usage: azplint expand [file]

expand prints the pipeline as Azure Pipelines expands it.
file defaults to azure-pipelines.yml.
`

// The exit codes.
const (
	exitOK          = 0
	exitInvalid     = 1 // the pipeline has an error
	exitFailed      = 2 // wrong usage, or a file that can't be read
	exitUnsupported = 3 // azplint can't expand the pipeline yet
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "help" || arg == "-h" || arg == "--help" {
			fmt.Fprint(stdout, usage)
			return exitOK
		}
	}
	if len(args) == 0 || len(args) > 2 || args[0] != "expand" {
		fmt.Fprint(stderr, usage)
		return exitFailed
	}
	file := "azure-pipelines.yml"
	if len(args) == 2 {
		file = args[1]
	}
	return expand(file, stdout, stderr)
}

func expand(file string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	root, err := template.ReadPipeline(data)
	if err != nil {
		return report(file, err, stderr)
	}
	pipeline, err := template.ExpandPipeline(root, &template.Env{
		File:     "/" + filepath.Base(file),
		WarnTask: func(err error) { fmt.Fprintln(stderr, "warning:", err) },
	})
	if err != nil {
		return report(file, err, stderr)
	}
	if _, err := io.WriteString(stdout, yamlout.Marshal(pipeline)); err != nil {
		fmt.Fprintln(stderr, "azplint:", err)
		return exitFailed
	}
	return exitOK
}

// report prints why a file can't be expanded and returns the exit code.
func report(file string, err error, stderr io.Writer) int {
	if _, ok := errors.AsType[*template.NotImplementedError](err); ok {
		fmt.Fprintln(stderr, err)
		return exitUnsupported
	}
	if _, ok := errors.AsType[*template.YAMLError](err); ok {
		fmt.Fprintf(stderr, "%s: %v\n", file, err)
		return exitInvalid
	}
	fmt.Fprintln(stderr, err)
	return exitInvalid
}
