package main

import "testing"

func TestDecodeActorRunRows(t *testing.T) {
	raw := "rows\n----\n[{\"job\":\"webapp-build\",\"server\":\"local\",\"build\":\"3\",\"status\":\"SUCCESS\",\"actor\":\"human\"}]\n"
	rows, err := decodeActorRunRows(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rows) != 1 || rows[0].Job != "webapp-build" || rows[0].Actor != "human" || rows[0].Build != "3" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	if _, err := decodeActorRunRows("not-enough-lines"); err == nil {
		t.Fatal("expected error for malformed output")
	}
}
