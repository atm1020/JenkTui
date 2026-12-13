package build

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atm1020/gojenkins"
)

const sampleParallelProgressiveHTML = `Started by user <a href='/user/admin'>admin</a>
[Pipeline] Start of Pipeline
<span class="pipeline-new-node" nodeId="3" startId="3" enclosingId="2">[Pipeline] node
</span><span class="pipeline-node-3">Running on <a href='/computer/'>Jenkins</a> in /workspace
</span><span class="pipeline-new-node" nodeId="6" startId="6" enclosingId="5" label="Install">[Pipeline] { (Install)
</span><span class="pipeline-new-node" nodeId="7" enclosingId="6">[Pipeline] echo
</span><span class="pipeline-node-7">Installing deps &amp; tools...
</span><span class="pipeline-new-node" nodeId="9" startId="6">[Pipeline] }
</span><span class="pipeline-new-node" nodeId="20" startId="20" enclosingId="19" label="Unit">[Pipeline] { (Unit)
</span><span class="pipeline-new-node" nodeId="22" startId="22" enclosingId="21" label="Integration">[Pipeline] { (Integration)
</span><span class="pipeline-new-node" nodeId="26" enclosingId="20">[Pipeline] sh
</span><span class="pipeline-new-node" nodeId="28" enclosingId="22">[Pipeline] sh
</span><span class="pipeline-node-26">+ unit-test-1
+ unit-test-2
</span><span class="pipeline-node-28">+ integration-test-1
</span><span class="pipeline-node-26">+ unit-done
</span><span class="pipeline-new-node" nodeId="36" startId="20">[Pipeline] }
</span><span class="pipeline-new-node" nodeId="40" startId="22">[Pipeline] }
</span><span class="pipeline-new-node" nodeId="53" startId="2">[Pipeline] End of Pipeline
</span>java.lang.NoSuchMethodError: No such DSL method 'errors'
Finished: FAILURE
`

