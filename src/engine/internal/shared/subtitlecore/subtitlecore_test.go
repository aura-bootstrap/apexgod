package subtitlecore

import (
	"context"
	"testing"
)

func TestPublicContractAndCancellation(t *testing.T) {
	if AlgorithmVersion == "" {
		t.Fatal("empty algorithm version")
	}
	o := DefaultOptions()
	if o.Engine != "temporal" || !o.Motion || !o.Alpha || !o.Grain || o.BandStart != .58 {
		t.Fatalf("defaults=%+v", o)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Remove(ctx, RemoveRequest{}, o, nil); err != context.Canceled {
		t.Fatalf("Remove cancellation=%v", err)
	}
	if _, err := Verify(ctx, "", o); err != context.Canceled {
		t.Fatalf("Verify cancellation=%v", err)
	}
}
