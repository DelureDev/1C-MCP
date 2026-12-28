//go:build !windows

package developer

import "context"

func identifyBinary(path, name string) (Platform, *fault) { return Platform{}, platformMissing }
func runLocalProcess(context.Context, string, []string, string, bool) (int, error) {
	return -1, platformMissing
}

func Discover(string) (Platform, *fault)                                { return Platform{}, platformMissing }
func runProcess(context.Context, string, []string, string) (int, error) { return -1, platformMissing }
