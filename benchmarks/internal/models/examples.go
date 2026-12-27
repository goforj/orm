package models

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// examples extracts executed workloads without reformatting their displayed source.
func examples(dir string) (map[string]map[string]string, error) {
	sources := make(map[string]string)
	read := func(name string) (string, error) {
		if source, ok := sources[name]; ok {
			return source, nil
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		sources[name] = string(data)
		return string(data), nil
	}
	result := make(map[string]map[string]string, len(clients))
	for _, client := range clients {
		result[client] = make(map[string]string, len(operations))
		for _, op := range operations {
			code, err := implementation(read, client, op)
			if err != nil {
				return nil, fmt.Errorf("example %s/%s: %w", client, op, err)
			}
			result[client][op] = code
		}
	}
	return result, nil
}

// implementation retains source layout so displayed examples track the timed code.
func implementation(read func(string) (string, error), client, op string) (string, error) {
	if op == "mixed" {
		cycle, err := exampleFunction(read, "main.go", "mixed")
		if err != nil {
			return "", err
		}
		parts := []string{dedent(cycle)}
		for _, key := range []string{"find", "update"} {
			code, err := implementation(read, client, key)
			if err != nil {
				return "", err
			}
			parts = append(parts, "// "+key+"\n"+code)
		}
		return strings.Join(parts, "\n\n"), nil
	}
	file, name := "main.go", ""
	switch client {
	case "raw":
		name = "raw"
	case "orm":
		name = "native"
	case "gorm":
		name = "gormClient"
	case "bun", "ent", "laravel":
		file, name = client+".go", client+"Client"
	default:
		return "", fmt.Errorf("unknown client %q", client)
	}
	source, err := exampleFunction(read, file, name)
	if err != nil {
		return "", err
	}
	if client == "orm" && op == "nested" {
		_, body, ok := strings.Cut(source, "if op == \"nested\" {")
		if !ok {
			return "", fmt.Errorf("missing workload %s/%s", client, op)
		}
		body, _, ok = strings.Cut(body, "\n\t\t}")
		if !ok {
			return "", fmt.Errorf("unterminated workload %s/%s", client, op)
		}
		return dedent(body), nil
	}
	lines := strings.Split(source, "\n")
	start, end := -1, -1
	for i, line := range lines {
		if start < 0 {
			if strings.HasPrefix(line, "\t\tcase ") && strings.Contains(line, `"`+op+`"`) {
				start = i
			}
		} else if strings.HasPrefix(line, "\t\tcase ") || strings.HasPrefix(line, "\t\t}") {
			end = i
			break
		}
	}
	if start < 0 {
		return "", fmt.Errorf("missing workload %s/%s", client, op)
	}
	if end < 0 {
		return "", fmt.Errorf("unterminated workload %s/%s", client, op)
	}
	body := dedent(strings.Join(lines[start+1:end], "\n"))
	if client != "orm" {
		return body, nil
	}
	var setup []string
	for _, line := range lines {
		if strings.HasPrefix(line, "\t\tq := ") || (strings.HasPrefix(line, "\t\tp := ") && strings.Contains(body, "p.")) {
			setup = append(setup, line)
		}
	}
	return dedent(strings.Join(setup, "\n")) + "\n" + body, nil
}

// exampleFunction uses the same top-level boundaries as the executable client sources.
func exampleFunction(read func(string) (string, error), file, name string) (string, error) {
	source, err := read(file)
	if err != nil {
		return "", err
	}
	_, body, ok := strings.Cut(source, "func "+name+"(")
	if !ok {
		return "", fmt.Errorf("missing function %s in %s", name, file)
	}
	body, _, ok = strings.Cut(body, "\n}")
	if !ok {
		return "", fmt.Errorf("unterminated function %s in %s", name, file)
	}
	if name == "mixed" {
		_, body, ok = strings.Cut(body, ") run {")
		if !ok {
			return "", fmt.Errorf("missing mixed function body in %s", file)
		}
	}
	return body, nil
}

// dedent preserves relative indentation and removes the source block's outer whitespace.
func dedent(code string) string {
	code = strings.TrimRightFunc(strings.TrimPrefix(code, "\n"), unicode.IsSpace)
	lines := strings.Split(code, "\n")
	indent := len(lines[0]) - len(strings.TrimLeftFunc(lines[0], unicode.IsSpace))
	for i, line := range lines {
		lines[i] = line[min(indent, len(line)):]
	}
	return strings.Join(lines, "\n")
}
