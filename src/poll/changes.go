package poll

import (
	"context"

	"charm.land/log/v2"
)

// changeLoop notices what other processes write to the shared database: it
// takes over polling of their triggers and runs and reports changed runs.
func (m *Manager) changeLoop() {
	defer m.loopWG.Done()
	timer := m.clock.newTimer(m.config.PollInterval)
	failing := false
	for {
		select {
		case <-m.ctx.Done():
			stopTimer(timer)
			return
		case <-timer.ticks():
		}
		changed, err := m.loadDurableChanges()
		if changed {
			m.markRunsChanged()
		}
		if err != nil && !failing && m.ctx.Err() == nil {
			log.Error("poll: check for changes by other processes", "error", err)
		}
		failing = err != nil
		stopTimer(timer)
		timer.reset(m.config.PollInterval)
	}
}

// loadDurableChanges reloads saved demand when another process has committed
// since the last successful load. The token is read first and kept only on
// success, so a commit during the load, or a failed load, is seen next time.
func (m *Manager) loadDurableChanges() (bool, error) {
	ctx, cancel := context.WithTimeout(m.ctx, m.config.RequestTimeout)
	defer cancel()
	token, err := m.repo.changeToken(ctx)
	if err != nil || token == m.seenChange {
		return false, err
	}
	if err := m.syncActiveRunDemand(ctx); err != nil {
		return false, err
	}
	if err := m.syncTriggerDemand(ctx); err != nil {
		return false, err
	}
	m.seenChange = token
	return true, nil
}
