package assistant

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"strings"
	"time"
)

func (m *Manager) SetExecutor(f Executor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.execute = f
}

func (m *Manager) run(tx *sql.Tx, id string) (Run, error) {
	var r Run
	err := readJSON(tx.QueryRow(`SELECT body FROM ai_records WHERE id=? AND kind='run' AND at>?`, id, m.now().Add(-retention).UnixMilli()), &r)
	return r, err
}

func (s Scope) covers(other Scope) bool {
	if s.Days < other.Days || (!s.AllTraffic && other.AllTraffic) {
		return false
	}
	for _, id := range other.Instances {
		if !slices.Contains(s.Instances, id) {
			return false
		}
	}
	for _, id := range other.Devices {
		if !slices.Contains(s.Devices, id) {
			return false
		}
	}
	return true
}

func (m *Manager) previous(tx *sql.Tx, scope Scope, id string) (Run, error) {
	r, err := m.run(tx, id)
	if err != nil || r.Status != "completed" || !scope.covers(r.Scope) {
		return Run{}, errDenied
	}
	return r, nil
}

// Previous and Parent only disclose records explicitly selected by the
// administrator for this run. MCP has no conversation access.
func (m *Manager) Previous(a Access, id string) (Run, error) {
	var r Run
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		current, err := m.check(tx, a)
		if err != nil || id == "" || current.Previous != id {
			return errDenied
		}
		r, err = m.previous(tx, a.Scope, id)
		return err
	})
	return r, err
}

func (m *Manager) parent(tx *sql.Tx, scope Scope, id string) (Proposal, error) {
	p, err := m.proposal(tx, id)
	if err != nil || (p.Status != "pending" && p.Status != "rejected") || !scope.covers(p.Scope) {
		return Proposal{}, errDenied
	}
	return p, nil
}

func (m *Manager) Parent(a Access, id string) (Proposal, error) {
	var p Proposal
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		current, err := m.check(tx, a)
		if err != nil || id == "" || current.Proposal != id {
			return errDenied
		}
		p, err = m.parent(tx, a.Scope, id)
		return err
	})
	return p, err
}

func (m *Manager) Start(in Run) (string, error) {
	if len(in.Prompt) > 32768 || (in.Kind != "analysis" && in.Kind != "policy" && in.Kind != "chat") || (in.Kind == "chat" && strings.TrimSpace(in.Prompt) == "") {
		return "", errInvalid
	}
	return m.start(in, false)
}

func (m *Manager) start(in Run, scheduled bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return "", errDenied
	}
	var cfg Settings
	var r Run
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		var err error
		if cfg, err = settings(tx); err != nil {
			return err
		}
		now := m.now()
		if scheduled {
			if err := m.prune(tx); err != nil {
				return err
			}
			if !cfg.Enabled || !cfg.Schedule {
				return nil
			}
			loc, err := time.LoadLocation(cfg.Timezone)
			if err != nil {
				return err
			}
			local := now.In(loc)
			if local.Format("15:04") != cfg.Time {
				return nil
			}
			// Claim the local day even if another run overlaps the scheduled
			// minute. This survives restart, clock rollback and repeated DST hours.
			day := local.Format(time.DateOnly)
			res, err := tx.Exec(`UPDATE ai_control SET last_day=? WHERE last_day<?`, day, day)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil || n == 0 || m.active != "" {
				return err
			}
		}
		if !cfg.Enabled || m.execute == nil {
			return errDenied
		}
		if m.active != "" {
			return errors.New("已有 AI 任务在运行")
		}
		if in.Previous != "" {
			if _, err := m.previous(tx, cfg.Scope, in.Previous); err != nil {
				return err
			}
		}
		if in.Proposal != "" {
			if _, err := m.parent(tx, cfg.Scope, in.Proposal); err != nil {
				return err
			}
		}
		r = Run{ID: newID(), Kind: in.Kind, Prompt: in.Prompt, Previous: in.Previous, Proposal: in.Proposal,
			At: now.UTC(), Source: "builtin:" + cfg.Model, Status: "running", Scope: cfg.Scope}
		_, err = insertRecord(tx, "run", r.ID, r.At, r, "", nil)
		return err
	})
	if err != nil || r.ID == "" {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	m.active = r.ID
	m.cancel = cancel
	a := Access{Scope: r.Scope, Source: r.Source, Write: true, RunID: r.ID, request: r.ID, ctx: ctx}
	execute := m.execute
	m.wg.Go(func() {
		defer cancel()
		answer, err := execute(ctx, cfg, a, r)
		m.mu.Lock()
		defer m.mu.Unlock()
		if err := m.finish(ctx, r.ID, answer, err); err != nil {
			log.Print("AI 任务结果保存失败")
		}
		m.active = ""
		m.cancel = nil
	})
	return r.ID, nil
}

func abort(tx *sql.Tx, id string) error {
	if _, err := tx.Exec(`DELETE FROM ai_records WHERE staged=?`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE ai_records SET body=json_set(body,'$.status','cancelled') WHERE id=? AND kind='run' AND body->>'status'='running'`, id)
	return err
}

func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id == "" || id != m.active {
		return errStale
	}
	if err := m.st.AssistantTx(func(tx *sql.Tx) error { return abort(tx, id) }); err != nil {
		return err
	}
	m.cancel()
	return nil
}

func (m *Manager) finish(ctx context.Context, id, answer string, execErr error) error {
	return m.st.AssistantTx(func(tx *sql.Tx) error {
		var running bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM ai_records WHERE id=? AND kind='run' AND body->>'status'='running')`, id).Scan(&running); err != nil || !running {
			return err
		}
		r, err := m.run(tx, id)
		if err != nil {
			return err
		}
		if execErr != nil || ctx.Err() != nil || len(answer) > 128<<10 {
			if _, err := tx.Exec(`DELETE FROM ai_records WHERE staged=?`, id); err != nil {
				return err
			}
			// Never persist raw transport/tool errors, which may include credentials.
			r.Status = "failed"
			r.Error = "AI 运行失败"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				r.Error = "AI 运行超时"
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				r.Status = "cancelled"
				r.Error = ""
			}
		} else {
			r.Status = "completed"
			r.Answer = answer
			if r.Proposal != "" {
				if _, err := tx.Exec(`UPDATE ai_records SET body=json_set(body,'$.status','superseded')
 WHERE id=? AND kind='proposal' AND body->>'status'='pending' AND EXISTS(
 SELECT 1 FROM ai_records WHERE staged=? AND kind='proposal' AND body->>'status'='pending')`, r.Proposal, id); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`UPDATE ai_records SET staged='' WHERE staged=?`, id); err != nil {
				return err
			}
		}
		return updateRecord(tx, id, r)
	})
}

func (m *Manager) tick() error { _, err := m.start(Run{Kind: "analysis"}, true); return err }

// Serve runs local-time scheduling and retention until shutdown. Call once.
func (m *Manager) Serve(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := m.tick(); err != nil {
			log.Print("AI 调度检查失败")
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	m.mu.Lock()
	m.stopped = true
	if m.cancel != nil {
		m.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}
