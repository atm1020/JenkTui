package job

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestAnimationWorkloadRendersAndAdvances(t *testing.T) {
	w := newAnimationWorkload(t)
	before := w.page.View()
	plain := ansi.Strip(before)
	for _, text := range []string{"animation-profile", "Health Score: 80%", "[1] builds", "[2] stages", "#120", "Stage 1", "Stage 2"} {
		if !strings.Contains(plain, text) {
			t.Fatalf("workload is missing visible %q:\n%s", text, plain)
		}
	}
	// One frame must advance both the shared spinner (header + running build row)
	// and the running stage's timeline pulse bar.
	spinnerBefore := w.page.spinnerModel.View()
	pulseBefore := w.page.stagesPane.pulseBar().View()
	w.advance()
	after := w.page.View()
	if after == before {
		t.Fatal("animation frame did not change the page")
	}
	if w.page.spinnerModel.View() == spinnerBefore || w.page.stagesPane.pulseBar().View() == pulseBefore {
		t.Fatal("animation frame did not advance spinner and pulse together")
	}
	if !strings.Contains(after, w.page.spinnerModel.View()) {
		t.Fatal("animation frame did not render the advanced spinner")
	}
}
