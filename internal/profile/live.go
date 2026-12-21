package profile

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const LiveFormat = "onec-live/v1"

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)
var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func CanonicalEndpoint(raw string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Opaque != "" || u.RawPath != "" || strings.ContainsAny(raw, "\\\r\n\t ") {
		return "", Invalid
	}
	if len(raw) > 1024 || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(u.Path, "\\\r\n\t") || strings.Contains(u.Path, "//") || strings.Contains(raw, "#") {
		return "", Invalid
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return "", Invalid
		}
	}
	u.Host = strings.ToLower(u.Host)
	if u.Port() == "443" {
		u.Host = u.Hostname()
		if strings.Contains(u.Host, ":") {
			u.Host = "[" + u.Host + "]"
		}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	for _, s := range strings.Split(u.Path, "/") {
		if s == "." || s == ".." {
			return "", Invalid
		}
	}
	return u.String(), nil
}

func CredentialTarget(b LiveBase) string {
	return fmt.Sprintf("onec-mcp/live/%x", sha256.Sum256([]byte(b.ID+"\x00"+b.Endpoint+"\x00"+b.Instance+"\x00"+b.User)))
}

func ValidateLive(p Profile) error {
	if p.Format != LiveFormat || p.Persona != "" || len(p.Bases) != 0 || len(p.LiveBases) == 0 || len(p.LiveBases) > 32 {
		return Invalid
	}
	seen := map[string]bool{}
	instances := map[string]bool{}
	endpoints := map[string]bool{}
	const zero = "00000000-0000-0000-0000-000000000000"
	for _, b := range p.LiveBases {
		u, e := CanonicalEndpoint(b.Endpoint)
		if e != nil || u != b.Endpoint || !identifier.MatchString(b.ID) ||
			strings.TrimSpace(b.Label) == "" || utf8.RuneCountInString(b.Label) > 128 || strings.IndexFunc(b.Label, unicode.IsControl) >= 0 ||
			b.User == zero || b.Instance == zero || instances[b.Instance] || endpoints[b.Endpoint] ||
			!uuid.MatchString(b.Instance) || !uuid.MatchString(b.User) || b.Credential != CredentialTarget(b) || seen[b.ID] {
			return Invalid
		}
		seen[b.ID] = true
		instances[b.Instance] = true
		endpoints[b.Endpoint] = true
	}
	return nil
}