func TestParseProgressiveHTMLMapsParallelStagesStepsAndOutsideLines(t *testing.T) {
	stageIDs := map[string]struct{}{
		"6":  {},
		"20": {},
		"22": {},
	}
	var plain bytes.Buffer
	idx, err := parseProgressiveHTML(strings.NewReader(sampleParallelProgressiveHTML), &plain, stageIDs)
	if err != nil {
		t.Fatalf("parseProgressiveHTML error = %v", err)
	}
	if !idx.HasNodeTags {
		t.Fatal("expected HasNodeTags = true")
	}

	plainStr := plain.String()
	if strings.Contains(plainStr, "<span") || strings.Contains(plainStr, "<a ") {
		t.Fatalf("HTML tags leaked into plain log:\n%s", plainStr)
	}
	if !strings.Contains(plainStr, "Installing deps & tools...") {
		t.Fatalf("HTML entity was not unescaped:\n%s", plainStr)
	}

	// Verify stage jump lines and step output jump lines.
	if line, ok := idx.JumpLineForStage("22"); !ok || line != 10 {
		t.Fatalf("JumpLineForStage(Integration=22) = (%d, %v), want (10, true)", line, ok)
	}
	if line, ok := idx.JumpLineForStep("26"); !ok || line != 13 {
		t.Fatalf("JumpLineForStep(Unit sh=26) = (%d, %v), want (13, true) [first output line]", line, ok)
	}
	if line, ok := idx.JumpLineForStep("28"); !ok || line != 15 {
		t.Fatalf("JumpLineForStep(Integration sh=28) = (%d, %v), want (15, true)", line, ok)
	}
	if line, ok := idx.JumpLineForPostStage(); !ok || line != 19 {
		t.Fatalf("JumpLineForPostStage() = (%d, %v), want (19, true)", line, ok)
	}

	// Verify parallel stage extraction cleanly de-interleaves Unit (20) from Integration (22).
	dir := t.TempDir()
	fullPath := filepath.Join(dir, "full.log")
	if err := os.WriteFile(fullPath, plain.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	unitPath := filepath.Join(dir, "unit.log")
	n, err := extractLogRanges(fullPath, idx.StageRanges["20"], unitPath)
	if err != nil || n == 0 {
		t.Fatalf("extractLogRanges(Unit) = (%d, %v)", n, err)
	}
	unitBytes, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	unitText := string(unitBytes)
	if !strings.Contains(unitText, "+ unit-test-1") || !strings.Contains(unitText, "+ unit-done") {
		t.Fatalf("Unit extracted log missing Unit lines:\n%s", unitText)
	}
	if strings.Contains(unitText, "+ integration-test-1") || strings.Contains(unitText, "NoSuchMethodError") {
		t.Fatalf("Unit extracted log leaked Integration or Post-stage lines:\n%s", unitText)
	}

	// Verify Outside-of-stage extraction captures both Pre-stage and Post-stage errors.
	outsidePath := filepath.Join(dir, "outside.log")
	n, err = extractOutsideStageLog(fullPath, idx, outsidePath)
	if err != nil || n == 0 {
		t.Fatalf("extractOutsideStageLog = (%d, %v)", n, err)
	}
	outsideBytes, err := os.ReadFile(outsidePath)
	if err != nil {
		t.Fatal(err)
	}
	outsideText := string(outsideBytes)
	for _, want := range []string{"Pre-stage", "Started by user admin", "Running on Jenkins", "Post-stage", "NoSuchMethodError", "Finished: FAILURE"} {
		if !strings.Contains(outsideText, want) {
			t.Fatalf("outside-stage log missing %q:\n%s", want, outsideText)
		}
	}
	if strings.Contains(outsideText, "+ unit-test-1") || strings.Contains(outsideText, "+ integration-test-1") {
		t.Fatalf("outside-stage log leaked in-stage output:\n%s", outsideText)
	}
}

func TestIndexPlainConsoleLogFallbackMapsSequentialStagesAndOutside(t *testing.T) {
	content := strings.Join([]string{
		"Started by user admin",
		"[Pipeline] Start of Pipeline",
		"[Pipeline] stage",
		"[Pipeline] { (Checkout)",
		"[Pipeline] echo",
		"Checking out...",
		"[Pipeline] }",
		"[Pipeline] // stage",
		"[Pipeline] stage",
		"[Pipeline] { (Build)",
		"Compiling...",
		"[Pipeline] }",
		"[Pipeline] // stage",
		"[Pipeline] End of Pipeline",
		"Finished: SUCCESS",
	}, "\n") + "\n"

	path := filepath.Join(t.TempDir(), "plain.log")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	stages := []gojenkins.PipelineNode{
		{ID: "6", Name: "Checkout"},
		{ID: "12", Name: "Build"},
	}

	idx, err := indexPlainConsoleLog(path, stages)
	if err != nil {
		t.Fatalf("indexPlainConsoleLog error = %v", err)
	}
	if line, ok := idx.JumpLineForStage("6"); !ok || line != 4 {
		t.Fatalf("Checkout start line = (%d, %v), want (4, true)", line, ok)
	}
	if line, ok := idx.JumpLineForStage("12"); !ok || line != 10 {
		t.Fatalf("Build start line = (%d, %v), want (10, true)", line, ok)
	}
	if len(idx.PreStage) == 0 || len(idx.PostStage) == 0 {
		t.Fatalf("expected non-empty pre/post stage ranges, got pre=%v post=%v", idx.PreStage, idx.PostStage)
	}
}

func TestParseProgressiveHTMLSkipsHiddenTimestamperSpan(t *testing.T) {
	rawHTML := strings.Join([]string{
		`<span class="pipeline-new-node" nodeId="10" startId="10" enclosingId="9" label="Prepare">[Pipeline] { (Prepare)`,
		`</span><span class="pipeline-new-node" nodeId="11" startId="11" enclosingId="10">[Pipeline] sh`,
		`</span><span class="pipeline-node-11"><span class="timestamp"><b>09:24:32</b> </span><span style="display: none">[2026-12-05T09:24:32.038Z]</span> Build #2 starting`,
		`</span>`,
	}, "\n") + "\n"

	var out strings.Builder
	stageIDs := map[string]struct{}{"10": {}}
	idx, err := parseProgressiveHTML(strings.NewReader(rawHTML), &out, stageIDs)
	if err != nil {
		t.Fatalf("parseProgressiveHTML error = %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines, got %d: %q", len(lines), out.String())
	}
	if strings.Contains(lines[2], "[2026-12-05T09:24:32.038Z]") {
		t.Fatalf("hidden Timestamper span leaked into plain output: %q", lines[2])
	}
	if !strings.Contains(lines[2], "09:24:32") || !strings.Contains(lines[2], "Build #2 starting") {
		t.Fatalf("unexpected decoded line: %q", lines[2])
	}
	if line, ok := idx.JumpLineForStage("10"); !ok || line != 1 {
		t.Fatalf("Prepare start line = (%d, %v), want (1, true)", line, ok)
	}
}

func TestIndexPlainConsoleLogWithTimestamperPrefix(t *testing.T) {
	content := strings.Join([]string{
		"Started by user admin",
		"[2026-12-05T09:24:31.680Z] [Pipeline] stage",
		"[2026-12-05T09:24:31.681Z] [Pipeline] { (Build)",
		"[2026-12-05T09:24:32.038Z] Compiling...",
		"[2026-12-05T09:24:33.100Z] [Pipeline] }",
		"[2026-12-05T09:24:33.101Z] [Pipeline] // stage",
		"Finished: SUCCESS",
	}, "\n") + "\n"

	path := filepath.Join(t.TempDir(), "ts.log")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	idx, err := indexPlainConsoleLog(path, []gojenkins.PipelineNode{{ID: "12", Name: "Build"}})
	if err != nil {
		t.Fatalf("indexPlainConsoleLog error = %v", err)
	}
	if line, ok := idx.JumpLineForStage("12"); !ok || line != 3 {
		t.Fatalf("Build start line = (%d, %v), want (3, true)", line, ok)
	}
}

func TestIndexPlainConsoleLogMatchesUnknownNestedStageClose(t *testing.T) {
	content := strings.Join([]string{
		"[Pipeline] { (Outer)",
		"outer-before",
		"[Pipeline] { (Inner)",
		"inner-line",
		"[Pipeline] // stage",
		"outer-after",
		"[Pipeline] // stage",
		"Finished: SUCCESS",
	}, "\n") + "\n"

	path := filepath.Join(t.TempDir(), "nested.log")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	// Only Outer is in stage metadata; Inner is unknown.
	idx, err := indexPlainConsoleLog(path, []gojenkins.PipelineNode{{ID: "10", Name: "Outer"}})
	if err != nil {
		t.Fatalf("indexPlainConsoleLog error = %v", err)
	}
	want := []LineRange{{Start: 1, End: 7}}
	if len(idx.StageRanges["10"]) != 1 || idx.StageRanges["10"][0] != want[0] {
		t.Fatalf("Outer StageRanges = %v, want %v", idx.StageRanges["10"], want)
	}
	if len(idx.PostStage) != 1 || idx.PostStage[0] != (LineRange{Start: 8, End: 8}) {
		t.Fatalf("PostStage = %v, want [{8 8}]", idx.PostStage)
	}
}

func TestExtractLogRangesStopsAfterFinalRequestedLine(t *testing.T) {
	dir := t.TempDir()
	fullPath := filepath.Join(dir, "huge.log")
	// Line 2 exceeds the 4 MiB bufio.Scanner limit; requesting only line 1 must succeed.
	hugeLine := strings.Repeat("x", 4*1024*1024+128)
	if err := os.WriteFile(fullPath, []byte("first line\n"+hugeLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(dir, "out.log")
	n, err := extractLogRanges(fullPath, []LineRange{{Start: 1, End: 1}}, outPath)
	if err != nil || n != 1 {
		t.Fatalf("extractLogRanges = (%d, %v), want (1, nil)", n, err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "first line\n" {
		t.Fatalf("extracted = %q, want %q", string(raw), "first line\n")
	}

	outOutside := filepath.Join(dir, "outside.log")
	idx := &LogIndex{PreStage: []LineRange{{Start: 1, End: 1}}}
	n, err = extractOutsideStageLog(fullPath, idx, outOutside)
	if err != nil || n == 0 {
		t.Fatalf("extractOutsideStageLog = (%d, %v), want (>0, nil)", n, err)
	}
}

func TestDownloadAndIndexFullLogFallsBackToMarkerIndexWhenHTMLHasNoNodeTags(t *testing.T) {
	body := "[Pipeline] { (Build)\ncompiling\n[Pipeline] // stage\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/job/demo/3/logText/progressiveHtml" {
			_, _ = w.Write([]byte(body))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	jenkins := gojenkins.CreateJenkins(nil, srv.URL)
	job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
	run := &gojenkins.PipelineRun{
		ID:     "3",
		Base:   "/job/demo/3",
		Job:    job,
		Stages: []gojenkins.PipelineNode{{ID: "12", Name: "Build"}},
	}

	_, idx, err := downloadAndIndexFullLog(context.Background(), run, t.TempDir())
	if err != nil || idx == nil {
		t.Fatalf("downloadAndIndexFullLog = (%v, %v)", idx, err)
	}
	if line, ok := idx.JumpLineForStage("12"); !ok || line != 1 {
		t.Fatalf("JumpLineForStage(12) = (%d, %v), want (1, true)", line, ok)
	}
}

func TestDownloadFullConsoleLogRejectsHTTP404AndPreservesExistingFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html>404 Not Found</html>"))
	}))
	defer srv.Close()

	jenkins := gojenkins.CreateJenkins(nil, srv.URL)
	job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
	run := &gojenkins.PipelineRun{ID: "4", Base: "/job/demo/4", Job: job}

	cacheDir := t.TempDir()
	existingPath := buildLogFilePath(cacheDir, run, 1)
	if err := os.WriteFile(existingPath, []byte("previous valid log\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := downloadFullConsoleLog(context.Background(), run, cacheDir); err == nil {
		t.Fatal("expected error for HTTP 404 without X-Error")
	}
	raw, err := os.ReadFile(existingPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "previous valid log\n" {
		t.Fatalf("existing log was overwritten: %q", string(raw))
	}
}

func TestNestedStageOutputIncludedInParentStageRanges(t *testing.T) {
	t.Run("progressiveHtml", func(t *testing.T) {
		rawHTML := strings.Join([]string{
			`<span class="pipeline-new-node" nodeId="10" enclosingId="2" label="Outer">[Pipeline] { (Outer)`,
			`</span><span class="pipeline-new-node" nodeId="20" enclosingId="10" label="Inner">[Pipeline] { (Inner)`,
			`</span><span class="pipeline-new-node" nodeId="21" enclosingId="20">[Pipeline] sh`,
			`</span><span class="pipeline-node-21">inner output`,
			`</span><span class="pipeline-new-node" nodeId="22" startId="20">[Pipeline] }`,
			`</span><span class="pipeline-new-node" nodeId="12" startId="10">[Pipeline] }`,
			`</span><span class="pipeline-new-node" nodeId="30" enclosingId="2" label="Sibling">[Pipeline] { (Sibling)`,
			`</span><span class="pipeline-new-node" nodeId="31" enclosingId="30">[Pipeline] echo`,
			`</span><span class="pipeline-node-31">sibling output`,
			`</span>`,
		}, "\n") + "\n"

		stageIDs := map[string]struct{}{"10": {}, "20": {}, "30": {}}
		var plain bytes.Buffer
		idx, err := parseProgressiveHTML(strings.NewReader(rawHTML), &plain, stageIDs)
		if err != nil {
			t.Fatalf("parseProgressiveHTML err = %v", err)
		}
		// Outer (10) must include lines 1..6 (including Inner 20 and step 21), not Sibling (30) lines 7..9.
		wantOuter := []LineRange{{Start: 1, End: 6}}
		if len(idx.StageRanges["10"]) != 1 || idx.StageRanges["10"][0] != wantOuter[0] {
			t.Fatalf("Outer StageRanges = %v, want %v", idx.StageRanges["10"], wantOuter)
		}
		wantInner := []LineRange{{Start: 2, End: 5}}
		if len(idx.StageRanges["20"]) != 1 || idx.StageRanges["20"][0] != wantInner[0] {
			t.Fatalf("Inner StageRanges = %v, want %v", idx.StageRanges["20"], wantInner)
		}
		wantSibling := []LineRange{{Start: 7, End: 9}}
		if len(idx.StageRanges["30"]) != 1 || idx.StageRanges["30"][0] != wantSibling[0] {
			t.Fatalf("Sibling StageRanges = %v, want %v", idx.StageRanges["30"], wantSibling)
		}
	})

	t.Run("plainText", func(t *testing.T) {
		content := strings.Join([]string{
			"[Pipeline] { (Outer)",
			"[Pipeline] { (Inner)",
			"inner output",
			"[Pipeline] // stage",
			"[Pipeline] // stage",
			"[Pipeline] { (Sibling)",
			"sibling output",
			"[Pipeline] // stage",
		}, "\n") + "\n"

		path := filepath.Join(t.TempDir(), "nested_plain.log")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		stages := []gojenkins.PipelineNode{
			{ID: "10", Name: "Outer"},
			{ID: "20", Name: "Inner"},
			{ID: "30", Name: "Sibling"},
		}
		idx, err := indexPlainConsoleLog(path, stages)
		if err != nil {
			t.Fatalf("indexPlainConsoleLog err = %v", err)
		}
		if len(idx.StageRanges["10"]) != 1 || idx.StageRanges["10"][0] != (LineRange{Start: 1, End: 5}) {
			t.Fatalf("Outer StageRanges = %v, want [{1 5}]", idx.StageRanges["10"])
		}
		if len(idx.StageRanges["20"]) != 1 || idx.StageRanges["20"][0] != (LineRange{Start: 2, End: 4}) {
			t.Fatalf("Inner StageRanges = %v, want [{2 4}]", idx.StageRanges["20"])
		}
		if len(idx.StageRanges["30"]) != 1 || idx.StageRanges["30"][0] != (LineRange{Start: 6, End: 8}) {
			t.Fatalf("Sibling StageRanges = %v, want [{6 8}]", idx.StageRanges["30"])
		}
	})
}

func TestPlainIndexAndExtractorsHandleLongLineBeforeRequestedRange(t *testing.T) {
	dir := t.TempDir()
	fullPath := filepath.Join(dir, "long_prefix.log")
	hugeLine := strings.Repeat("a", maxLogLineBytes+1024)
	content := strings.Join([]string{
		hugeLine,
		"[Pipeline] { (Build)",
		"target line",
		"[Pipeline] // stage",
		"Finished: SUCCESS",
	}, "\n") + "\n"
	if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	idx, err := indexPlainConsoleLog(fullPath, []gojenkins.PipelineNode{{ID: "10", Name: "Build"}})
	if err != nil {
		t.Fatalf("indexPlainConsoleLog err = %v", err)
	}
	if line, ok := idx.JumpLineForStage("10"); !ok || line != 2 {
		t.Fatalf("JumpLineForStage(10) = (%d, %v), want (2, true)", line, ok)
	}

	stageOut := filepath.Join(dir, "stage.log")
	n, err := extractLogRanges(fullPath, idx.StageRanges["10"], stageOut)
	if err != nil || n != 3 {
		t.Fatalf("extractLogRanges = (%d, %v), want (3, nil)", n, err)
	}
	raw, err := os.ReadFile(stageOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "target line") {
		t.Fatalf("stage extract missing target line: %q", string(raw))
	}

	outsideOut := filepath.Join(dir, "outside.log")
	n, err = extractOutsideStageLog(fullPath, idx, outsideOut)
	if err != nil || n == 0 {
		t.Fatalf("extractOutsideStageLog = (%d, %v), want (>0, nil)", n, err)
	}
}

func TestBuildLogCacheKeyIsWindowsSafeAndPreservesIdentity(t *testing.T) {
	j1 := gojenkins.CreateJenkins(nil, "https://ci-a.example.com:8443")
	j2 := gojenkins.CreateJenkins(nil, "https://ci-b.example.com:8443")
	run1 := &gojenkins.PipelineRun{ID: "7", Base: "https://ci-a.example.com:8443/job/demo/7", Job: &gojenkins.Job{Jenkins: j1}}
	run2 := &gojenkins.PipelineRun{ID: "7", Base: "/job/demo/7", Job: &gojenkins.Job{Jenkins: j2}}

	k1 := buildLogCacheKey(run1)
	k2 := buildLogCacheKey(run2)
	if strings.ContainsAny(k1, `:/\?*<>|"`) {
		t.Fatalf("cache key %q contains Windows-unsafe characters", k1)
	}
	if k1 == k2 {
		t.Fatalf("cache keys collided across servers: %q", k1)
	}
}

func TestProgressiveHTMLParserBoundsUnfinishedRecords(t *testing.T) {
	p := newProgressiveHTMLParser()
	var out bytes.Buffer
	oversizedTag := "<span " + strings.Repeat("a", maxHTMLTagBytes+16)
	if _, err := p.Feed(strings.NewReader(oversizedTag), &out, false); err == nil {
		t.Fatal("expected error for oversized unfinished HTML tag")
	}

	p2 := newProgressiveHTMLParser()
	oversizedLine := strings.Repeat("b", maxLogLineBytes+16)
	if _, err := p2.Feed(strings.NewReader(oversizedLine), &out, false); err == nil {
		t.Fatal("expected error for oversized unfinished log line")
	}
}
