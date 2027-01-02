package main

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func TestShardPlanCoversRegistryExactlyOnceInOrder(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	all := reg.scenarioIDs()
	for count := 1; count <= len(all); count++ {
		plan, err := planObservedShards(reg, count)
		if err != nil {
			t.Fatalf("count %d: %v", count, err)
		}
		var assigned []string
		for _, shard := range plan.Shards {
			if len(shard.ScenarioIDs) == 0 {
				t.Fatalf("count %d: shard %d is empty", count, shard.Index)
			}
			if !slices.IsSortedFunc(shard.ScenarioIDs, func(a, b string) int {
				return slices.Index(all, a) - slices.Index(all, b)
			}) {
				t.Errorf("count %d: shard %d is not in registration order: %v", count, shard.Index, shard.ScenarioIDs)
			}
			assigned = append(assigned, shard.ScenarioIDs...)
		}
		if got, want := slices.Sorted(slices.Values(assigned)), slices.Sorted(slices.Values(all)); !slices.Equal(got, want) {
			t.Fatalf("count %d: assigned %v, want each of %v once", count, got, want)
		}
	}
}

func TestShardPlanBalancesUnevenScenarioDurations(t *testing.T) {
	t.Parallel()

	var scenarios []Scenario
	weights := make(map[string]int64)
	for i, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		scenarios = append(scenarios, Scenario{ID: id, Suite: FullSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun})
		weights[id] = int64(i+1) * 10
	}
	plan, err := planShards(testRegistry(t, scenarios...), 4, weights)
	if err != nil {
		t.Fatal(err)
	}
	for _, shard := range plan.Shards {
		if shard.EstimatedMS != 90 || len(shard.ScenarioIDs) != 2 {
			t.Errorf("shard %+v, want two scenarios totaling 90 ms", shard)
		}
	}
}

func TestShardPlanTiesAndMissingWeights(t *testing.T) {
	t.Parallel()

	var scenarios []Scenario
	for _, id := range []string{"tie-a", "tie-b", "unweighted", "zero", "long"} {
		scenarios = append(scenarios, Scenario{ID: id, Suite: FullSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun})
	}
	reg := testRegistry(t, scenarios...)
	plan, err := planShards(reg, 2, map[string]int64{
		"tie-a": 10, "tie-b": 10, "zero": 0, "long": 2 * fallbackWeightMS,
	})
	if err != nil {
		t.Fatal(err)
	}
	// unweighted and zero both take the fallback, which ties the two shards. The
	// first 10ms tie then goes to the shard with fewer scenarios.
	want := []Shard{
		{Index: 1, EstimatedMS: 2*fallbackWeightMS + 10, ScenarioIDs: []string{"tie-a", "long"}},
		{Index: 2, EstimatedMS: 2*fallbackWeightMS + 10, ScenarioIDs: []string{"tie-b", "unweighted", "zero"}},
	}
	if !reflect.DeepEqual(plan.Shards, want) {
		t.Errorf("shards = %+v, want %+v", plan.Shards, want)
	}
}

func TestShardTimingsNameRegisteredScenarios(t *testing.T) {
	t.Parallel()

	weights, err := parseShardTimings(shardTimingsJSON)
	if err != nil {
		t.Fatal(err)
	}
	ids := defaultRegistry().scenarioIDs()
	for id := range weights {
		if !slices.Contains(ids, id) {
			t.Errorf("config/shard_timings.json has unregistered scenario %q; rename or remove it", id)
		}
	}
}

func TestShardTimingsRejectMalformedData(t *testing.T) {
	t.Parallel()

	for _, data := range []string{`{`, `null`, `{}`, `{"with space": 12}`, `{"alpha": 0}`, `{"alpha": -1}`, `{"alpha": 1.5}`} {
		if _, err := parseShardTimings(data); err == nil {
			t.Errorf("parseShardTimings(%q) accepted invalid timings", data)
		}
	}
}

func TestShardCLIRunsExactlyThePlannedScenarios(t *testing.T) {
	t.Parallel()

	var ran []string
	record := func(_ context.Context, sc *ScenarioContext) error {
		ran = append(ran, sc.Scenario.ID)
		return nil
	}
	var scenarios []Scenario
	for _, id := range []string{"alpha", "beta", "gamma"} {
		scenarios = append(scenarios, Scenario{ID: id, Suite: FullSuiteName, SeedProfile: SeedProfileSmoke, Run: record})
	}
	reg := testRegistry(t, scenarios...)
	env := &fakeEnvBackend{}
	deps := cliDeps{
		repoRoot: t.TempDir(),
		builder:  func(_ context.Context, _, outPath string) (string, error) { return outPath, nil },
		env:      env,
	}

	var out, errOut bytes.Buffer
	if code := runCLIWithDeps(t.Context(), []string{"-shard-plan", "2"}, reg, deps, &out, &errOut); code != 0 {
		t.Fatalf("-shard-plan: code=%d err=%q", code, errOut.String())
	}
	var plan ShardPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		t.Fatalf("-shard-plan output is not JSON: %v", err)
	}
	if plan.SchemaVersion != 1 || plan.ShardCount != 2 || len(plan.Shards) != 2 || env.startCalls != 0 {
		t.Fatalf("unexpected plan %+v (environment starts: %d)", plan, env.startCalls)
	}

	args := []string{"-shard", "1/2", "-state-root", t.TempDir(), "-evidence-root", t.TempDir()}
	if code := runCLIWithDeps(t.Context(), args, reg, deps, &out, &errOut); code != 0 {
		t.Fatalf("-shard: code=%d err=%q", code, errOut.String())
	}
	if !slices.Equal(ran, plan.Shards[0].ScenarioIDs) || env.startCalls != 1 {
		t.Fatalf("ran %v (environment starts: %d), want %v", ran, env.startCalls, plan.Shards[0].ScenarioIDs)
	}
}

func TestShardCLIRejectsBadArgumentsBeforeBuildOrDocker(t *testing.T) {
	t.Parallel()

	env := &fakeEnvBackend{}
	deps := cliDeps{
		repoRoot: t.TempDir(),
		builder: func(context.Context, string, string) (string, error) {
			t.Error("builder called")
			return "", nil
		},
		env: env,
	}
	for _, args := range [][]string{
		{"-shard", ""},
		{"-shard", "1"},
		{"-shard", "0/2"},
		{"-shard", "3/2"},
		{"-shard", "a/2"},
		{"-shard", "1/0"},
		{"-shard", "1/999"},
		{"-shard", "1/2", "-suite", "full"},
		{"-shard", "1/2", "-scenario", "home-authenticated"},
		{"-shard", "1/2", "-list"},
		{"-shard", "1/2", "-coverage"},
		{"-shard-plan", "0"},
		{"-shard-plan", "-1"},
		{"-shard-plan", "999"},
		{"-shard-plan", "2", "-shard", "1/2"},
	} {
		var out, errOut bytes.Buffer
		if code := runCLIWithDeps(t.Context(), args, defaultRegistry(), deps, &out, &errOut); code != 2 || out.Len() != 0 {
			t.Errorf("args %v: code=%d out=%q err=%q, want exit 2 and no output", args, code, out.String(), errOut.String())
		}
	}
	if env.startCalls != 0 || env.downCalls != 0 {
		t.Errorf("environment touched: start=%d down=%d", env.startCalls, env.downCalls)
	}
}
