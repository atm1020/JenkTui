package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// smokeJobSpec defines the exact canonical job and required state for E2E smoke runs.
type smokeJobSpec struct {
	path           string
	requiredBuilds int
	expectedStages []string
	expectedLogs   []string
}

type smokeSelectedJob struct {
	def  jobDef
	spec smokeJobSpec
}

type smokeSelection struct {
	folders []folderDef
	jobs    []smokeSelectedJob
}

func (s smokeSelection) jobDefs() []jobDef {
	defs := make([]jobDef, 0, len(s.jobs))
	for _, j := range s.jobs {
		defs = append(defs, j.def)
	}
	return defs
}

// smokeFixtureSpecs returns the minimal canonical job set needed for smoke runs.
func smokeFixtureSpecs() []smokeJobSpec {
	return []smokeJobSpec{
		{
			path:           "DevTeam/Frontend/mobile-app",
			requiredBuilds: 1,
			expectedStages: []string{
				"Checkout",
				"Dependencies",
				"Lint",
				"Unit Tests",
				"Build iOS",
				"Build Android",
				"UI Tests",
				"Publish",
			},
			expectedLogs: []string{
				"Checking out source...",
				"Running unit tests...",
				"Uploading to TestFlight/Play Console...",
			},
		},
		{
			path:           "QA/smoke-tests",
			requiredBuilds: 0,
		},
	}
}

// selectSmokeFixtures selects only the exact canonical jobs and required parent
// folders for smoke runs, reusing the catalog definitions in dev/seed without
// matching unrelated paths or triggering unnecessary historical builds.
func selectSmokeFixtures(folders []folderDef, jobs []jobDef) (smokeSelection, error) {
	specs := smokeFixtureSpecs()

	jobsByPath := make(map[string][]jobDef, len(jobs))
	for _, j := range jobs {
		p := jobPath(j)
		jobsByPath[p] = append(jobsByPath[p], j)
	}

	foldersByPath := make(map[string][]folderDef, len(folders))
	for _, f := range folders {
		p := folderPath(f)
		foldersByPath[p] = append(foldersByPath[p], f)
	}

	selectedJobs := make([]smokeSelectedJob, 0, len(specs))
	requiredFolderPaths := make([]string, 0, 4)
	seenFolder := make(map[string]bool)

	for _, spec := range specs {
		matches := jobsByPath[spec.path]
		switch len(matches) {
		case 0:
			return smokeSelection{}, fmt.Errorf("smoke fixture job %q not found in seed catalog", spec.path)
		case 1:
		default:
			return smokeSelection{}, fmt.Errorf("ambiguous smoke fixture job %q: found %d definitions in seed catalog", spec.path, len(matches))
		}

		cloned, err := cloneJobWithBuildCount(matches[0], spec.requiredBuilds)
		if err != nil {
			return smokeSelection{}, fmt.Errorf("preparing smoke fixture %q: %w", spec.path, err)
		}
		selectedJobs = append(selectedJobs, smokeSelectedJob{
			def:  cloned,
			spec: spec,
		})

		// Collect every ancestor folder in parent-before-child order.
		for depth := 1; depth <= len(cloned.parents); depth++ {
			fp := strings.Join(cloned.parents[:depth], "/")
			if !seenFolder[fp] {
				seenFolder[fp] = true
				requiredFolderPaths = append(requiredFolderPaths, fp)
			}
		}
	}

	selectedFolders := make([]folderDef, 0, len(requiredFolderPaths))
	for _, fp := range requiredFolderPaths {
		matches := foldersByPath[fp]
		switch len(matches) {
		case 0:
			return smokeSelection{}, fmt.Errorf("required smoke folder %q not found in seed catalog", fp)
		case 1:
		default:
			return smokeSelection{}, fmt.Errorf("ambiguous smoke folder %q: found %d definitions in seed catalog", fp, len(matches))
		}
		f := matches[0]
		selectedFolders = append(selectedFolders, folderDef{
			name:    f.name,
			parents: slices.Clone(f.parents),
		})
	}

	return smokeSelection{
		folders: selectedFolders,
		jobs:    selectedJobs,
	}, nil
}

func cloneJobWithBuildCount(j jobDef, count int) (jobDef, error) {
	if count < 0 {
		return jobDef{}, fmt.Errorf("negative build count %d", count)
	}
	out := jobDef{
		name:    j.name,
		parents: slices.Clone(j.parents),
		config:  j.config,
		desc:    j.desc,
	}
	if count == 0 {
		return out, nil
	}
	if len(j.builds) < count {
		return jobDef{}, fmt.Errorf("requested %d build(s), but catalog defines only %d", count, len(j.builds))
	}
	out.builds = make([]map[string]string, count)
	for i := range count {
		if j.builds[i] != nil {
			out.builds[i] = maps.Clone(j.builds[i])
		}
	}
	return out, nil
}

// smokeFixtureDigest computes a deterministic content digest over the selected
// smoke folders, job configs, and expected verification contract.
func smokeFixtureDigest(sel smokeSelection) string {
	h := sha256.New()
	for _, f := range sel.folders {
		fmt.Fprintf(h, "folder:%s\n", folderPath(f))
	}
	for _, j := range sel.jobs {
		fmt.Fprintf(h, "job:%s\nbuilds:%d\nconfig:\n%s\n", jobPath(j.def), j.spec.requiredBuilds, j.def.config)
		for _, stage := range j.spec.expectedStages {
			fmt.Fprintf(h, "stage:%s\n", stage)
		}
		for _, marker := range j.spec.expectedLogs {
			fmt.Fprintf(h, "log:%s\n", marker)
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
