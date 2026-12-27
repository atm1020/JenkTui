package driver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// PollObservation samples an observable condition immediately and then at the
// requested interval, stopping on success, error or a hard context deadline.
// The observer must honor its context and must not perform user actions.
func PollObservation(ctx context.Context, timeout, interval time.Duration, observe func(context.Context) (bool, error)) error {
	const maxObservationTimeout = 2 * time.Minute
	if timeout <= 0 || timeout > maxObservationTimeout || interval <= 0 || interval > timeout {
		return fmt.Errorf("[E2E-WAIT] %w: require 0 < interval <= timeout <= %s; use a bounded observation budget", ErrInvalidArg, maxObservationTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		done, err := observe(ctx)
		if err != nil {
			return err
		}
		if done {
			break
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return ctx.Err()
}

var selectQuery = regexp.MustCompile(`(?i)^SELECT[\t\n\r ]+`)

// ObserveDB only accepts a single SELECT on this session's read-only SQLite
// connection. Read-only open alone would not bar ATTACH or VACUUM INTO.
func (s *Session) ObserveDB(ctx context.Context, query string) (string, error) {
	stmt := strings.TrimSpace(query)
	if !selectQuery.MatchString(stmt) || strings.Contains(strings.TrimSuffix(stmt, ";"), ";") {
		return "", fmt.Errorf("[E2E-DB] %w: use a single SELECT via the scenario session", ErrInvalidArg)
	}
	return s.QueryDB(ctx, query)
}

var observationEndpoint = regexp.MustCompile(`^(?:/api/json|/queue/api/json|(?:/job/[a-zA-Z0-9_.-]+)+(?:/api/json|/[0-9]+/(?:api/json|consoleText|wfapi/describe|artifact/[a-zA-Z0-9_./-]+)))$`)

// ObserveJenkins permits only approved read endpoints on this session's suite
// controller. Redirects are not observations and are never followed here.
func (s *Session) ObserveJenkins(ctx context.Context, target string) ([]byte, error) {
	u, err := url.ParseRequestURI(target)
	if err != nil || u.Host != "" || u.Scheme != "" || !observationEndpoint.MatchString(u.EscapedPath()) ||
		strings.Contains(u.Path+"/", "/./") || strings.Contains(u.Path+"/", "/../") {
		return nil, fmt.Errorf("[E2E-JENKINS] %w: use an approved API, stage, or console observation on the suite controller", ErrInvalidArg)
	}
	return s.jenkins(ctx, target, func(ctx context.Context, target string) (int, []byte, error) {
		return s.jenkinsGet(ctx, target, func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse })
	})
}
