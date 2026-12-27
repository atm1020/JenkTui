// Package core holds the Jenkins operations shared by JenkTui's front ends. It
// returns plain values and errors; dialogs, messages, and wording belong to the
// caller, as does the deadline on every context passed in.
package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/store"

	"github.com/atm1020/gojenkins"
)

var (
	ErrNoClient      = errors.New("jenkins client is not available")
	ErrNoJob         = errors.New("job is not available")
	ErrBuildFinished = errors.New("build has already finished")
	ErrBuildNotFound = errors.New("build was not found")
	ErrStopRefused   = errors.New("build was not stopped")
	ErrNoRun         = errors.New("build is not available")
	ErrNoFailedStage = errors.New("build has no failed stage")
	ErrStageNotFound = errors.New("stage not found")
)

// Actor says who a front end acts for. It labels every run the service starts.
type Actor = store.Actor

const (
	ActorHuman = store.ActorHuman
	ActorAgent = store.ActorAgent
)

// Step names the part of an operation that failed, so each front end can word
// the failure itself.
type Step int

const (
	StepGetJob Step = iota + 1
	StepPrepareTrigger
	StepTrigger
	StepPrepareReplay
	StepReplay
	StepParseBuildID
	StepGetBuild
	StepStopBuild
	StepGetStages
	StepGetLog
	StepSearchLog
)

// StepError reports the failure of one step. Its message is the cause's own.
type StepError struct {
	Step Step
	Err  error
}

func (e *StepError) Error() string { return e.Err.Error() }
func (e *StepError) Unwrap() error { return e.Err }

// Tracker durably records trigger intents. *poll.Manager implements it.
type Tracker interface {
	Track(ctx context.Context, intent poll.TriggerIntent) error
}

// TriggerResult identifies an accepted trigger. QueueID is the Jenkins queue
// item the build will start from, or 0 when Jenkins does not report one.
type TriggerResult struct {
	IntentID string
	QueueID  int64
}

// Service runs operations against one Jenkins server. It is cheap to create;
// build a new one rather than keeping it across a server switch.
type Service struct {
	jenkins   *gojenkins.Jenkins
	tracker   Tracker
	actor     Actor
	untracked bool
}

// New creates a Service. ResolveJob needs jenkins and Trigger needs tracker;
// pass an untyped nil for one that is unavailable. Trigger and Replay refuse an
// invalid actor before calling Jenkins.
func New(jenkins *gojenkins.Jenkins, tracker Tracker, actor Actor) *Service {
	return &Service{jenkins: jenkins, tracker: tracker, actor: actor}
}

// NewUntracked creates a Service that explicitly runs without a trigger tracker
// or database. Unlike passing a nil tracker to New (which fails Trigger), this
// opts in to invoking Jenkins directly without persisting trigger intents.
func NewUntracked(jenkins *gojenkins.Jenkins, actor Actor) *Service {
	return &Service{jenkins: jenkins, actor: actor, untracked: true}
}

// ResolveJob loads the job a URL names.
func (s *Service) ResolveJob(ctx context.Context, jobURL string) (*gojenkins.Job, error) {
	if s.jenkins == nil {
		return nil, ErrNoClient
	}
	id, parentIDs := jobref.ToIDAndParents(jobURL)
	return s.jenkins.GetJob(ctx, id, parentIDs...)
}

// TriggerOutcome reports the resolved job identity alongside the trigger result.
type TriggerOutcome struct {
	JobName  string
	JobURL   string
	IntentID string
	QueueID  int64
}

// TriggerJob resolves jobURL and starts a build using the service's actor and
// tracker. If Jenkins queues the build but saving the receipt fails, the
// returned outcome still carries QueueID alongside the error.
func (s *Service) TriggerJob(ctx context.Context, jobURL string, params map[string]string) (TriggerOutcome, error) {
	job, err := s.ResolveJob(ctx, jobURL)
	if err != nil {
		return TriggerOutcome{}, &StepError{Step: StepGetJob, Err: err}
	}
	details := job.GetDetails()
	outcome := TriggerOutcome{}
	if details != nil {
		outcome.JobName = details.Name
		outcome.JobURL = details.URL
	}
	res, err := s.Trigger(ctx, job, params)
	outcome.IntentID = res.IntentID
	outcome.QueueID = res.QueueID
	return outcome, err
}

