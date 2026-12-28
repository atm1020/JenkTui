package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestScenarioBoundaries(t *testing.T) {
	source := fstest.MapFS{
		"dev/e2e/scenarios.go":              {Data: []byte("package main\nfunc ok() { for range 5 {} }")},
		"dev/e2e/scenarios_test.go":         {Data: []byte("package main\nfunc bad() { select {} }")},
		"dev/e2e/foo_scenario.go":           {Data: []byte("package main\nfunc bad() { for true {} }")},
		"dev/e2e/foo_scenario_test.go":      {Data: []byte("package main\nfunc bad() { go bad(); <-done }")},
		"dev/e2e/scenario_context.go":       {Data: []byte("package main\nfunc framework() { for {} }")},
		"dev/e2e/helper.go":                 {Data: []byte("package main")},
		"dev/e2e/subdir/helper_scenario.go": {Data: []byte("package main")},
		"dev/e2e/testdata/bad_scenario.go":  {Data: []byte("not valid Go")},
		"dev/driver/driver.go":              {Data: []byte("package driver\nfunc allowed() { for {} }")},
	}
	got, err := check(source)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"dev/e2e/foo_scenario.go:2:14: [E2E-WAIT] manual for loop",
		"dev/e2e/foo_scenario_test.go:2:14: [E2E-WAIT] scenario launches",
		"dev/e2e/foo_scenario_test.go:2:24: [E2E-WAIT] scenario receives",
		"dev/e2e/helper.go:1:1: [E2E-SCOPE] unclassified Go file",
		"dev/e2e/scenarios_test.go:2:14: [E2E-WAIT] scenario uses raw channel operations",
		"dev/e2e/subdir/helper_scenario.go:1:1: [E2E-SCOPE] unclassified Go file",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i, d := range got {
		if !strings.HasPrefix(d.String(), want[i]) || !strings.Contains(d.msg, "; ") {
			t.Errorf("diagnostic %d = %s, want %s and a suggested alternative", i, d, want[i])
		}
	}
}
