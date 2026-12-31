package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const (
	// Container labels that keep how a container was started, next to
	// labelFixtureKey.
	labelStartupKey  = "jenktui.smoke.startup"
	labelFallbackKey = "jenktui.smoke.fallback"
	// labelImageKey keeps the readable name of an image that is run by ID.
	labelImageKey = "jenktui.smoke.image"
	// labelAttemptKey tells which up created a container or volume.
	labelAttemptKey = "jenktui.smoke.attempt"

	startupPreSeeded  = "pre-seeded"
	startupColdSeeded = "cold-seeded"
)

// startPlan says how to create a container.
type startPlan struct {
	image     string
	imageID   string // the checked image, set when preSeeded
	preSeeded bool
	hash      string // fixture hash of the current sources, when it was computed
	fallback  string // why no seeded image was used
}

func (p startPlan) mode() string {
	if p.preSeeded {
		return startupPreSeeded
	}
	return startupColdSeeded
}

// coldStart plans a seed from scratch on the base image. The reason reaches the
// container label, the E2E summary and failure bundles, so it is a message of
// ours and never holds tool output or error text.
func coldStart(hash, format string, args ...any) startPlan {
	reason := fmt.Sprintf(format, args...)
	return startPlan{image: defaultSmokeImage, hash: hash, fallback: reason}
}

func (p startPlan) announceCold(out io.Writer) {
	fmt.Fprintf(out, "Not using a seeded image: %s; seeding from scratch.\n", p.fallback)
}

// startupFacts reads how a container was started from its labels. One without
// them predates seeded boots, so it was seeded from scratch.
func startupFacts(labels map[string]string) (mode, hash, fallback string) {
	if labels[labelStartupKey] == "" {
		return startupColdSeeded, "", ""
	}
	return labels[labelStartupKey], labels[labelFixtureKey], labels[labelFallbackKey]
}

// containerImageRef is the name of the image a container was started from.
func containerImageRef(info containerInspect) string {
	return cmp.Or(info.Config.Labels[labelImageKey], info.Config.Image)
}

// planStart picks the seeded image of the current sources when it can be
// trusted, and otherwise the base image with the reason. What a tool said about a
// failure goes to console only.
func planStart(ctx context.Context, runner cmdRunner, repoRoot string, console io.Writer) startPlan {
	hash, err := seededImageHash(ctx, repoRoot)
	cold := func(format string, args ...any) startPlan { return coldStart(hash, format, args...) }
	if err != nil {
		fmt.Fprintln(console, err)
		return cold("the fixture hash cannot be computed")
	}
	tag := seededImageRepo + ":" + hash

	stdout, stderr, err := runner.Run(ctx, "", "docker", "image", "inspect", tag)
	if err != nil {
		if isDockerNotFound(stderr) {
			return cold("there is no image %s", tag)
		}
		fmt.Fprintln(console, err, stderr)
		return cold("image %s cannot be inspected", tag)
	}
	var images []struct {
		ID           string `json:"Id"`
		Os           string
		Architecture string
		Config       struct{ Labels map[string]string }
	}
	if err := json.Unmarshal([]byte(stdout), &images); err != nil || len(images) == 0 || images[0].ID == "" {
		return cold("the inspect output of image %s cannot be read", tag)
	}
	if images[0].Config.Labels[labelFixtureKey] != hash {
		return cold("image %s does not have fixture label %s", tag, hash)
	}

	server, stderr, err := runner.Run(ctx, "", "docker", "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
	if err != nil {
		fmt.Fprintln(console, err, stderr)
		return cold("the Docker platform is unknown")
	}
	built := images[0].Os + "/" + images[0].Architecture
	if server = strings.TrimSpace(server); built != server {
		return cold("image %s is built for %s and Docker runs %s", tag, built, server)
	}
	return startPlan{image: tag, imageID: images[0].ID, preSeeded: true, hash: hash}
}

func planNewContainer(ctx context.Context, runner cmdRunner, res smokeResources, repoRoot string, logOut, errOut io.Writer) (startPlan, error) {
	plan := planStart(ctx, runner, repoRoot, errOut)
	if plan.preSeeded {
		_, hasHome, err := inspectVolume(ctx, runner, res.Volume)
		if err != nil {
			return startPlan{}, err
		}
		if !hasHome {
			return plan, nil
		}
		// Docker only copies the seeded home into an empty volume.
		plan = coldStart(plan.hash, "volume %s already exists without a container and is reused, "+
			"run up -fresh to replace it with a seeded home", res.Volume)
	}
	plan.announceCold(logOut)
	if _, err := inspectLocalImage(ctx, runner, plan.image); err != nil {
		return startPlan{}, err
	}
	return plan, nil
}
