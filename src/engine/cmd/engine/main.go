package main

import (
	"fmt"
	"os"
	"strings"

	"fengshen-slicer/engine/internal/adminapp"
	"fengshen-slicer/engine/internal/channel"
	"fengshen-slicer/engine/internal/devapp"
	"fengshen-slicer/engine/internal/userapp"
)

// extractChannel consumes -channel from os.Args so the channel app can parse
// its own flags unchanged.
func extractChannel(args []string) (string, []string) {
	value := ""
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-channel" || arg == "--channel":
			if i+1 < len(args) {
				value = args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "-channel="):
			value = strings.TrimPrefix(arg, "-channel=")
		case strings.HasPrefix(arg, "--channel="):
			value = strings.TrimPrefix(arg, "--channel=")
		default:
			out = append(out, arg)
		}
	}
	return value, out
}

func main() {
	raw, rest := extractChannel(os.Args)
	spec, err := channel.Parse(raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Args = rest
	switch spec.ID {
	case channel.User:
		userapp.Run()
	case channel.Dev:
		devapp.Run()
	case channel.Admin:
		adminapp.Run()
	}
}