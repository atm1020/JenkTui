package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/gojenkins"
)

// DefaultWaitPollInterval is the default delay between Jenkins status polls
// while waiting for a triggered build to finish.
const DefaultWaitPollInterval = time.Second

// ErrQueueItemDeleted is returned when Jenkins removes a queue item before it
// starts executing a build.
var ErrQueueItemDeleted = errors.New("jenkins queue item was removed before a build started")

// WaitOptions configures how WaitForBuild polls Jenkins.
type WaitOptions struct {
	PollInterval time.Duration
}

// WaitOutcome reports the observed state of a triggered build after waiting.
// When WaitForBuild returns a timeout or cancellation error, BuildNumber and
// BuildURL are populated if the queue item had already started executing.
type WaitOutcome struct {
	JobName     string
	JobURL      string
	IntentID    string
	QueueID     int64
	BuildNumber int64
	BuildURL    string
	Result      string
	Building    bool
}

// WaitForBuild polls Jenkins for the build created from outcome.QueueID until
// it finishes or ctx is canceled. It never aborts or stops the Jenkins build.
func (s *Service) WaitForBuild(ctx context.Context, outcome TriggerOutcome, opts WaitOptions) (WaitOutcome, error) {
	if s.jenkins == nil || s.jenkins.Requester == nil {
		return WaitOutcome{}, ErrNoClient
	}
	requester, ok := s.jenkins.Requester.(*gojenkins.Requester)
	if !ok {
		return WaitOutcome{}, errors.New("jenkins requester does not expose its HTTP transport")
	}
	if outcome.QueueID <= 0 {
		return WaitOutcome{}, errors.New("cannot wait for build without a positive queue ID")
	}

	interval := opts.PollInterval
	if interval <= 0 {
		interval = DefaultWaitPollInterval
	}

	wait := WaitOutcome{
		JobName:  outcome.JobName,
		JobURL:   outcome.JobURL,
		IntentID: outcome.IntentID,
		QueueID:  outcome.QueueID,
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if wait.BuildNumber == 0 {
			num, buildURL, canceled, err := pollQueueItem(ctx, requester, wait.QueueID)
			if err != nil {
				if ctx.Err() != nil {
					return wait, ctx.Err()
				}
				return wait, err
			}
			if canceled {
				wait.Result = "ABORTED"
				return wait, nil
			}
			if num > 0 {
				wait.BuildNumber = num
				wait.BuildURL = resolveBuildURL(buildURL, wait.JobURL, num)
				wait.Building = true
			}
		}

		if wait.BuildNumber > 0 {
			buildURL, building, result, err := pollBuildStatus(ctx, requester, wait.BuildURL)
			if err != nil {
				if ctx.Err() != nil {
					return wait, ctx.Err()
				}
				return wait, err
			}
			if buildURL != "" {
				wait.BuildURL = buildURL
			}
			wait.Building = building
			if !building && result != "" {
				wait.Result = strings.ToUpper(strings.TrimSpace(result))
				return wait, nil
			}
		}

		select {
		case <-ctx.Done():
			return wait, ctx.Err()
		case <-ticker.C:
		}
	}
}

func resolveBuildURL(executableURL, jobURL string, number int64) string {
	if strings.TrimSpace(executableURL) != "" {
		return strings.TrimRight(executableURL, "/") + "/"
	}
	return strings.TrimRight(jobURL, "/") + "/" + strconv.FormatInt(number, 10) + "/"
}

func pollQueueItem(ctx context.Context, requester *gojenkins.Requester, queueID int64) (number int64, buildURL string, canceled bool, err error) {
	endpoint := strings.TrimRight(requester.Base, "/") + "/queue/item/" + strconv.FormatInt(queueID, 10) + "/api/json"
	resp, err := doJenkinsGET(ctx, requester, endpoint)
	if err != nil {
		return 0, "", false, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		_, _ = io.Copy(io.Discard, resp.Body)
		return 0, "", false, ErrQueueItemDeleted
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return 0, "", false, fmt.Errorf("queue item %d returned HTTP %d", queueID, resp.StatusCode)
	}

	var payload struct {
		Canceled   bool `json:"cancelled"`
		Executable struct {
			Number int64  `json:"number"`
			URL    string `json:"url"`
		} `json:"executable"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return 0, "", false, err
	}
	if payload.Executable.Number > 0 {
		return payload.Executable.Number, payload.Executable.URL, false, nil
	}
	if payload.Canceled {
		return 0, "", true, nil
	}
	return 0, "", false, nil
}

func pollBuildStatus(ctx context.Context, requester *gojenkins.Requester, buildURL string) (url string, building bool, result string, err error) {
	endpoint := strings.TrimRight(buildURL, "/") + "/api/json?tree=number,url,building,result"
	resp, err := doJenkinsGET(ctx, requester, endpoint)
	if err != nil {
		return "", false, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return "", false, "", fmt.Errorf("build status %s returned HTTP %d", buildURL, resp.StatusCode)
	}

	var payload struct {
		URL      string `json:"url"`
		Building bool   `json:"building"`
		Result   string `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", false, "", err
	}
	return payload.URL, payload.Building, payload.Result, nil
}

func doJenkinsGET(ctx context.Context, requester *gojenkins.Requester, endpoint string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if requester.BasicAuth != nil {
		req.SetBasicAuth(requester.BasicAuth.Username, requester.BasicAuth.Password)
	}
	client := requester.Client
	if client == nil {
		client = http.DefaultClient
	}
	return client.Do(req)
}
