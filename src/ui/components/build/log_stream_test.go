package build

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/atm1020/gojenkins"
)

func TestProgressiveLogStreamHTMLChunksSplitTagsAndDynamicStages(t *testing.T) {
	// Deliberately split chunk 1 -> chunk 2 right in the middle of an HTML span tag
	// and a line, and introduce Stage 2 dynamically in chunk 3.
	chunks := []struct {
		start    string
		nextSize string
		moreData bool
		body     string
	}{
		{
			start:    "0",
			nextSize: "120",
			moreData: true,
			body: "Started by user admin\n" +
				`<span class="pipeline-new-node" nodeId="10" enclosingId="2" label="Build">[Pipeline] { (Build)` + "\n</span>" +
				`<span class="pipeline-new-node" nodeId="11" enclosingId="10">[Pipeline] sh` + "\n</span>" +
				`<span class="pipeline-node-11">building part `,
		},
		{
			// Idle poll: no new bytes yet.
			start:    "120",
			nextSize: "120",
			moreData: true,
			body:     "",
		},
		{
			start:    "120",
			nextSize: "260",
			moreData: true,
			body: "one &amp; two\n</span>" +
				`<span class="pipeline-new-node" nodeId="20" enclosingId="2" label="Test">[Pipeline] { (Test)` + "\n</span>" +
				`<span class="pipeline-new-no`,
		},
		{
			start:    "260",
			nextSize: "380",
			moreData: false,
			body: `de" nodeId="21" enclosingId="20">[Pipeline] sh` + "\n</span>" +
				`<span class="pipeline-node-21">all tests green` + "\n</span>" +
				`Finished: SUCCESS`,
		},
	}

	callIdx := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/job/demo/9/logText/progressiveHtml" {
			http.NotFound(w, r)
			return
		}
		if callIdx >= len(chunks) {
			t.Fatalf("unexpected extra progressiveHtml call %d", callIdx)
		}
		c := chunks[callIdx]
		callIdx++
		if got := r.URL.Query().Get("start"); got != c.start {
			t.Fatalf("call %d start = %q, want %q", callIdx, got, c.start)
		}
		w.Header().Set("X-Text-Size", c.nextSize)
		if c.moreData {
			w.Header().Set("X-More-Data", "true")
		}
		_, _ = w.Write([]byte(c.body))
	}))
	defer srv.Close()

	jenkins := gojenkins.CreateJenkins(nil, srv.URL)
	job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
	run := &gojenkins.PipelineRun{ID: "9", Base: "/job/demo/9", Job: job}

	cacheDir := t.TempDir()
	filePath := filepath.Join(cacheDir, "demo_9.log")
	stream := newProgressiveLogStream(cacheDir, filePath)

	// Chunk 1: only stage 10 known so far; incomplete trailing line stays buffered.
	stages1 := []gojenkins.PipelineNode{{ID: "10", Name: "Build"}}
	c1, err := stream.FetchNext(context.Background(), run, stages1)
	if err != nil {
		t.Fatalf("chunk 1 err = %v", err)
	}
	want1 := []string{"Started by user admin", "[Pipeline] { (Build)", "[Pipeline] sh"}
	if !reflect.DeepEqual(c1.NewLines, want1) || !c1.MoreData || c1.TotalLines != 3 {
		t.Fatalf("chunk 1 = lines:%v more:%v total:%d, want %v/true/3", c1.NewLines, c1.MoreData, c1.TotalLines, want1)
	}

	// Chunk 2: idle poll returns zero new lines.
	c2, err := stream.FetchNext(context.Background(), run, stages1)
	if err != nil {
		t.Fatalf("chunk 2 err = %v", err)
	}
	if len(c2.NewLines) != 0 || !c2.MoreData || c2.TotalLines != 3 {
		t.Fatalf("chunk 2 idle = lines:%v more:%v total:%d, want empty/true/3", c2.NewLines, c2.MoreData, c2.TotalLines)
	}

	// Chunk 3: completes line 4 ("building part one & two") and opens Stage 20.
	stages2 := []gojenkins.PipelineNode{{ID: "10", Name: "Build"}, {ID: "20", Name: "Test"}}
	c3, err := stream.FetchNext(context.Background(), run, stages2)
	if err != nil {
		t.Fatalf("chunk 3 err = %v", err)
	}
	want3 := []string{"building part one & two", "[Pipeline] { (Test)"}
	if !reflect.DeepEqual(c3.NewLines, want3) || !c3.MoreData || c3.TotalLines != 5 {
		t.Fatalf("chunk 3 = lines:%v more:%v total:%d, want %v/true/5", c3.NewLines, c3.MoreData, c3.TotalLines, want3)
	}

	// Chunk 4: finishes split `<span class="pipeline-new-node"...>` tag, appends step 21 + unterminated final line.
	c4, err := stream.FetchNext(context.Background(), run, stages2)
	if err != nil {
		t.Fatalf("chunk 4 err = %v", err)
	}
	want4 := []string{"[Pipeline] sh", "all tests green", "Finished: SUCCESS"}
	if !reflect.DeepEqual(c4.NewLines, want4) || c4.MoreData || c4.TotalLines != 8 {
		t.Fatalf("chunk 4 = lines:%v more:%v total:%d, want %v/false/8", c4.NewLines, c4.MoreData, c4.TotalLines, want4)
	}

	// Verify stage/step indexing across chunk boundaries.
	if got := sliceNewLinesForRanges(c4.Index.StageRanges["20"], 5, c4.NewLines); !reflect.DeepEqual(got, []string{"[Pipeline] sh", "all tests green"}) {
		t.Fatalf("stage 20 new lines = %v, want [[Pipeline] sh, all tests green]", got)
	}
	if got := sliceNewLinesForRanges(c4.Index.StepRanges["21"], 5, c4.NewLines); !reflect.DeepEqual(got, []string{"[Pipeline] sh", "all tests green"}) {
		t.Fatalf("step 21 new lines = %v, want [[Pipeline] sh, all tests green]", got)
	}
	if c4.Index.OutsideLineCount() != 2 { // line 1 (Pre-stage) + line 8 (Post-stage)
		t.Fatalf("OutsideLineCount() = %d, want 2", c4.Index.OutsideLineCount())
	}

	raw, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	gotLines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(gotLines) != 8 || gotLines[3] != "building part one & two" || gotLines[7] != "Finished: SUCCESS" {
		t.Fatalf("persisted log file unexpected:\n%s", string(raw))
	}
}

