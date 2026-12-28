package main

import "testing"

func TestParseConfigLastServerID(t *testing.T) {
	got, err := parseConfigLastServerID([]byte(`{"last_server_id":"local-b"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "local-b" {
		t.Fatalf("got %q, want %q", got, "local-b")
	}
	if _, err := parseConfigLastServerID([]byte(`{invalid`)); err == nil {
		t.Fatal("expected parse error for invalid JSON")
	}
}
