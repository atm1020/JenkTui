package e2e

import (
	db "database/sql"
	web "net/http"
	files "os"
	shell "os/exec"
	"sync"
	clock "time"

	app "github.com/atm1020/jenktui/src/example"
)

func broken(group *sync.WaitGroup) {
	_ = shell.Command("tmux", "capture-pane")
	_ = app.Internal
	_, _ = db.Open("sqlite", "example.db")
	_, _ = files.Create("example.db")
	_, _ = web.Post("http://example.invalid/job/shared/build", "text/plain", nil)
	pause := clock.Sleep
	pause(clock.Second)
	group.Wait()
	for true {
	}
}
