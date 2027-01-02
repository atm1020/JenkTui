package main

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const shardPlanSchemaVersion = 1

// fallbackWeightMS stands in for a scenario with no observed duration, such as a
// newly registered one.
const fallbackWeightMS = 15_000

// shardTimingsJSON is embedded so planning, execution and verification all use
// the same checked-in timings. See docs/e2e.md for provenance and refresh steps.
//
//go:embed config/shard_timings.json
var shardTimingsJSON string

func parseShardTimings(data string) (map[string]int64, error) {
	var weights map[string]int64
	if err := json.Unmarshal([]byte(data), &weights); err != nil {
		return nil, fmt.Errorf("decode config/shard_timings.json: %w", err)
	}
	if len(weights) == 0 {
		return nil, fmt.Errorf("config/shard_timings.json must contain scenario durations")
	}
	for id, ms := range weights {
		if !scenarioIDPattern.MatchString(id) || ms <= 0 {
			return nil, fmt.Errorf("config/shard_timings.json: invalid timing %q: %d ms", id, ms)
		}
	}
	return weights, nil
}

func planObservedShards(reg *Registry, count int) (ShardPlan, error) {
	weights, err := parseShardTimings(shardTimingsJSON)
	if err != nil {
		return ShardPlan{}, err
	}
	return planShards(reg, count, weights)
}

// ShardPlan is the machine-readable assignment of the full suite to shards.
type ShardPlan struct {
	SchemaVersion int     `json:"schema_version"`
	ShardCount    int     `json:"shard_count"`
	Shards        []Shard `json:"shards"`
}

// Shard is one invocation's share of the full suite, in registration order.
type Shard struct {
	Index       int      `json:"index"`
	EstimatedMS int64    `json:"estimated_ms"`
	ScenarioIDs []string `json:"scenario_ids"`
}

// planShards splits the full suite into count shards. Scenarios are placed
// longest first on the shard with the least estimated time, then the fewest
// scenarios, then the lowest index. Equal weights keep registration order.
func planShards(reg *Registry, count int, weights map[string]int64) (ShardPlan, error) {
	scenarios, err := reg.Select(Selection{Suite: FullSuiteName})
	if err != nil {
		return ShardPlan{}, err
	}
	if count < 1 || count > len(scenarios) {
		return ShardPlan{}, fmt.Errorf("shard count %d must be between 1 and %d", count, len(scenarios))
	}

	weight := make([]int64, len(scenarios))
	order := make([]int, len(scenarios))
	for i, sc := range scenarios {
		order[i] = i
		switch {
		case sc.skips():
		case weights[sc.ID] > 0:
			weight[i] = weights[sc.ID]
		default:
			weight[i] = fallbackWeightMS
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(weight[b], weight[a]) })

	plan := ShardPlan{SchemaVersion: shardPlanSchemaVersion, ShardCount: count, Shards: make([]Shard, count)}
	members := make([][]int, count)
	for _, i := range order {
		best := 0
		for s := 1; s < count; s++ {
			if cmp.Or(
				cmp.Compare(plan.Shards[s].EstimatedMS, plan.Shards[best].EstimatedMS),
				cmp.Compare(len(members[s]), len(members[best])),
			) < 0 {
				best = s
			}
		}
		members[best] = append(members[best], i)
		plan.Shards[best].EstimatedMS += weight[i]
	}
	for s := range plan.Shards {
		slices.Sort(members[s])
		plan.Shards[s].Index = s + 1
		for _, i := range members[s] {
			plan.Shards[s].ScenarioIDs = append(plan.Shards[s].ScenarioIDs, scenarios[i].ID)
		}
	}
	return plan, nil
}

// shardScenarioIDs resolves an "index/count" argument, with a 1-based index.
func shardScenarioIDs(reg *Registry, arg string) ([]string, error) {
	indexText, countText, _ := strings.Cut(arg, "/")
	index, indexErr := strconv.Atoi(indexText)
	count, countErr := strconv.Atoi(countText)
	if indexErr != nil || countErr != nil || index < 1 || index > count {
		return nil, fmt.Errorf("invalid shard %q: want index/count with 1 <= index <= count, such as 1/4", arg)
	}
	plan, err := planObservedShards(reg, count)
	if err != nil {
		return nil, err
	}
	return plan.Shards[index-1].ScenarioIDs, nil
}