// Trigger starts a build. When constructed with New, the intent is persisted
// before Jenkins is called so a queue receipt is never lost; a nil tracker
// fails before reaching Jenkins. When constructed with NewUntracked, Jenkins is
// invoked directly with no intent persisted and an empty IntentID. If saving an
// accepted receipt fails, the result still carries the queue ID next to the
// error, because the build is already queued.
func (s *Service) Trigger(ctx context.Context, job *gojenkins.Job, params map[string]string) (TriggerResult, error) {
	if job == nil {
		return TriggerResult{}, ErrNoJob
	}
	values := make(map[string]string, len(params)+1)
	maps.Copy(values, params)
	values["delay"] = "0sec"

	invoke := func(ctx context.Context) (int64, error) {
		id, err := job.InvokeSimple(ctx, values)
		if err != nil {
			return 0, err
		}
		if id <= 0 {
			return 0, errors.New("jenkins accepted the build trigger without returning a valid queue ID")
		}
		return id, nil
	}

	if s.untracked {
		if err := s.actor.Validate(); err != nil {
			return TriggerResult{}, &StepError{Step: StepPrepareTrigger, Err: err}
		}
		queueID, err := invoke(ctx)
		result := TriggerResult{QueueID: queueID}
		if err != nil {
			return result, &StepError{Step: StepTrigger, Err: err}
		}
		return result, nil
	}

	intent, err := poll.NewTriggerIntent(s.actor, job.GetDetails().URL, poll.KnownBuildBaseline(job), time.Now())
	if err != nil {
		return TriggerResult{}, &StepError{Step: StepPrepareTrigger, Err: err}
	}
	queueID, err := poll.CoordinateTrigger(ctx, s.tracker, intent, invoke)
	result := TriggerResult{IntentID: intent.IntentID, QueueID: queueID}
	if err != nil {
		return result, &StepError{Step: StepTrigger, Err: err}
	}
	return result, nil
}

// Replay reruns a pipeline build with script as its main script. Jenkins reports
// no queue ID for a replay, so the run is found later by job's build baseline.
// Without a tracker the replay still runs, but nothing follows it.
func (s *Service) Replay(ctx context.Context, job *gojenkins.Job, run *gojenkins.PipelineRun, script string) (TriggerResult, error) {
	if job == nil {
		return TriggerResult{}, ErrNoJob
	}
	if run == nil {
		return TriggerResult{}, ErrNoRun
	}
	invoke := func(ctx context.Context) (int64, error) {
		accepted, err := run.Replay(ctx, map[string]string{"mainScript": script})
		if err == nil && !accepted {
			err = errors.New("jenkins did not accept the replay")
		}
		return 0, err
	}

	intent, err := poll.NewTriggerIntent(s.actor, job.GetDetails().URL, poll.KnownBuildBaseline(job), time.Now())
	if err != nil {
		return TriggerResult{}, &StepError{Step: StepPrepareReplay, Err: err}
	}
	if s.tracker == nil {
		_, err = invoke(ctx)
	} else {
		_, err = poll.CoordinateTrigger(ctx, s.tracker, intent, invoke)
	}
	result := TriggerResult{IntentID: intent.IntentID}
	if err != nil {
		return result, &StepError{Step: StepReplay, Err: err}
	}
	return result, nil
}

// Abort stops a running build. It returns ErrBuildNotFound when Jenkins reports
// 404, ErrBuildFinished when there is nothing left to stop, and ErrStopRefused
// when Jenkins declines.
func (s *Service) Abort(ctx context.Context, job *gojenkins.Job, buildID string) error {
	if job == nil {
		return ErrNoJob
	}
	number, err := strconv.ParseInt(buildID, 10, 64)
	if err != nil {
		return &StepError{Step: StepParseBuildID, Err: err}
	}
	build, err := job.GetBuild(ctx, number)
	if err != nil {
		if isBuildNotFound(err) {
			return &StepError{Step: StepGetBuild, Err: fmt.Errorf("%w: %w", ErrBuildNotFound, err)}
		}
		return &StepError{Step: StepGetBuild, Err: err}
	}
	if !build.Raw.Building {
		return ErrBuildFinished
	}
	// gojenkins' Build.Stop polls the build again and reports success without
	// stopping anything when that poll fails, so post the stop directly.
	response, err := job.Jenkins.Requester.Post(ctx, build.Base+"/stop", nil, nil, nil)
	if err != nil {
		return &StepError{Step: StepStopBuild, Err: err}
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return ErrStopRefused
	}
	return nil
}

func isBuildNotFound(err error) bool {
	if err == nil {
		return false
	}
	var decodeErr *gojenkins.ResponseDecodeError
	if errors.As(err, &decodeErr) {
		return decodeErr.StatusCode == http.StatusNotFound
	}
	return strings.TrimSpace(err.Error()) == "404"
}
