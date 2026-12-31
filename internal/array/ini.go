package array

import (
	"os"
	"strings"
)

// INI is a file of key="value" lines as emhttp and the webGui write them, by
// section; what comes before the first is in "".
type INI map[string]map[string]string

// ReadINI reads the file name.
func ReadINI(name string) (INI, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return parseINI(string(b)), nil
}

func parseINI(text string) INI {
	out := INI{"": {}}
	in := out[""]
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
			continue
		case line[0] == '[' && strings.HasSuffix(line, "]"):
			in = map[string]string{}
			out[value(line[1:len(line)-1])] = in
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			in[strings.TrimSpace(k)] = value(strings.TrimSpace(v))
		}
	}
	return out
}

var unescaped = strings.NewReplacer(`\"`, `"`, `\\`, `\`)

func value(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return unescaped.Replace(s[1 : len(s)-1])
	}
	return s
}
