package plugin

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"skin-nexus/server/internal/jobs"
)

// jobWorker claims durable jobs and runs one step at a time. The step runs in
// the plugin's dedicated job VM (instance.jobRt), never the request VM.
func (m *Manager) jobWorker(name string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var nextSweep time.Time
	for {
		select {
		case <-m.ctx.Done():
			return
		case now := <-ticker.C:
			if name == "worker-a" && !now.Before(nextSweep) {
				nextSweep = now.Add(15 * time.Second)
				if err := m.cfg.Jobs.RecoverExpiredLeases(m.ctx, now); err != nil && m.ctx.Err() == nil {
					slog.Warn("plugin: recover jobs", "error", err)
				}
			}
			// A new owner per claim prevents a delayed cleanup from matching
			// a later lease held by the same worker or another process.
			m.runOneJob(name + "-" + txID())
		}
	}
}

func (m *Manager) runOneJob(worker string) {
	// Discovery can requeue jobs before main finishes wiring the account bridge.
	if m.cfg.Jobs == nil || m.accountService() == nil {
		return
	}
	// The account adapter may be present before its outbound callbacks.
	// A closed channel publishes the entire boot sequence to both workers.
	if ready := m.cfg.JobsReady; ready != nil {
		select {
		case <-ready:
		default:
			return
		}
	}
	// Stop taking leases on shutdown. Let an already claimed step record
	// its result with time left on its 90s lease.
	if m.ctx.Err() != nil {
		return
	}
	ctx, cancel := m.workContext(m.ctx, 60*time.Second)
	defer cancel()
	// The lease must outlive the largest step budget (30s) plus DB/PNG work;
	// a 30s lease let another worker reclaim and double-run a live step.
	j, err := m.cfg.Jobs.Claim(ctx, worker, time.Now(), 90*time.Second)
	if err != nil || j == nil {
		return
	}
	m.mu.RLock()
	var rt *runtime
	var sem chan struct{}
	if inst := m.instances[j.Plugin]; inst != nil && inst.enabled && m.changing[j.Plugin] == nil {
		rt, sem = inst.jobRt, inst.jobSem
	}
	m.mu.RUnlock()
	m.runClaimedJob(ctx, worker, j, rt, sem)
}

func (m *Manager) runClaimedJob(ctx context.Context, worker string, j *jobs.Job, rt *runtime, sem chan struct{}) {
	// A step may requeue after a concurrent change has parked its jobs.
	park := rt == nil
	defer func() { m.parkUnavailable(j.Plugin, j.Handler, park) }()
	// Keep the step slot until the cursor/result is durable. Release it
	// before parkUnavailable, which may wait for the change owner.
	var entered bool
	defer func() {
		if entered {
			<-sem
		}
	}()
	// Finalization outlives forced JS interruption, with its own short
	// deadline. Every transition checks both state and lease owner.
	var stepErr error
	var result jobStepResult
	requeue := true
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		q := m.cfg.Jobs
		var err error
		switch {
		case park:
			err = q.ParkClaim(cleanup, j.ID, worker)
		case requeue:
			err = q.Requeue(cleanup, j.ID, worker)
		case stepErr != nil:
			err = q.Fail(cleanup, j.ID, worker, stepErr, j.Attempts+1, j.MaxAttempts)
		case result.Done:
			err = q.Finish(cleanup, j.ID, worker, result.Result)
		default:
			_, err = q.SaveStep(cleanup, j.ID, worker, result.Cursor, result.Progress, result.Message, time.Duration(result.DelayMS)*time.Millisecond)
		}
		err = errors.Join(err, q.SettleCancellation(cleanup, j.ID, worker))
		if err != nil {
			slog.Warn("plugin: finalize job", "job", j.ID, "error", err)
		}
	}()
	if rt == nil {
		return
	}
	if _, ok := rt.jobHandlers[j.Handler]; !ok {
		park = true
		return
	}
	if j.Reclaims > 10 {
		requeue = false
		stepErr = errors.New("job lease repeatedly lost")
		j.Attempts = j.MaxAttempts - 1
		return
	}
	// Two workers may claim two due jobs of the same plugin; the job VM is
	// shared, so serialize steps per instance instead of racing rt.jobUser.
	select {
	case sem <- struct{}{}:
		entered = true
	default:
		return
	}
	if rt.paused.Load() {
		return
	}
	state, err := m.cfg.Jobs.Get(ctx, j.ID)
	if err != nil || state.LeaseOwner != worker || state.State != "running" {
		return
	}
	result, stepErr = rt.runJobStep(ctx, j)
	// Retirement can win after the SQL read but before handler entry.
	// A JS exception with the same text cannot manufacture a free retry.
	requeue = stepErr != nil && (ctx.Err() != nil || errors.Is(stepErr, errRuntimeClosed))
}

func (m *Manager) reconcileJobs(ctx context.Context, name string, inst *instance) error {
	if inst != nil && !inst.enabled {
		return m.cfg.Jobs.PausePlugin(ctx, name)
	}
	var handlers []string
	if inst != nil && inst.jobRt != nil {
		handlers = slices.Sorted(maps.Keys(inst.jobRt.jobHandlers))
	}
	return m.cfg.Jobs.ReconcileHandlers(ctx, name, handlers)
}

func (m *Manager) parkUnavailable(name, handler string, parked bool) {
	m.mu.RLock()
	inst := m.instances[name]
	available := false
	if m.changing[name] == nil && inst != nil && inst.enabled && inst.jobRt != nil {
		_, available = inst.jobRt.jobHandlers[handler]
	}
	m.mu.RUnlock()
	if available && !parked {
		return
	}
	finish, err := m.beginChange(m.ctx, name)
	if err != nil {
		return
	}
	defer finish()
	m.mu.RLock()
	inst = m.instances[name]
	m.mu.RUnlock()
	ctx, cancel := m.workContext(m.ctx, 5*time.Second)
	defer cancel()
	if err := m.reconcileJobs(ctx, name, inst); err != nil {
		slog.Warn("plugin: park jobs", "plugin", name, "error", err)
	}
}
