package main

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/atm1020/jenktui/dev/driver"
)

const scenarioMyRunsActors = "my-runs-actors-second-process"

func registerMyRunsActorScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID:          scenarioMyRunsActors,
		Routes:      []string{"trigger-and-my-runs/agent-trigger"},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Controlled human and second-process agent runs, live My Runs reload without user refresh, actor label correlation with SQLite and Jenkins, and narrow-width truncation keeping the agent badge visible",
		Run:         runMyRunsActorsSecondProcess,
	})
}

func runMyRunsActorsSecondProcess(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	up, err := sc.Start(ctx, WithConfigJSON(`{"poll_interval":2}`))
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}
	sess := sc.Session()

	// Trigger a human run via UI and wait for it to finish in My Runs so no
	// active poll is running before the second process writes an agent run.
	humanNum, err := triggerJobAndTrack(ctx, sc, sess, favoritesJobPath, favoritesJobURLPath, triggerJobCrumb, favoritesJobName)
	if err != nil {
		return fmt.Errorf("triggering human run: %w", err)
	}
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs: %w", err)
	}
	if err := waitMyRunsSuccessRow(ctx, sess, triggerJobDisplay, humanNum); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying human row shows no agent tag",
		driver.PaneRegion("runs"),
		driver.Absent("agent"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-actor-human-only"); err != nil {
		return err
	}

	// Open unfiltered My Runs from home so the agent-triggered webapp-build row appears.
	if err := sess.SendKeys(ctx, "R"); err != nil {
		return fmt.Errorf("resetting My Runs to unfiltered: %w", err)
	}

	// Observe webapp-build baseline before the second process triggers it.
	webappBefore, err := observeNamedJob(ctx, sess, webappJobURLPath)
	if err != nil {
		return fmt.Errorf("reading webapp-build baseline: %w", err)
	}
	agentQueueID, err := sc.TriggerAsAgent(ctx, favoritesServerID, webappJobURLPath)
	if err != nil {
		return err
	}

	// Do NOT send any keys: the open My Runs view must discover and poll the
	// second process's agent-tagged run automatically within poll_interval.
	agentRowRe := myRunsAgentRowPattern(webappJobName, webappBefore.NextBuildNumber, "Success")
	if err := mustWaitTimeout(ctx, sess, "waiting for second-process agent run to appear and succeed without refresh",
		myRunsWaitTimeout,
		driver.PaneRegion("runs"),
		driver.PresentRegex(agentRowRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-actor-agent-live"); err != nil {
		return err
	}

	// Correlate both actors in read-only SQLite and Jenkins API.
	if err := verifyActorPersistenceAndJenkins(ctx, sess, humanNum, webappBefore.NextBuildNumber, agentQueueID); err != nil {
		return err
	}

	// Narrow terminal width: job name truncates first while the agent badge stays visible.
	if err := sc.ResizePane(ctx, 56, 24); err != nil {
		return err
	}
	narrowAgentRe := regexp.MustCompile(`…\s+agent\b`)
	if err := mustWait(ctx, sess, "verifying agent badge survives narrow truncation",
		driver.PaneRegion("runs"),
		driver.Present("agent"),
		driver.PresentRegex(narrowAgentRe),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "my-runs-actor-narrow")
}

func myRunsAgentRowPattern(shortJob string, number int64, status string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`%s\s+agent\s+#%d\s+\S+\s+%s\b`,
		regexp.QuoteMeta(shortJob), number, regexp.QuoteMeta(status)))
}

func verifyActorPersistenceAndJenkins(ctx context.Context, sess DriverSession, humanNum, agentNum, agentQueueID int64) error {
	out, err := sess.QueryDB(ctx, `SELECT json_group_array(json_object(
		'job', job_name, 'server', server_id, 'build', build_id, 'status', status, 'actor', actor
	)) AS rows FROM runs ORDER BY created_at`)
	if err != nil {
		return err
	}
	rows, err := decodeActorRunRows(out)
	if err != nil {
		return err
	}
	if err := validateTwoActorRows(rows, humanNum, agentNum); err != nil {
		return err
	}
	wJob, err := observeNamedJob(ctx, sess, webappJobURLPath)
	if err != nil {
		return err
	}
	return validateAgentJenkinsBuild(wJob, agentNum, agentQueueID)
}

func validateTwoActorRows(rows []actorRunRow, humanNum, agentNum int64) error {
	if len(rows) != 2 {
		return fmt.Errorf("expected 2 runs (human + agent), got %d: %+v", len(rows), rows)
	}
	wantHuman := strconv.FormatInt(humanNum, 10)
	wantAgent := strconv.FormatInt(agentNum, 10)
	var seenHuman, seenAgent bool
	for _, r := range rows {
		switch {
		case r.Build == wantHuman && r.Actor == "human" && r.Server == favoritesServerID && r.Status == "SUCCESS":
			seenHuman = true
		case r.Build == wantAgent && r.Actor == "agent" && r.Server == favoritesServerID && r.Status == "SUCCESS":
			seenAgent = true
		}
	}
	if !seenHuman || !seenAgent {
		return fmt.Errorf("expected human=#%s and agent=#%s SUCCESS rows on local, got %+v", wantHuman, wantAgent, rows)
	}
	return nil
}

func validateAgentJenkinsBuild(job triggerJob, number, queueID int64) error {
	for _, b := range job.Builds {
		if b.Number == number {
			if b.QueueID != queueID || b.Result != "SUCCESS" || b.Building {
				return fmt.Errorf("agent build #%d mismatch: got %+v, want queueID=%d SUCCESS", number, b, queueID)
			}
			return nil
		}
	}
	return fmt.Errorf("agent build #%d not found on Jenkins %s", number, job.FullName)
}
