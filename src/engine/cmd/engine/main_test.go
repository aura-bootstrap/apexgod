package main

import (
	"reflect"
	"testing"
)

func TestExtractChannel(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		value  string
		remain []string
	}{
		{[]string{"engine.exe", "-serve", "-channel", "user"}, "user", []string{"engine.exe", "-serve"}},
		{[]string{"engine.exe", "-channel=dev", "-serve"}, "dev", []string{"engine.exe", "-serve"}},
		{[]string{"engine.exe", "--channel", "admin", "-port", "0"}, "admin", []string{"engine.exe", "-port", "0"}},
		{[]string{"engine.exe", "-serve"}, "", []string{"engine.exe", "-serve"}},
	} {
		value, remain := extractChannel(tc.args)
		if value != tc.value || !reflect.DeepEqual(remain, tc.remain) {
			t.Fatalf("extractChannel(%v) = %q, %v", tc.args, value, remain)
		}
	}
}