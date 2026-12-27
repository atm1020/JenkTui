package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const scenarioBuildActionsArtifacts = "build-actions-artifacts"

type jenkinsArtifact struct {
	FileName     string `json:"fileName"`
	RelativePath string `json:"relativePath"`
}

type buildArtifactsResponse struct {
	Number    int64             `json:"number"`
	Result    string            `json:"result"`
	Artifacts []jenkinsArtifact `json:"artifacts"`
}

func registerBuildArtifactsScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioBuildActionsArtifacts,
		Routes: []string{
			"build-actions/artifacts-select",
			"build-actions/artifacts-all",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Open artifact-generator build page, test empty selection guard, download selected and all artifacts, dismiss open-folder prompt, and verify mode 0600 and SHA-256 against Jenkins",
		Run:         runBuildActionsArtifacts,
	})
}

func runBuildActionsArtifacts(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	if _, err := sc.Start(ctx); err != nil {
		return err
	}
	if err := assertHomeScreen(ctx, sc); err != nil {
		return err
	}
	sess := sc.Session()

	baseline, err := observeJobState(ctx, sess, artifactJobAPI, "artifact-generator artifacts baseline")
	if err != nil {
		return err
	}
	err = validateCompletedJobBaseline(baseline, artifactJobPath)
	sc.RecordPrecondition("artifacts fixture", "idle buildable artifact-generator with a successful build", fmt.Sprintf("%+v", baseline), err)
	if err != nil {
		return err
	}
	buildNum := baseline.Builds[0].Number

	artifacts, err := observeBuildArtifacts(ctx, sess, artifactJobURLPath, buildNum)
	if err != nil {
		return err
	}
	if len(artifacts) < 2 {
		return fmt.Errorf("expected at least 2 artifacts on %s #%d, got %d: %+v", artifactJobPath, buildNum, len(artifacts), artifacts)
	}
	coverageArt, found := findArtifactByName(artifacts, "coverage.csv")
	if !found {
		return fmt.Errorf("artifact coverage.csv not found on %s #%d: %+v", artifactJobPath, buildNum, artifacts)
	}

	if err := openJobViaGlobalSearch(ctx, sess, artifactJobName, artifactJobPath, "DevTeam » Backend", artifactJobCrumb, int(buildNum)); err != nil {
		return err
	}
	if err := openSelectedBuildPage(ctx, sess, buildNum); err != nil {
		return err
	}
	if _, err := sess.Wait(ctx, regexp.MustCompile(`Artifacts:`), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Artifacts summary on build #%d: %w", buildNum, err)
	}
	if err := snap(ctx, sess, "artifacts-before"); err != nil {
		return err
	}

	// 1. Selective download dialog (build-actions/artifacts-select).
	dlg := driver.DialogRegion("Download artifacts")
	if err := sess.SendKeys(ctx, "d"); err != nil {
		return fmt.Errorf("opening Download artifacts dialog: %w", err)
	}
	wantZeroCount := fmt.Sprintf("0 of %d selected", len(artifacts))
	if err := mustWait(ctx, sess, "waiting for Download artifacts dialog", dlg,
		driver.Present(coverageArt.FileName)); err != nil {
		return err
	}
	if err := waitDialogRightMeta(ctx, sess, "Download artifacts", wantZeroCount, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Download artifacts count %q: %w", wantZeroCount, err)
	}
	// Empty selection must warn and stay open.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting empty artifact selection: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for empty selection warning", dlg,
		driver.Present("Select at least one artifact")); err != nil {
		return err
	}
	// Move down to coverage.csv and select it.
	if err := selectArtifactInDialog(ctx, sess, dlg, artifacts, coverageArt.FileName); err != nil {
		return err
	}
	if err := snap(ctx, sess, "artifacts-selected"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("confirming selected artifact download: %w", err)
	}
	if err := waitAndDismissDownloadConfirm(ctx, sess, 1, "artifacts-select-confirm"); err != nil {
		return err
	}
	saveDir, err := findArtifactSaveDir(sess.HomeDir(), buildNum)
	if err != nil {
		return err
	}
	if err := verifyDownloadedArtifact(ctx, sess, saveDir, artifactJobURLPath, buildNum, coverageArt); err != nil {
		return err
	}

	// 2. Download all artifacts directly (build-actions/artifacts-all).
	if err := sess.SendKeys(ctx, "D"); err != nil {
		return fmt.Errorf("pressing D to download all artifacts: %w", err)
	}
	if err := waitAndDismissDownloadConfirm(ctx, sess, len(artifacts), "artifacts-all-confirm"); err != nil {
		return err
	}
	for _, art := range artifacts {
		if err := verifyDownloadedArtifact(ctx, sess, saveDir, artifactJobURLPath, buildNum, art); err != nil {
			return fmt.Errorf("artifact %s: %w", art.FileName, err)
		}
	}
	return snap(ctx, sess, "artifacts-after")
}