func TestProgressiveLogStreamFallsBackToProgressiveTextAndConsoleText(t *testing.T) {
	t.Run("progressiveText", func(t *testing.T) {
		payloads := []string{"first line\nsecond line\n", "third line\n"}
		wantSecondStart := len(payloads[0])
		var mu sync.Mutex
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/5/logText/progressiveText" {
				http.NotFound(w, r)
				return
			}
			rawStart := r.URL.Query().Get("start")
			if rawStart == "" {
				t.Errorf("missing start query parameter")
				http.Error(w, "missing start", http.StatusBadRequest)
				return
			}
			start, err := strconv.Atoi(rawStart)
			if err != nil {
				t.Errorf("malformed start query parameter %q: %v", rawStart, err)
				http.Error(w, "bad start", http.StatusBadRequest)
				return
			}
			mu.Lock()
			call := calls
			calls++
			mu.Unlock()
			if call == 0 {
				if start != 0 {
					t.Errorf("first progressiveText start = %d, want 0", start)
				}
				w.Header().Set("X-Text-Size", strconv.Itoa(wantSecondStart))
				w.Header().Set("X-More-Data", "true")
				_, _ = w.Write([]byte(payloads[0]))
				return
			}
			if start != wantSecondStart {
				t.Errorf("second progressiveText start = %d, want %d", start, wantSecondStart)
				http.Error(w, "unexpected start", http.StatusBadRequest)
				return
			}
			w.Header().Set("X-Text-Size", strconv.Itoa(wantSecondStart+len(payloads[1])))
			_, _ = w.Write([]byte(payloads[1]))
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "5", Base: "/job/demo/5", Job: job}

		dir := t.TempDir()
		stream := newProgressiveLogStream(dir, filepath.Join(dir, "demo_5.log"))

		c1, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil || !c1.MoreData || !reflect.DeepEqual(c1.NewLines, []string{"first line", "second line"}) {
			t.Fatalf("progressiveText chunk 1 = %#v, err=%v", c1, err)
		}
		c2, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil || c2.MoreData || !reflect.DeepEqual(c2.NewLines, []string{"third line"}) || c2.TotalLines != 3 {
			t.Fatalf("progressiveText chunk 2 = %#v, err=%v", c2, err)
		}
	})

	t.Run("consoleText", func(t *testing.T) {
		var mu sync.Mutex
		body := "line A\nline B\n"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/6/consoleText/" {
				http.NotFound(w, r)
				return
			}
			mu.Lock()
			snapshot := body
			mu.Unlock()
			_, _ = w.Write([]byte(snapshot))
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "6", Base: "/job/demo/6", Job: job}

		dir := t.TempDir()
		stream := newProgressiveLogStream(dir, filepath.Join(dir, "demo_6.log"))

		c1, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil || !reflect.DeepEqual(c1.NewLines, []string{"line A", "line B"}) {
			t.Fatalf("consoleText chunk 1 = %#v, err=%v", c1, err)
		}
		mu.Lock()
		body += "line C\nline D\n"
		mu.Unlock()
		c2, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil || !reflect.DeepEqual(c2.NewLines, []string{"line C", "line D"}) || c2.TotalLines != 4 {
			t.Fatalf("consoleText chunk 2 = %#v, err=%v", c2, err)
		}
	})
}

