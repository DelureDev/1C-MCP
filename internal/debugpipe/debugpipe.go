// Package debugpipe provides private, local stream connections for debug hosts.
// IDs must be fresh lowercase UUIDs. The Windows transport is a named pipe;
// it never listens on TCP. Possession of an ID is not an authentication scheme.
package debugpipe

import (
	"errors"
	"net"
)

var errInvalidID = errors.New("debugpipe: expected a lowercase UUID")

func pipeName(id string) (string, error) {
	if len(id) != 36 {
		return "", errInvalidID
	}
	for i := range id {
		c := id[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return "", errInvalidID
			}
		} else if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", errInvalidID
		}
	}
	return `\\.\pipe\onec-mcp-debug-` + id, nil
}

type address string

func (a address) Network() string { return "debugpipe" }
func (a address) String() string  { return string(a) }

var _ net.Addr = address("")
