package approvaltest

import (
	"fmt"
	"regexp"
)

var (
	operationIDRE = regexp.MustCompile(`^[a-z][A-Za-z0-9]*$`)
	// caseRE is lower case only: two cases differing in case alone would be one file on macOS.
	caseRE = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// Option changes what Verify pins.
type Option func(*options)

type options struct{ caseName string }

// Case names one of several responses an operation returns with the same status (two different 404s, say):
// the file becomes <operationId>.<status>.<name>.json. name is lower-case kebab-case.
func Case(name string) Option { return func(o *options) { o.caseName = name } }

// fileName is the approved file's name: <operationId>.<status>[.<case>].json.
func fileName(operationID string, status int, opts []Option) (string, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if !operationIDRE.MatchString(operationID) {
		return "", fmt.Errorf("%q is not a camelCase operationId from api/openapi.yaml", operationID)
	}
	name := fmt.Sprintf("%s.%d", operationID, status)
	if o.caseName != "" {
		if !caseRE.MatchString(o.caseName) {
			return "", fmt.Errorf("case %q is not lower-case kebab-case", o.caseName)
		}
		name += "." + o.caseName
	}
	return name + ".json", nil
}
