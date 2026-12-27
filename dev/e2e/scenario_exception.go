package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

var issueIDPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[1-9][0-9]*$`)

// SkippedCheck declares a single assertion skipped inside a scenario that
// continues executing its remaining mandatory checks. Routes lists any scenario
// routes that must report skipped instead of passed while this check is skipped.
type SkippedCheck struct {
	Check   string   `json:"check"`
	Issue   string   `json:"issue"`
	Reason  string   `json:"reason"`
	Expires string   `json:"expires,omitempty"`
	Routes  []string `json:"routes,omitempty"`
}

// A nil Failure declares a skip; otherwise the scenario must reach and fail
// the named terminal check. Expires is the first invalid date (UTC).
type ScenarioException struct {
	Issue   string             `json:"issue"`
	Reason  string             `json:"reason"`
	Expires string             `json:"expires,omitempty"`
	Failure *ExpectedAssertion `json:"failure,omitempty"`
}

type ExpectedAssertion struct {
	Check  string `json:"check"`
	Region string `json:"region"`
	Clause string `json:"clause"`
}

func (s Scenario) validateException(now time.Time) error {
	x := s.Exception
	if x == nil {
		return nil
	}
	if strings.TrimSpace(x.Reason) == "" || !issueIDPattern.MatchString(x.Issue) {
		return fmt.Errorf("scenario %q exception requires a reason and a tracked issue ID (e.g. ATM-123)", s.ID)
	}
	if x.Failure != nil && (!scenarioIDPattern.MatchString(x.Failure.Check) || !exactRegionLabel(x.Failure.Region) ||
		strings.TrimSpace(x.Failure.Clause) == "") {
		return fmt.Errorf("scenario %q expected failure requires an exact check ID, region and clause", s.ID)
	}
	if x.Expires == "" && x.Failure == nil {
		return nil
	}
	expires, err := time.Parse(time.DateOnly, x.Expires)
	if err != nil {
		return fmt.Errorf("scenario %q exception requires a valid expiration date (YYYY-MM-DD UTC)", s.ID)
	}
	if !now.Before(expires) {
		return fmt.Errorf("scenario %q exception for %s expired on %s UTC; fix the scenario or review and renew the exception", s.ID, x.Issue, x.Expires)
	}
	return nil
}

func exactRegionLabel(region string) bool {
	if region == "screen" || region == "footer" {
		return true
	}
	for _, prefix := range []string{"dialog(", "pane("} {
		if strings.HasPrefix(region, prefix) && strings.HasSuffix(region, ")") {
			label := region[len(prefix) : len(region)-1]
			if title, err := strconv.Unquote(label); err == nil && strings.TrimSpace(title) != "" && strconv.Quote(title) == label {
				return true
			}
		}
	}
	return false
}

type scenarioCheckError struct {
	check string
	err   error
}

func (e *scenarioCheckError) Error() string { return fmt.Sprintf("check %s: %v", e.check, e.err) }
func (e *scenarioCheckError) Unwrap() error { return e.err }

// atScenarioCheck gives one terminal assertion a stable check ID, without
// changing the assertion or treating it as passed. Return its error normally.
func atScenarioCheck(check string, err error) error {
	if err == nil {
		return nil
	}
	return &scenarioCheckError{check: check, err: err}
}

func (x ExpectedAssertion) matches(err error) bool {
	// Lifecycle joins the body and cleanup errors, and driver.Session.Assert
	// wraps *driver.AssertError via errors.Join(err, tErr). Only a single
	// chain can qualify; finding the assertion somewhere in a multi-error
	// isn't enough.
	var check string
	for err != nil {
		switch e := err.(type) {
		case *scenarioCheckError:
			if check != "" {
				return false
			}
			check = e.check
			err = e.err
		case *driver.AssertError:
			return check == x.Check && (e.Err == driver.ErrAssertionFailed || e.Err == driver.ErrTimeout) &&
				e.SecondaryErr == nil && e.CaptureErr == nil && e.ResolvedRect != nil && e.FramesChecked > 0 &&
				e.Spec.Region.String() == x.Region && len(e.Failures) == 1 && e.Failures[0].Clause == x.Clause
		case interface{ Unwrap() []error }:
			if children := e.Unwrap(); len(children) == 1 {
				err = children[0]
				continue
			}
			return false
		case interface{ Unwrap() error }:
			err = e.Unwrap()
		default:
			return false
		}
	}
	return false
}

func (s Scenario) skips() bool { return s.Exception != nil && s.Exception.Failure == nil }

func (s Scenario) validateSkippedChecks(now time.Time) error {
	seen := make(map[string]bool, len(s.SkippedChecks))
	for _, skip := range s.SkippedChecks {
		if !scenarioIDPattern.MatchString(skip.Check) {
			return fmt.Errorf("scenario %q skipped check requires a valid check ID", s.ID)
		}
		if seen[skip.Check] {
			return fmt.Errorf("scenario %q repeats skipped check %q", s.ID, skip.Check)
		}
		seen[skip.Check] = true
		if strings.TrimSpace(skip.Reason) == "" || !issueIDPattern.MatchString(skip.Issue) {
			return fmt.Errorf("scenario %q skipped check %q requires a reason and a tracked issue ID (e.g. ATM-123)", s.ID, skip.Check)
		}
		if skip.Expires != "" {
			expires, err := time.Parse(time.DateOnly, skip.Expires)
			if err != nil {
				return fmt.Errorf("scenario %q skipped check %q requires a valid expiration date (YYYY-MM-DD UTC)", s.ID, skip.Check)
			}
			if !now.Before(expires) {
				return fmt.Errorf("scenario %q skipped check %q for %s expired on %s UTC; fix the check or review and renew the skip", s.ID, skip.Check, skip.Issue, skip.Expires)
			}
		}
		for _, route := range skip.Routes {
			if !slices.Contains(s.Routes, route) {
				return fmt.Errorf("scenario %q skipped check %q references route %q not owned by the scenario", s.ID, skip.Check, route)
			}
		}
	}
	return nil
}

func skippedCheckForRoute(checks []SkippedCheck, route string) *SkippedCheck {
	for i := range checks {
		if slices.Contains(checks[i].Routes, route) {
			return &checks[i]
		}
	}
	return nil
}