func TestProgressiveLogStreamReviewRegressions(t *testing.T) {
	t.Run("idle progressiveText rebuilds index when stage metadata arrives", func(t *testing.T) {
		payload := "[Pipeline] { (Build)\ncompiling\n[Pipeline] // stage\n"
		var mu sync.Mutex
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/7/logText/progressiveText" {
				http.NotFound(w, r)
				return
			}
			mu.Lock()
			call := calls
			calls++
			mu.Unlock()
			w.Header().Set("X-Text-Size", strconv.Itoa(len(payload)))
			w.Header().Set("X-More-Data", "true")
			if call == 0 {
				_, _ = w.Write([]byte(payload))
			}
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "7", Base: "/job/demo/7", Job: job}

		dir := t.TempDir()
		stream := newProgressiveLogStream(dir, filepath.Join(dir, "demo_7.log"))

		c1, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil || c1.Index == nil {
			t.Fatalf("chunk 1 = %#v, err=%v", c1, err)
		}
		if len(c1.Index.StageRanges) != 0 {
			t.Fatalf("expected no stages yet, got %v", c1.Index.StageRanges)
		}

		// Idle poll with newly arrived stage metadata must return rebuilt index.
		stages := []gojenkins.PipelineNode{{ID: "10", Name: "Build"}}
		c2, err := stream.FetchNext(context.Background(), run, stages)
		if err != nil || c2.Index == nil {
			t.Fatalf("idle chunk 2 = %#v, err=%v", c2, err)
		}
		if line, ok := c2.Index.JumpLineForStage("10"); !ok || line != 1 {
			t.Fatalf("idle JumpLineForStage(10) = (%d, %v), want (1, true)", line, ok)
		}
	})

	t.Run("progressiveHtml without node tags falls back to marker index", func(t *testing.T) {
		body := "[Pipeline] { (Build)\nhello\n[Pipeline] // stage\n"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/8/logText/progressiveHtml" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("X-Text-Size", strconv.Itoa(len(body)))
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "8", Base: "/job/demo/8", Job: job}

		dir := t.TempDir()
		stream := newProgressiveLogStream(dir, filepath.Join(dir, "demo_8.log"))
		stages := []gojenkins.PipelineNode{{ID: "10", Name: "Build"}}

		c, err := stream.FetchNext(context.Background(), run, stages)
		if err != nil || c.Index == nil {
			t.Fatalf("FetchNext = %#v, err=%v", c, err)
		}
		if line, ok := c.Index.JumpLineForStage("10"); !ok || line != 1 {
			t.Fatalf("JumpLineForStage(10) = (%d, %v), want (1, true)", line, ok)
		}
	})

	t.Run("consoleText holds partial trailing line and rejects 404", func(t *testing.T) {
		var mu sync.Mutex
		status := http.StatusNotFound
		body := "not found"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/9/consoleText/" {
				http.NotFound(w, r)
				return
			}
			mu.Lock()
			st, b := status, body
			mu.Unlock()
			w.WriteHeader(st)
			_, _ = w.Write([]byte(b))
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "9", Base: "/job/demo/9", Status: "IN_PROGRESS", Job: job}

		dir := t.TempDir()
		filePath := filepath.Join(dir, "demo_9.log")
		stream := newProgressiveLogStream(dir, filePath)

		// 404 without X-Error must fail and keep endpoint detection active.
		if _, err := stream.FetchNext(context.Background(), run, nil); err == nil {
			t.Fatal("expected error for 404 consoleText")
		}
		if stream.endpoint != streamEndpointAuto {
			t.Fatalf("endpoint = %v, want streamEndpointAuto after failed first poll", stream.endpoint)
		}

		// Snapshot 1: unterminated partial line "abc" must not be persisted or counted.
		mu.Lock()
		status = http.StatusOK
		body = "abc"
		mu.Unlock()
		c1, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil {
			t.Fatalf("consoleText poll 1 err = %v", err)
		}
		if len(c1.NewLines) != 0 || c1.TotalLines != 0 {
			t.Fatalf("poll 1 = lines:%v total:%d, want empty/0", c1.NewLines, c1.TotalLines)
		}

		// Snapshot 2: line completes and second line arrives.
		mu.Lock()
		body = "abcdef\nnext\n"
		mu.Unlock()
		c2, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil {
			t.Fatalf("consoleText poll 2 err = %v", err)
		}
		if !reflect.DeepEqual(c2.NewLines, []string{"abcdef", "next"}) || c2.TotalLines != 2 {
			t.Fatalf("poll 2 = lines:%v total:%d, want [abcdef next]/2", c2.NewLines, c2.TotalLines)
		}

		// Snapshot 3: build finishes with unterminated final line -> flushed on terminal status.
		mu.Lock()
		body = "abcdef\nnext\nFinished: SUCCESS"
		mu.Unlock()
		run.Status = "SUCCESS"
		c3, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil {
			t.Fatalf("consoleText poll 3 err = %v", err)
		}
		if !reflect.DeepEqual(c3.NewLines, []string{"Finished: SUCCESS"}) || c3.TotalLines != 3 {
			t.Fatalf("poll 3 = lines:%v total:%d, want [Finished: SUCCESS]/3", c3.NewLines, c3.TotalLines)
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != "abcdef\nnext\nFinished: SUCCESS\n" {
			t.Fatalf("persisted console log = %q, want %q", string(raw), "abcdef\nnext\nFinished: SUCCESS\n")
		}
	})

	t.Run("failed local write preserves endpoint detection and rolls back parser state", func(t *testing.T) {
		body := "A\nB\nC"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/10/logText/progressiveHtml" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("X-Text-Size", strconv.Itoa(len(body)))
			w.Header().Set("X-More-Data", "true")
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "10", Base: "/job/demo/10", Job: job}

		dir := t.TempDir()
		// Make filePath a directory so os.Rename(tmpPath, filePath) fails locally.
		filePath := filepath.Join(dir, "demo_10.log")
		if err := os.Mkdir(filePath, 0o700); err != nil {
			t.Fatal(err)
		}
		stream := newProgressiveLogStream(dir, filePath)

		if _, err := stream.FetchNext(context.Background(), run, nil); err == nil {
			t.Fatal("expected local rename failure")
		}
		if stream.endpoint != streamEndpointAuto {
			t.Fatalf("endpoint = %v, want streamEndpointAuto", stream.endpoint)
		}
		if stream.htmlParser.totalLines != 0 || stream.htmlParser.lineBuf.Len() != 0 {
			t.Fatalf("parser was not rolled back: totalLines=%d lineBuf=%q", stream.htmlParser.totalLines, stream.htmlParser.lineBuf.String())
		}

		// Fix the local path and retry -> must use progressiveHtml and produce clean A, B without "CA".
		if err := os.Remove(filePath); err != nil {
			t.Fatal(err)
		}
		c, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil {
			t.Fatalf("retry FetchNext err = %v", err)
		}
		if stream.endpoint != streamEndpointProgressiveHTML {
			t.Fatalf("endpoint after retry = %v, want progressiveHtml", stream.endpoint)
		}
		if !reflect.DeepEqual(c.NewLines, []string{"A", "B"}) {
			t.Fatalf("retry NewLines = %v, want [A B]", c.NewLines)
		}
	})

	t.Run("missing X-Text-Size is rejected without mutating stream", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/job/demo/11/logText/progressiveHtml" {
				// 200 OK but missing X-Text-Size header.
				_, _ = w.Write([]byte("line 1\n"))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "11", Base: "/job/demo/11", Job: job}

		dir := t.TempDir()
		filePath := filepath.Join(dir, "demo_11.log")
		stream := newProgressiveLogStream(dir, filePath)
		stream.endpoint = streamEndpointProgressiveHTML

		if _, err := stream.FetchNext(context.Background(), run, nil); err == nil {
			t.Fatal("expected error for missing X-Text-Size")
		}
		if stream.initialized || stream.totalLines != 0 || stream.offset != 0 {
			t.Fatalf("stream mutated on invalid header: init=%v total=%d offset=%d", stream.initialized, stream.totalLines, stream.offset)
		}
	})

	t.Run("progressiveHtml preserves step ownership across independently closed responses", func(t *testing.T) {
		responses := []struct {
			nextSize string
			moreData bool
			body     string
		}{
			{
				nextSize: "150",
				moreData: true,
				body: `<span class="pipeline-new-node" nodeId="10" enclosingId="2" label="Build">[Pipeline] { (Build)` + "\n</span>" +
					`<span class="pipeline-new-node" nodeId="11" enclosingId="10">[Pipeline] sh` + "\n</span>" +
					`<span class="pipeline-node-11">step line 1` + "\n</span>",
			},
			{
				// Jenkins FileLogStorage closed the span at the end of response 1;
				// response 2 resumes mid-step with plain text before the next node transition.
				nextSize: "240",
				moreData: false,
				body: "step line 2\nstep line 3\n" +
					`<span class="pipeline-new-node" nodeId="12" startId="10">[Pipeline] }` + "\n</span>" +
					`<span class="pipeline-new-node" nodeId="13" startId="2">[Pipeline] End of Pipeline` + "\n</span>" +
					"Finished: SUCCESS\n",
			},
		}
		var mu sync.Mutex
		callIdx := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/12/logText/progressiveHtml" {
				http.NotFound(w, r)
				return
			}
			mu.Lock()
			idx := callIdx
			callIdx++
			mu.Unlock()
			resp := responses[idx]
			w.Header().Set("X-Text-Size", resp.nextSize)
			if resp.moreData {
				w.Header().Set("X-More-Data", "true")
			}
			_, _ = w.Write([]byte(resp.body))
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "12", Base: "/job/demo/12", Job: job}
		stages := []gojenkins.PipelineNode{{ID: "10", Name: "Build"}}

		dir := t.TempDir()
		stream := newProgressiveLogStream(dir, filepath.Join(dir, "demo_12.log"))

		if _, err := stream.FetchNext(context.Background(), run, stages); err != nil {
			t.Fatalf("poll 1 err = %v", err)
		}
		c2, err := stream.FetchNext(context.Background(), run, stages)
		if err != nil {
			t.Fatalf("poll 2 err = %v", err)
		}
		// Lines 2..5: [Pipeline] sh (2), step line 1 (3), step line 2 (4), step line 3 (5).
		wantStep := []LineRange{{Start: 2, End: 5}}
		if !reflect.DeepEqual(c2.Index.StepRanges["11"], wantStep) {
			t.Fatalf("StepRanges[11] = %v, want %v", c2.Index.StepRanges["11"], wantStep)
		}
		wantStage := []LineRange{{Start: 1, End: 6}}
		if !reflect.DeepEqual(c2.Index.StageRanges["10"], wantStage) {
			t.Fatalf("StageRanges[10] = %v, want %v", c2.Index.StageRanges["10"], wantStage)
		}
		// Lines 7..8 ([Pipeline] End of Pipeline, Finished: SUCCESS) remain PostStage.
		wantPost := []LineRange{{Start: 7, End: 8}}
		if !reflect.DeepEqual(c2.Index.PostStage, wantPost) {
			t.Fatalf("PostStage = %v, want %v", c2.Index.PostStage, wantPost)
		}
	})

	t.Run("consoleText treats RUNNING as active and keeps partial line pending", func(t *testing.T) {
		var mu sync.Mutex
		body := "abc"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/13/consoleText/" {
				http.NotFound(w, r)
				return
			}
			mu.Lock()
			b := body
			mu.Unlock()
			_, _ = w.Write([]byte(b))
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "13", Base: "/job/demo/13", Status: "RUNNING", Job: job}

		dir := t.TempDir()
		stream := newProgressiveLogStream(dir, filepath.Join(dir, "demo_13.log"))

		c1, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil {
			t.Fatalf("poll 1 err = %v", err)
		}
		if len(c1.NewLines) != 0 || c1.TotalLines != 0 {
			t.Fatalf("RUNNING partial line flushed early: lines=%v total=%d", c1.NewLines, c1.TotalLines)
		}

		mu.Lock()
		body = "abcdef\nnext\n"
		mu.Unlock()
		c2, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil {
			t.Fatalf("poll 2 err = %v", err)
		}
		if !reflect.DeepEqual(c2.NewLines, []string{"abcdef", "next"}) || c2.TotalLines != 2 {
			t.Fatalf("poll 2 = lines:%v total:%d, want [abcdef next]/2", c2.NewLines, c2.TotalLines)
		}
	})

	t.Run("progressiveText rejects oversized unfinished line without advancing offset", func(t *testing.T) {
		oversized := strings.Repeat("z", maxLogLineBytes+16)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/14/logText/progressiveText" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("X-Text-Size", strconv.Itoa(len(oversized)))
			w.Header().Set("X-More-Data", "true")
			_, _ = w.Write([]byte(oversized))
		}))
		defer srv.Close()

		jenkins := gojenkins.CreateJenkins(nil, srv.URL)
		job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
		run := &gojenkins.PipelineRun{ID: "14", Base: "/job/demo/14", Job: job}

		dir := t.TempDir()
		stream := newProgressiveLogStream(dir, filepath.Join(dir, "demo_14.log"))
		stream.endpoint = streamEndpointProgressiveText

		if _, err := stream.FetchNext(context.Background(), run, nil); err == nil {
			t.Fatal("expected error for oversized unfinished progressiveText line")
		}
		if stream.initialized || stream.offset != 0 || stream.totalLines != 0 {
			t.Fatalf("stream state mutated on oversized record: init=%v offset=%d total=%d", stream.initialized, stream.offset, stream.totalLines)
		}
	})
}
