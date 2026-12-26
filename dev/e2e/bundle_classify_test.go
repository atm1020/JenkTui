package main

import (
	"errors"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestClassifyFailureCategoriesAndPrecedence(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   ClassificationInput
		want FailureCategory
	}{
		{
			name: "panic beats timeout",
			in: ClassificationInput{
				OriginalError: "timed out waiting for screen",
				LogTail:       "panic: nil pointer dereference\n",
			},
			want: FailureCategoryPanic,
		},
		{
			name: "router bug from log",
			in: ClassificationInput{
				OriginalError: "health check failed",
				LogTail:       "ERRO router bug: unexpected stack pop\n",
			},
			want: FailureCategoryRouterBug,
		},
		{
			name: "dead app beats timeout",
			in: ClassificationInput{
				OriginalError: "wait timed out",
				DoctorReport: &driver.DoctorReport{
					Checks: []driver.DoctorCheck{{OK: false, Description: "app process still running (pane_dead=1)"}},
				},
			},
			want: FailureCategoryDeadApp,
		},
		{
			name: "missing fixture from Jenkins 404",
			in: ClassificationInput{
				OriginalError: "could not open job",
				JenkinsState: jenkinsStateSnapshot{
					Jobs: []jenkinsJobSnapshot{{Path: "/job/QA/job/smoke-tests", HTTPStatus: 404}},
				},
			},
			want: FailureCategoryMissingFixture,
		},
		{
			name: "missing fixture from doctor check",
			in: ClassificationInput{
				OriginalError: "pre-drive check failed",
				DoctorReport: &driver.DoctorReport{
					Checks: []driver.DoctorCheck{{OK: false, Description: "seed data present (mobile-app HTTP 404)"}},
				},
			},
			want: FailureCategoryMissingFixture,
		},
		{
			name: "assertion failure from error",
			in: ClassificationInput{
				OriginalError: "assertion failed: expected home, got login",
			},
			want: FailureCategoryAssertion,
		},
		{
			name: "assertion failure from recorded event",
			in: ClassificationInput{
				OriginalError: "wrong screen",
				Events:        []driver.RecordedEvent{{Kind: driver.EventAssert, Outcome: driver.OutcomeFailed}},
			},
			want: FailureCategoryAssertion,
		},
		{
			name: "timeout",
			in: ClassificationInput{
				OriginalError: "timed out after 20s waiting for /Health Score/",
			},
			want: FailureCategoryTimeout,
		},
		{
			name: "environment error",
			in: ClassificationInput{
				OriginalError: "cannot reach jenkins at http://127.0.0.1:18080",
			},
			want: FailureCategoryEnvironment,
		},
		{
			name: "generic health check failure",
			in: ClassificationInput{
				OriginalError: "doctor failed",
				DoctorErr:     errors.New("doctor failed"),
				DoctorReport: &driver.DoctorReport{
					Checks: []driver.DoctorCheck{{OK: false, Description: "app log written under isolated HOME"}},
				},
			},
			want: FailureCategoryHealthCheck,
		},
		{
			name: "unknown allowed when no strong signal",
			in: ClassificationInput{
				OriginalError: "mystery malfunction",
			},
			want: FailureCategoryUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyFailure(tc.in)
			if got.Category != tc.want {
				t.Fatalf("got category %q (signals=%v), want %q", got.Category, got.Signals, tc.want)
			}
			if got.Confidence == "" || got.Summary == "" {
				t.Fatalf("expected non-empty confidence and summary, got %+v", got)
			}
		})
	}
}
