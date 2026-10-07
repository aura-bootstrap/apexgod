package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

func seedDamaged(t *testing.T, s *core.Server) (key string, expiresAt int64) {
	t.Helper()
	keys, err := s.GenerateCards(context.Background(), core.GenerateSpec{
		Count: 1, Batch: "b1", ValidDays: 30, Actor: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	key = keys[0]
	if _, err := s.Activate(context.Background(), core.Auth{
		CardKey: key, MachineHash: "mh-A", TS: time.Now().Unix(), Nonce: "n1",
	}, "user"); err != nil {
		t.Fatal(err)
	}
	c, _ := s.GetCard(context.Background(), key)
	if err := s.Unbind(context.Background(), key, "换机", "admin"); err != nil {
		t.Fatal(err)
	}
	testutil.StripCardExpiry(t, s, key)
	return key, c.ExpiresAt
}

func TestRunDryRunThenApply(t *testing.T) {
	s := testutil.NewServer(t)
	ctx := context.Background()
	key, expiresAt := seedDamaged(t, s)

	var buf bytes.Buffer
	rep, err := run(ctx, s.DB, s.TableRedimo, false, "", &buf)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Candidates != 1 || rep.Restored != 0 {
		t.Fatalf("dry-run 应命中 1 不写库: %+v", rep)
	}
	if !strings.Contains(buf.String(), "[计划] "+key) {
		t.Fatalf("dry-run 输出应含计划行: %s", buf.String())
	}
	c, _ := s.GetCard(ctx, key)
	if c.ExpiresAt != 0 {
		t.Fatal("dry-run 不得写库")
	}

	buf.Reset()
	rep, err = run(ctx, s.DB, s.TableRedimo, true, "", &buf)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Restored != 1 {
		t.Fatalf("apply 应订正 1 张: %+v", rep)
	}
	c, _ = s.GetCard(ctx, key)
	if c.ExpiresAt != expiresAt {
		t.Fatalf("订正到期点错误: got %d want %d", c.ExpiresAt, expiresAt)
	}

	// 再扫无候选;单卡追缴路径对非候选报错
	rep, err = run(ctx, s.DB, s.TableRedimo, false, "", &buf)
	if err != nil || rep.Candidates != 0 {
		t.Fatalf("订正后应无候选: %+v err=%v", rep, err)
	}
	if _, err = run(ctx, s.DB, s.TableRedimo, true, key, &buf); err == nil {
		t.Fatal("单卡追缴非候选应报错")
	}
}

func TestRunSingleKeyApply(t *testing.T) {
	s := testutil.NewServer(t)
	ctx := context.Background()
	key, expiresAt := seedDamaged(t, s)
	other, _ := seedDamaged(t, s)

	var buf bytes.Buffer
	rep, err := run(ctx, s.DB, s.TableRedimo, true, key, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Restored != 1 {
		t.Fatalf("单卡订正应 Restored=1: %+v", rep)
	}
	c, _ := s.GetCard(ctx, key)
	if c.ExpiresAt != expiresAt {
		t.Fatalf("目标卡未订正: %+v", c)
	}
	o, _ := s.GetCard(ctx, other)
	if o.ExpiresAt != 0 {
		t.Fatal("-key 不得波及其他卡")
	}
}
