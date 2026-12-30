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

func TestAgentBuildIDsForJobAndRunActor(t *testing.T) {
	dir := t.TempDir()
	sA := NewForServer(dir, "srv-a")
	t.Cleanup(func() { _ = sA.Close() })
	sB := NewForServer(dir, "srv-b")
	t.Cleanup(func() { _ = sB.Close() })

	for _, rec := range []RunRecord{
		{ID: demoURL + "#10", JobURL: demoURL, BuildID: "10", Status: "SUCCESS", Actor: ActorAgent},
		{ID: demoURL + "#11", JobURL: demoURL, BuildID: "11", Status: "IN_PROGRESS", Actor: ActorAgent},
		{ID: demoURL + "#12", JobURL: demoURL, BuildID: "12", Status: "SUCCESS", Actor: ActorHuman},
		{ID: "http://jenkins/job/other/#99", JobURL: "http://jenkins/job/other/", BuildID: "99", Status: "SUCCESS", Actor: ActorAgent},
	} {
		if err := sA.AddRun(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := sB.AddRun(RunRecord{ID: demoURL + "#50", JobURL: demoURL, BuildID: "50", Status: "SUCCESS", Actor: ActorAgent}); err != nil {
		t.Fatal(err)
	}

	// Both trailing-slash and slashless forms match and respect server scoping.
	for _, queryURL := range []string{demoURL, "http://jenkins/job/demo"} {
		got, err := sA.AgentBuildIDsForJob(queryURL)
		if err != nil {
			t.Fatalf("AgentBuildIDsForJob(%q): %v", queryURL, err)
		}
		if len(got) != 2 {
			t.Fatalf("AgentBuildIDsForJob(%q) = %v, want builds 10 and 11", queryURL, got)
		}
		if _, ok := got["10"]; !ok {
			t.Fatalf("missing terminal agent build 10 in %v", got)
		}
		if _, ok := got["11"]; !ok {
			t.Fatalf("missing active agent build 11 in %v", got)
		}
	}

	if actor, err := sA.RunActor("http://jenkins/job/demo", "10"); err != nil || actor != ActorAgent {
		t.Fatalf("RunActor(10) = %q, %v; want agent", actor, err)
	}
	if actor, err := sA.RunActor(demoURL, "12"); err != nil || actor != ActorHuman {
		t.Fatalf("RunActor(12) = %q, %v; want human", actor, err)
	}
	if actor, err := sA.RunActor(demoURL, "50"); err != nil || actor != ActorHuman {
		t.Fatalf("RunActor(50 on srv-a) = %q, %v; want human (isolated from srv-b)", actor, err)
	}
	if actor, err := sA.RunActor(demoURL, "999"); err != nil || actor != ActorHuman {
		t.Fatalf("RunActor(unknown) = %q, %v; want human", actor, err)
	}
}
