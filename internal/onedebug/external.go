package onedebug

import (
	"errors"
	"path"
	"regexp"
	"strings"
)

var localArtifactPath = regexp.MustCompile(`^[A-Za-z]:/[^\x00-\x1f?#%]+\.(?i:epf|erf)$`)

func validExternalURL(s string) bool {
	if !strings.HasPrefix(s, "file://") {
		return false
	}
	p := strings.TrimPrefix(s, "file://")
	p = strings.TrimPrefix(p, "/")
	if !localArtifactPath.MatchString(p) || strings.Contains(p, `\`) || strings.Contains(p, "//") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

// ExternalModule maps an operator-selected local EPF/ERF build to its exported
// metadata UUIDs. It performs no file access, compilation, loading or launch.
// The build must exactly match the exported source used for breakpoint lines.
func ExternalModule(windowsBuildPath, objectID, propertyID string) (Module, error) {
	p := strings.ReplaceAll(windowsBuildPath, `\`, "/")
	m := Module{Type: "ExtMDModule", URL: "file://" + p, ObjectID: objectID, PropertyID: propertyID}
	if path.Ext(p) == "" || !validExternalURL(m.URL) {
		return Module{}, errors.New("explicit absolute Windows EPF/ERF build path required")
	}
	if e := validateModule(m); e != nil {
		return Module{}, e
	}
	return m, nil
}
