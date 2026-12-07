package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// parseLayout reads root's layout.env; problems are findings (`<layoutFile>[:<line>]: <message>`), err means it
// is unreadable.
func parseLayout(w world, root string) (layout, []string, error) {
	b, err := os.ReadFile(filepath.Join(root, layoutFile))
	if err != nil {
		return layout{}, nil, err
	}
	return parseLayoutText(w, b)
}

// parseLayoutText is parseLayout on the text of a layout.env; err means a line could not be scanned.
func parseLayoutText(w world, b []byte) (layout, []string, error) {
	l := layout{values: map[string]string{}, lines: map[string]int{}}
	var problems []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; sc.Scan(); n++ {
		if p := l.parseLine(sc.Text(), n); p != "" {
			problems = append(problems, p)
		}
	}
	for _, k := range layoutKeys {
		if l.lines[k] == 0 && !slices.Contains(optionalKeys, k) {
			problems = append(problems, fmt.Sprintf("%s: missing %s", layoutFile, k))
		}
	}
	if len(problems) == 0 {
		problems = l.applyStack(w.lookupEnv)
	}
	return l, problems, sc.Err()
}

// parseLine records line n of a layout.env in l, or returns why it cannot ("" for a comment or blank line).
func (l layout) parseLine(line string, n int) string {
	m := layoutLineRE.FindStringSubmatch(line)
	switch {
	case layoutSkipRE.MatchString(line):
	case m == nil, m[2] == "" && !slices.Contains(emptyKeys, m[1]):
		return fmt.Sprintf("%s:%d: not KEY=value (no spaces, quotes, $ or empty list entries)", layoutFile, n)
	case !slices.Contains(layoutKeys, m[1]):
		return fmt.Sprintf("%s:%d: unknown key %s (known: %s)", layoutFile, n, m[1], strings.Join(layoutKeys, " "))
	case l.lines[m[1]] != 0:
		return fmt.Sprintf("%s:%d: %s set twice", layoutFile, n, m[1])
	default:
		l.values[m[1]], l.lines[m[1]] = m[2], n
	}
	return ""
}
