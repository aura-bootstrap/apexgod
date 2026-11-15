package modelclient

import "testing"

func TestChannelPortAndBaseURL(t *testing.T) {
	t.Setenv(BaseURLEnv, "")
	for ch, port := range map[string]int{"user": 18121, "dev": 18122, "admin": 18120, "": 18120} {
		if got := ChannelPort(ch); got != port {
			t.Fatalf("ChannelPort(%q) = %d, want %d", ch, got, port)
		}
	}
	if got := ChannelBaseURL("user"); got != "http://127.0.0.1:18121" {
		t.Fatalf("user base = %s", got)
	}
	t.Setenv(BaseURLEnv, "http://127.0.0.1:19999")
	if got := ChannelBaseURL("dev"); got != "http://127.0.0.1:19999" {
		t.Fatalf("env override = %s", got)
	}
}