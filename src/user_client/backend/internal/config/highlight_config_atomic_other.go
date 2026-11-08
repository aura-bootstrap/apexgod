//go:build !windows

package config

import "os"

func replaceHighlightConfigFile(source, target string) error { return os.Rename(source, target) }
