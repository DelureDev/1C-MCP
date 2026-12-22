//go:build !windows

package developer

import "context"

func Discover(string) (Platform, *fault)                                { return Platform{}, platformMissing }
func runProcess(context.Context, string, []string, string) (int, error) { return -1, platformMissing }
