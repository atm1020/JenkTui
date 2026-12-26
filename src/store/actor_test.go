package store

import "testing"

const demoURL = "http://jenkins/job/demo/"

func track(t *testing.T, s *Store, id string, actor Actor, queueID *int64) {
	t.Helper()
	if err := s.TrackTriggerIntent(t.Context(), TriggerIntentRecord{
		IntentID: id, Actor: actor, JobURL: demoURL, BaselineBuild: 41, QueueID: queueID,
		State: TriggerAccepted, CreatedAt: 1000, AcceptedAt: 1100, ExpiresAt: 61000,
	}); err != nil {
		t.Fatal(err)
	}
}

func resolve(t *testing.T, s *Store, id, buildID string) {
	t.Helper()
	if err := s.FinishTriggerIntent(t.Context(), id, TriggerResolved, buildID, 2000); err != nil {
		t.Fatal(err)
	}
}

func observe(t *testing.T, s *Store, trackNew bool, runs ...ObservedRun) {
	t.Helper()
	if _, err := s.ApplyRunObservation(t.Context(), RunObservationBatch{
		JobURL: demoURL, JobName: "demo", Runs: runs, TrackNewRuns: trackNew, ObservedAt: 3000,
	}); err != nil {
		t.Fatal(err)
	}
}

func wantActors(t *testing.T, s *Store, want map[string]Actor) {
	t.Helper()
	runs, err := s.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Actor{}
	for _, run := range runs {
		got[run.BuildID] = run.Actor
	}
	if len(got) != len(want) {
		t.Fatalf("actors = %v, want %v", got, want)
	}
	for id, actor := range want {
		if got[id] != actor {
			t.Fatalf("actors = %v, want %v", got, want)
		}
	}
}

func TestInvalidActorIsRejected(t *testing.T) {
	s := newTestStore(t)
	for _, actor := range []Actor{"", "robot"} {
		intent := TriggerIntentRecord{IntentID: "a", Actor: actor, JobURL: demoURL, ExpiresAt: 1}
		if err := s.TrackTriggerIntent(t.Context(), intent); err == nil {
			t.Fatalf("intent with actor %q was accepted", actor)
		}
	}
	run := sampleRun("a")
	run.Actor = "robot"
	if err := s.AddRun(run); err == nil {
		t.Fatal("AddRun accepted an unknown actor")
	}
	if _, err := s.AddRunIfNotExists(run); err == nil {
		t.Fatal("AddRunIfNotExists accepted an unknown actor")
	}
	wantActors(t, s, map[string]Actor{})
}

func TestObservedRunWithoutIntentIsHuman(t *testing.T) {
	s := newTestStore(t)
	observe(t, s, true, ObservedRun{BuildID: "42", Status: "IN_PROGRESS"})
	wantActors(t, s, map[string]Actor{"42": ActorHuman})
}

func TestAgentLabelSurvivesEitherOrderAndLaterUpdates(t *testing.T) {
	building := ObservedRun{BuildID: "42", Status: "IN_PROGRESS", StartTime: 1500}
	for _, observedFirst := range []bool{false, true} {
		s := newTestStore(t)
		track(t, s, "agent", ActorAgent, QueueID(7))
		if observedFirst {
			observe(t, s, true, building)
			resolve(t, s, "agent", "42")
		} else {
			resolve(t, s, "agent", "42")
			observe(t, s, true, building)
		}
		wantActors(t, s, map[string]Actor{"42": ActorAgent})

		id := demoURL + "#42"
		if err := s.UpdateRun(id, "IN_PROGRESS", 0, 10, 1500); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateRunFull(id, id, "42", "IN_PROGRESS", 1500, 0, 20); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddRunIfNotExists(RunRecord{ID: id, JobURL: demoURL, BuildID: "42", Actor: ActorHuman}); err != nil {
			t.Fatal(err)
		}
		observe(t, s, true, ObservedRun{BuildID: "42", Status: "SUCCESS", StartTime: 1500, EndTime: 2500})
		wantActors(t, s, map[string]Actor{"42": ActorAgent})

		// Jenkins merges equal queued triggers into one build. The run stays the
		// agent's when the human trigger resolves to it last.
		track(t, s, "human", ActorHuman, QueueID(7))
		resolve(t, s, "human", "42")
		wantActors(t, s, map[string]Actor{"42": ActorAgent})
	}
}

func TestUpdateRunFullPassesAgentLabelToSavedBuild(t *testing.T) {
	s := newTestStore(t)
	for id, actor := range map[string]Actor{"pending": ActorAgent, "42": ActorHuman} {
		if err := s.AddRun(RunRecord{ID: id, JobURL: demoURL, BuildID: id, Status: "QUEUED", Actor: actor}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpdateRunFull("pending", "42", "42", "IN_PROGRESS", 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	wantActors(t, s, map[string]Actor{"42": ActorAgent})
}

func TestOverlappingBuildsKeepTheirOwnLabels(t *testing.T) {
	t.Run("queue receipts", func(t *testing.T) {
		s := newTestStore(t)
		track(t, s, "human", ActorHuman, QueueID(7))
		track(t, s, "agent", ActorAgent, QueueID(8))
		resolve(t, s, "agent", "43")
		resolve(t, s, "human", "42")
		observe(t, s, false, ObservedRun{BuildID: "42", Status: "IN_PROGRESS"}, ObservedRun{BuildID: "43", Status: "IN_PROGRESS"})
		wantActors(t, s, map[string]Actor{"42": ActorHuman, "43": ActorAgent})
	})
	t.Run("replays without receipts", func(t *testing.T) {
		s := newTestStore(t)
		track(t, s, "a-human", ActorHuman, nil)
		track(t, s, "b-agent", ActorAgent, nil)
		observe(t, s, false, ObservedRun{BuildID: "42", Status: "IN_PROGRESS"}, ObservedRun{BuildID: "43", Status: "IN_PROGRESS"})
		wantActors(t, s, map[string]Actor{"42": ActorHuman, "43": ActorAgent})
	})
}
