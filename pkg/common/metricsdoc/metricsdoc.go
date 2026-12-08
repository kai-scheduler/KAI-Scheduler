// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package metricsdoc compares the metrics a component registers with the ones
// listed for it in docs/metrics/METRICS.md, so that each component's tests can
// keep its own section of the doc in sync with the code.
package metricsdoc

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var metricNameCell = regexp.MustCompile("^\\|\\s*`([^`]+)`\\s*\\|")

// Check compares the metrics created with promauto.New* calls in metricsFile
// with the names in the "Metric Name" tables under the given level-2 heading of
// docPath. It returns an error naming every registered metric missing from that
// section and every documented metric that is no longer registered.
func Check(metricsFile, docPath, section string) error {
	registered, err := registeredMetricNames(metricsFile)
	if err != nil {
		return err
	}
	if len(registered) == 0 {
		return fmt.Errorf("no promauto metrics found in %s", metricsFile)
	}
	documented, err := documentedMetricNames(docPath, section)
	if err != nil {
		return err
	}

	var errs []error
	if missing := difference(registered, documented); len(missing) > 0 {
		errs = append(errs, fmt.Errorf("metrics registered in %s but missing from the %q section of %s: %v",
			metricsFile, section, docPath, missing))
	}
	if stale := difference(documented, registered); len(stale) > 0 {
		errs = append(errs, fmt.Errorf("metrics listed in the %q section of %s but not registered in %s: %v",
			section, docPath, metricsFile, stale))
	}
	return errors.Join(errs...)
}

// registeredMetricNames returns the Name of every metric created with a
// promauto.New* call in the given Go file.
func registeredMetricNames(path string) ([]string, error) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, path, nil, 0)
	if err != nil {
		return nil, err
	}

	var names []string
	var inspectErr error
	ast.Inspect(file, func(node ast.Node) bool {
		if inspectErr != nil {
			return false
		}
		call, ok := node.(*ast.CallExpr)
		if !ok || !isPromautoCall(call) {
			return true
		}
		name, err := promautoMetricName(fileSet, call)
		if err != nil {
			inspectErr = err
			return false
		}
		names = append(names, name)
		return true
	})
	if inspectErr != nil {
		return nil, inspectErr
	}
	return names, nil
}

func isPromautoCall(call *ast.CallExpr) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "promauto" && strings.HasPrefix(selector.Sel.Name, "New")
}

// promautoMetricName returns the Name field of the options literal passed to a
// promauto.New* call. A name that isn't a string literal is an error, so new
// metrics can't silently skip the check.
func promautoMetricName(fileSet *token.FileSet, call *ast.CallExpr) (string, error) {
	if len(call.Args) == 0 {
		return "", fmt.Errorf("promauto call without options at %s", fileSet.Position(call.Pos()))
	}
	opts, ok := call.Args[0].(*ast.CompositeLit)
	if !ok {
		return "", fmt.Errorf("promauto options are not a literal at %s", fileSet.Position(call.Pos()))
	}
	for _, element := range opts.Elts {
		field, ok := element.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if key, ok := field.Key.(*ast.Ident); !ok || key.Name != "Name" {
			continue
		}
		value, ok := field.Value.(*ast.BasicLit)
		if !ok || value.Kind != token.STRING {
			return "", fmt.Errorf("metric name is not a string literal at %s", fileSet.Position(field.Pos()))
		}
		return strconv.Unquote(value.Value)
	}
	return "", fmt.Errorf("promauto options without a Name at %s", fileSet.Position(call.Pos()))
}

// documentedMetricNames returns the names in the first column of the
// "Metric Name" tables under the given level-2 heading of the metrics doc.
func documentedMetricNames(path, section string) ([]string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var names []string
	inSection, inMetricTable, foundSection := false, false, false
	for _, line := range strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "## ") {
			inSection = strings.TrimSpace(strings.TrimPrefix(line, "## ")) == section
			foundSection = foundSection || inSection
			inMetricTable = false
			continue
		}
		if !inSection {
			continue
		}
		if !strings.HasPrefix(line, "|") {
			inMetricTable = false
			continue
		}
		if strings.HasPrefix(line, "| Metric Name") {
			inMetricTable = true
			continue
		}
		if match := metricNameCell.FindStringSubmatch(line); inMetricTable && match != nil {
			names = append(names, match[1])
		}
	}
	if !foundSection {
		return nil, fmt.Errorf("section %q not found in %s", section, path)
	}
	return names, nil
}

// difference returns the names in a that are not in b.
func difference(a, b []string) []string {
	inB := make(map[string]bool, len(b))
	for _, name := range b {
		inB[name] = true
	}
	var missing []string
	for _, name := range a {
		if !inB[name] {
			missing = append(missing, name)
		}
	}
	return missing
}
