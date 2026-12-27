package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestParseSnapshotArgs(t *testing.T) {
	name, opts, dir, err := parseSnapshotArgs([]string{
		"favorites-160x45",
		"--dir", "dev/e2e/baselines/favorites",
		"--dialog", "Favorites",
		"--evidence", "/tmp/ev",
		"--update",
		"--mask", "10,2,6,1:relative clock",
	})
	if err != nil {
		t.Fatalf("parseSnapshotArgs: %v", err)
	}
	if name != "favorites-160x45" || dir != "dev/e2e/baselines/favorites" {
		t.Fatalf("unexpected name=%q dir=%q", name, dir)
	}
	if !opts.Update || opts.EvidenceDir != "/tmp/ev" {
		t.Fatalf("unexpected opts: %+v", opts)
	}
	if opts.Region.Kind != driver.RegionDialog || opts.Region.Title != "Favorites" {
		t.Fatalf("unexpected region: %+v", opts.Region)
	}
	if len(opts.Masks) != 1 || opts.Masks[0].X != 10 || opts.Masks[0].Y != 2 || opts.Masks[0].W != 6 || opts.Masks[0].H != 1 || opts.Masks[0].Reason != "relative clock" {
		t.Fatalf("unexpected masks: %+v", opts.Masks)
	}
}

func TestParseSnapshotArgsRejectsInvalid(t *testing.T) {
	cases := [][]string{
		{},
		{"../escape", "--dir", "d"},
		{"ok"},
		{"ok", "--dir", "d", "--dialog", "A", "--footer"},
		{"ok", "--dir", "d", "--mask", "1,2,3,4"},
		{"ok", "--dir", "d", "--mask", "1,2,3,4:   "},
		{"ok", "--dir", "d", "--mask", "1,2,3:reason"},
	}
	for _, args := range cases {
		if _, _, _, err := parseSnapshotArgs(args); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}
}

func TestCmdSnapshotUsageError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := cmdSnapshot(context.Background(), nil, []string{"only-name"}, &stdout, &stderr)
	var ue *usageError
	if !errors.As(err, &ue) {
		t.Fatalf("expected usageError, got %T: %v", err, err)
	}
}
