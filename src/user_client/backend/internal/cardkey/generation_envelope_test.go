package cardkey

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestGenerationEnvelopeFreshSignedNonceWithoutPublicVerifyTask(t *testing.T) {
	dir := t.TempDir()
	identity, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	kf, err := NewKeyFile(v3TestCard, identity.DeviceID, v3TestKey(), 1, 999, 7)
	if err != nil {
		t.Fatal(err)
	}
	kf.DeviceVersion = deviceIdentityVersion
	kf.DeviceID = identity.DeviceID
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	guard := &Guard{
		ExeDir: dir, Client: &Client{BaseURL: "https://billing.invalid"},
		HardwareFunc: testHardware,
	}
	ref := &V3ConfigRef{Track: "v3", ParamVersion: 4, ContractVersion: 1}
	first, err := guard.GenerationEnvelope(context.Background(), "3.11.11", ref)
	if err != nil {
		t.Fatal(err)
	}
	second, err := guard.GenerationEnvelope(context.Background(), "3.11.11", ref)
	if err != nil {
		t.Fatal(err)
	}
	var a, b envelope
	if err := json.Unmarshal(first, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(second, &b); err != nil {
		t.Fatal(err)
	}
	if a.Auth.Nonce == b.Auth.Nonce || a.Auth.DeviceSignature == b.Auth.DeviceSignature {
		t.Fatal("generation authorization attempts must not reuse nonce or signature")
	}
	wantTaskInfo, _ := V3TaskInfo("3.11.11")
	if err := verifyV3Envelope(&a, identity, wantTaskInfo); err != nil {
		t.Fatal(err)
	}
	if err := verifyV3Envelope(&b, identity, wantTaskInfo); err != nil {
		t.Fatal(err)
	}
	stored, err := LoadKeyFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ParamVersion != 7 {
		t.Fatalf("generation envelope changed V2 param version: %d", stored.ParamVersion)
	}
}

func TestGenerationEnvelopeValidatesConfigRefAndVersion(t *testing.T) {
	guard := &Guard{Client: &Client{BaseURL: "https://billing.invalid"}}
	for _, ref := range []*V3ConfigRef{
		nil,
		{Track: "v2", ParamVersion: 1, ContractVersion: 1},
		{Track: "v3", ParamVersion: 0, ContractVersion: 1},
		{Track: "v3", ParamVersion: 1, ContractVersion: 2},
	} {
		if _, err := guard.GenerationEnvelope(context.Background(), "3.0.0", ref); !errors.Is(err, ErrV3Config) {
			t.Fatalf("invalid ref %+v: %v", ref, err)
		}
	}
	valid := &V3ConfigRef{Track: "v3", ParamVersion: 1, ContractVersion: 1}
	if _, err := guard.GenerationEnvelope(context.Background(), "2.9.0", valid); err == nil {
		t.Fatal("V2 client version must not create a V3 generation envelope")
	}
}
