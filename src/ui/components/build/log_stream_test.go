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
		var offset int
		payloads := []string{"first line\nsecond line\n", "third line\n"}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/5/logText/progressiveText" {
				http.NotFound(w, r)
				return
			}
			start, _ := strconv.Atoi(r.URL.Query().Get("start"))
			if start == 0 {
				offset = len(payloads[0])
				w.Header().Set("X-Text-Size", strconv.Itoa(offset))
				w.Header().Set("X-More-Data", "true")
				_, _ = w.Write([]byte(payloads[0]))
				return
			}
			w.Header().Set("X-Text-Size", strconv.Itoa(offset+len(payloads[1])))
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
		body := "line A\nline B\n"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/job/demo/6/consoleText/" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(body))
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
		body += "line C\nline D\n"
		c2, err := stream.FetchNext(context.Background(), run, nil)
		if err != nil || !reflect.DeepEqual(c2.NewLines, []string{"line C", "line D"}) || c2.TotalLines != 4 {
			t.Fatalf("consoleText chunk 2 = %#v, err=%v", c2, err)
		}
	})
}
