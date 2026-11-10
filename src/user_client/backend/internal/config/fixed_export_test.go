package config

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestFixedExportRuntimeNotSerialized(t *testing.T) {
	c := Default()
	before, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	c.FixedExportDurationSec = 37
	after, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("runtime duration changed JSON/canonical bytes")
	}
	var decoded Config
	if err := json.Unmarshal([]byte(`{"FixedExportDurationSec":60,"fixed_export_duration_sec":60,"project":"t"}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.FixedExportDurationSec != 0 {
		t.Fatal("JSON injected runtime duration")
	}
	coreBefore, _ := json.Marshal(DefaultCoreProfile())
	core := DefaultCoreProfile()
	merged := MergeCore(c, core)
	coreAfter, _ := json.Marshal(core)
	if merged.FixedExportDurationSec != 37 || !bytes.Equal(coreBefore, coreAfter) {
		t.Fatal("merge lost runtime field or changed core")
	}
}