func observeBuildArtifacts(ctx context.Context, sess DriverSession, jobURLPath string, buildNum int64) ([]jenkinsArtifact, error) {
	body, err := sess.Jenkins(ctx, fmt.Sprintf("%s%d/api/json?tree=number,result,artifacts[fileName,relativePath]", jobURLPath, buildNum))
	if err != nil {
		return nil, fmt.Errorf("reading artifacts metadata for #%d: %w", buildNum, err)
	}
	var parsed buildArtifactsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decoding artifacts metadata for #%d: %w", buildNum, err)
	}
	return parsed.Artifacts, sess.Note(fmt.Sprintf("build #%d artifacts: %+v", buildNum, parsed.Artifacts))
}

func findArtifactByName(artifacts []jenkinsArtifact, name string) (jenkinsArtifact, bool) {
	for _, a := range artifacts {
		if a.FileName == name {
			return a, true
		}
	}
	return jenkinsArtifact{}, false
}

func selectArtifactInDialog(ctx context.Context, sess DriverSession, dlg driver.RegionSpec, artifacts []jenkinsArtifact, fileName string) error {
	names := make([]string, len(artifacts))
	for i, a := range artifacts {
		names[i] = a.FileName
	}
	slices.Sort(names)
	targetIdx := slices.Index(names, fileName)
	if targetIdx < 0 {
		return fmt.Errorf("artifact %q not found in %v", fileName, names)
	}
	// Step one row at a time and wait for the cursor to land on each expected row
	// before sending the next key, so we cannot overshoot.
	for i, name := range names[:targetIdx+1] {
		rowRe := regexp.MustCompile(`\[\s\]\s+` + regexp.QuoteMeta(name))
		if err := mustWait(ctx, sess, fmt.Sprintf("waiting for artifact %s selected", name), dlg,
			driver.SelectedRegex(rowRe)); err != nil {
			return err
		}
		if i < targetIdx {
			if err := sess.SendKeys(ctx, "j"); err != nil {
				return fmt.Errorf("moving down in Download artifacts dialog: %w", err)
			}
		}
	}
	if err := sess.SendKeys(ctx, "Space"); err != nil {
		return fmt.Errorf("toggling artifact %s: %w", fileName, err)
	}
	checkedRe := regexp.MustCompile(`\[x\]\s+` + regexp.QuoteMeta(fileName))
	if err := mustWait(ctx, sess, "waiting for checked "+fileName, dlg,
		driver.PresentRegex(checkedRe)); err != nil {
		return err
	}
	return waitDialogRightMeta(ctx, sess, "Download artifacts", fmt.Sprintf("1 of %d selected", len(artifacts)), driver.DefaultWaitTimeout)
}

func waitAndDismissDownloadConfirm(ctx context.Context, sess DriverSession, count int, snapName string) error {
	confirmDlg := driver.DialogRegion("Confirm")
	wantMsg := fmt.Sprintf("Downloaded %d artifact(s). Open folder?", count)
	if err := mustWait(ctx, sess, "waiting for download confirmation dialog", confirmDlg,
		driver.Present(wantMsg)); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for Artifacts saved to toast", driver.FooterRegion(),
		driver.Present("Artifacts saved to")); err != nil {
		return err
	}
	if err := snap(ctx, sess, snapName); err != nil {
		return err
	}
	// Dismiss with 'n' so we never launch the host file manager.
	if err := sess.SendKeys(ctx, "n"); err != nil {
		return fmt.Errorf("dismissing open-folder confirmation: %w", err)
	}
	return sess.WaitRegionGone(ctx, confirmDlg, driver.DefaultWaitTimeout)
}

func findArtifactSaveDir(homeDir string, buildNum int64) (string, error) {
	root := filepath.Join(homeDir, ".local", "share", "JenkTui", "artifacts")
	wantBuild := fmt.Sprintf("%d", buildNum)
	var match string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == wantBuild {
			match = p
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("searching for downloaded artifacts dir under %s: %w", root, err)
	}
	if match == "" {
		return "", fmt.Errorf("could not find build %s artifact dir under %s", wantBuild, root)
	}
	return match, nil
}

func verifyDownloadedArtifact(ctx context.Context, sess DriverSession, saveDir, jobURLPath string, buildNum int64, art jenkinsArtifact) error {
	localPath := filepath.Join(saveDir, art.FileName)
	info, err := os.Stat(localPath)
	if err != nil {
		return fmt.Errorf("stat downloaded artifact %s: %w", localPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		return fmt.Errorf("artifact %s permissions = %04o, want 0600", art.FileName, perm)
	}
	localBytes, err := os.ReadFile(localPath)
	if err != nil {
		return fmt.Errorf("reading downloaded artifact %s: %w", localPath, err)
	}
	remotePath := fmt.Sprintf("%s%d/artifact/%s", jobURLPath, buildNum, strings.TrimPrefix(art.RelativePath, "/"))
	remoteBytes, err := sess.Jenkins(ctx, remotePath)
	if err != nil {
		return fmt.Errorf("fetching Jenkins artifact %s: %w", remotePath, err)
	}
	localSum := sha256Hex(localBytes)
	remoteSum := sha256Hex(remoteBytes)
	if localSum != remoteSum {
		return fmt.Errorf("artifact %s sha256 mismatch: local=%s (%d bytes) jenkins=%s (%d bytes)",
			art.FileName, localSum, len(localBytes), remoteSum, len(remoteBytes))
	}
	return sess.Note(fmt.Sprintf("verified artifact %s mode=0600 bytes=%d sha256=%s", art.FileName, len(localBytes), localSum))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
