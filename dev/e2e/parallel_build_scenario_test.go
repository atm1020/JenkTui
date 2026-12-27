package main

import "testing"

func TestLogScopeBorderRegexes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		note        string
		wantStage   bool
		wantStep    bool
		wantOutside bool
	}{
		{note: "Full Console (#2) · Unit", wantStage: false, wantStep: false, wantOutside: false},
		{note: "Stage: Unit", wantStage: true, wantStep: false, wantOutside: false},
		{note: "Stage: Unit · Running", wantStage: true, wantStep: false, wantOutside: false},
		{note: "Unit › Print Message", wantStage: false, wantStep: true, wantOutside: false},
		{note: "Unit › Shell Script", wantStage: false, wantStep: true, wantOutside: false},
		{note: "Outside Stages (Pre & Post)", wantStage: false, wantStep: false, wantOutside: true},
		{note: "Stage: Integration", wantStage: false, wantStep: false, wantOutside: false},
		{note: "Unit", wantStage: false, wantStep: false, wantOutside: false},
	}

	for _, tc := range cases {
		if got := stageScopeNote.MatchString(tc.note); got != tc.wantStage {
			t.Errorf("stageScopeNote.MatchString(%q) = %v, want %v", tc.note, got, tc.wantStage)
		}
		if got := stepScopeBorder.MatchString(tc.note); got != tc.wantStep {
			t.Errorf("stepScopeBorder.MatchString(%q) = %v, want %v", tc.note, got, tc.wantStep)
		}
		if got := outsideScopeRe.MatchString(tc.note); got != tc.wantOutside {
			t.Errorf("outsideScopeRe.MatchString(%q) = %v, want %v", tc.note, got, tc.wantOutside)
		}
	}
}
