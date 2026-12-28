package assistant

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunStagingFailureAndRestart(t *testing.T) {
	for _, outcome := range []string{"completed", "failed", "restart", "cancelled", "disable", "clear"} {
		t.Run(outcome, func(t *testing.T) {
			m := ready(t, nil)
			entered := make(chan Access, 1)
			release := make(chan struct{})
			m.SetExecutor(func(ctx context.Context, cfg Settings, a Access, run Run) (string, error) {
				id, err := m.Submit(a, proposal())
				if err != nil {
					t.Error(err)
				}
				if second, err := m.Submit(a, proposal()); err != nil || id != second {
					t.Error("not deduped", err)
				}
				if err := m.Suggest(a, Policy{Global: "draft"}); err != nil {
					t.Error(err)
				}
				entered <- a
				select {
				case <-ctx.Done():
					return "late success", nil
				case <-release:
				}
				if outcome == "failed" {
					return "partial", errors.New("secret-key")
				}
				return "answer", nil
			})
			id := must[string](t)(m.Start(Run{Kind: "analysis", Prompt: "prompt", Source: "forged"}))
			var a Access
			select {
			case a = <-entered:
			case <-time.After(4 * time.Second):
				t.Fatal("not started")
			}
			_, err := m.Start(Run{Kind: "chat", Prompt: "other"})
			denied(t, err)
			s := must[State](t)(m.State())
			if len(s.Suggestions)+len(s.Proposals) != 0 || len(s.Runs) != 1 || s.Runs[0].Source != "builtin:model" {
				t.Fatal(s)
			}
			switch outcome {
			case "cancelled":
				ok(t, m.Cancel(id))
			case "disable":
				cfg := config()
				cfg.Enabled = false
				ok(t, m.SaveSettings(cfg))
			case "restart":
				_ = must[*Manager](t)(New(m.st, nil))
				close(release)
			case "clear":
				ok(t, m.ClearInstance("i"))
			default:
				close(release)
			}
			m.wg.Wait()
			denied(t, m.Check(a))
			s = must[State](t)(m.State())
			if outcome == "clear" {
				if len(s.Runs)+len(s.Suggestions)+len(s.Proposals) != 0 {
					t.Fatal(s)
				}
				return
			}
			if len(s.Runs) != 1 || s.Runs[0].ID != id {
				t.Fatal(s)
			}
			r := s.Runs[0]
			if outcome == "completed" {
				if r.Status != "completed" || r.Answer != "answer" || len(s.Suggestions) != 1 || len(s.Proposals) != 1 || s.Proposals[0].RunID != id {
					t.Fatal(s)
				}
			} else {
				expected := "failed"
				if outcome == "cancelled" || outcome == "disable" {
					expected = "cancelled"
				}
				if r.Status != expected || r.Answer != "" || strings.Contains(r.Error, "secret-key") || len(s.Proposals)+len(s.Suggestions) != 0 {
					t.Fatal(s)
				}
			}
		})
	}
}

func TestRedoAndPreviousScope(t *testing.T) {
	m := ready(t, nil)
	m.SetExecutor(func(ctx context.Context, cfg Settings, a Access, r Run) (string, error) {
		if r.Previous != "" {
			prev, err := m.Previous(a, r.Previous)
			if err != nil || prev.Answer != "ok" {
				t.Error("previous", err)
			}
			parent, err := m.Parent(a, r.Proposal)
			if err != nil || parent.ID != r.Proposal {
				t.Error("parent", err)
			}
		}
		_, err := m.Submit(a, proposal())
		return "ok", err
	})
	first := must[string](t)(m.Start(Run{Kind: "analysis"}))
	m.wg.Wait()
	parent := must[State](t)(m.State()).Proposals[0]
	next := Run{Kind: "analysis", Previous: first, Proposal: parent.ID}
	must[string](t)(m.Start(next))
	m.wg.Wait()
	s := must[State](t)(m.State())
	if len(s.Proposals) != 2 || s.Proposals[0].ParentID != parent.ID || s.Proposals[1].Status != "superseded" {
		t.Fatal(s)
	}
	cfg := config()
	cfg.Scope.Instances = nil
	ok(t, m.SaveSettings(cfg))
	_, err := m.Start(Run{Kind: "analysis", Previous: first})
	denied(t, err)
}

func TestScheduleLocalOnceEvenAfterRestartAndSkipOverlap(t *testing.T) {
	now := time.Date(2026, 12, 1, 19, 0, 0, 0, time.UTC)
	m := ready(t, func() time.Time { return now })
	cfg := config()
	cfg.Schedule = true
	cfg.Timezone = "Asia/Shanghai"
	ok(t, m.SaveSettings(cfg))
	run := func(ctx context.Context, cfg Settings, a Access, r Run) (string, error) { return "ok", nil }
	m.SetExecutor(run)
	ok(t, m.tick())
	m.wg.Wait()
	if s := must[State](t)(m.State()); len(s.Runs) != 1 || s.Runs[0].Kind != "analysis" {
		t.Fatal(s)
	}
	m = must[*Manager](t)(New(m.st, m.now))
	m.SetExecutor(run)
	ok(t, m.tick())
	m.wg.Wait()
	now = now.Add(24 * time.Hour)
	release := make(chan struct{})
	m.SetExecutor(func(ctx context.Context, cfg Settings, a Access, r Run) (string, error) { <-release; return "ok", nil })
	must[string](t)(m.Start(Run{Kind: "chat", Prompt: "test"}))
	ok(t, m.tick())
	close(release)
	m.wg.Wait()
	ok(t, m.tick())
	m.wg.Wait()
	if s := must[State](t)(m.State()); len(s.Runs) != 2 {
		t.Fatal(s)
	}
}

func TestServeStopsRunAndToolAccess(t *testing.T) {
	m := ready(t, nil)
	entered := make(chan Access, 1)
	m.SetExecutor(func(ctx context.Context, cfg Settings, a Access, r Run) (string, error) {
		entered <- a
		<-ctx.Done()
		return "late", nil
	})
	must[string](t)(m.Start(Run{Kind: "analysis"}))
	a := <-entered
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	m.Serve(ctx)
	denied(t, m.Check(a))
	_, err := m.Start(Run{Kind: "analysis"})
	denied(t, err)
	if s := must[State](t)(m.State()); len(s.Runs) != 1 || s.Runs[0].Status != "cancelled" || s.Runs[0].Answer != "" {
		t.Fatal(s)
	}
}

func TestStaticHistoryRollingLookback(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	m := ready(t, func() time.Time { return now })
	cfg := config()
	cfg.Scope.Days = 1
	ok(t, m.SaveSettings(cfg))
	m.SetExecutor(func(_ context.Context, _ Settings, a Access, r Run) (string, error) {
		_, err := m.Submit(a, proposal())
		return "ok", err
	})
	first := must[string](t)(m.Start(Run{Kind: "chat", Prompt: "static"}))
	m.wg.Wait()
	parent := must[State](t)(m.State()).Proposals[0].ID
	now = now.Add(23 * time.Hour)
	second := must[string](t)(m.Start(Run{Kind: "chat", Prompt: "continue", Previous: first, Proposal: parent}))
	m.wg.Wait()
	child := must[State](t)(m.State()).Proposals[0].ID
	now = now.Add(2 * time.Hour)
	for _, in := range []Run{{Previous: first}, {Previous: second}, {Proposal: child}} {
		in.Kind = "analysis"
		if _, err := m.Start(in); err == nil {
			m.wg.Wait()
			t.Errorf("reused stale history: %+v", in)
		}
	}
}

func TestNoteEvidenceLimitsHistoryAndDescendants(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 20, 0, time.UTC)
	m := ready(t, func() time.Time { return now })
	oldest := now.Truncate(time.Minute).Add(-6 * 24 * time.Hour)
	var access Access
	m.SetExecutor(func(_ context.Context, _ Settings, a Access, r Run) (string, error) {
		access = a
		if _, err := m.Submit(a, proposal()); err != nil {
			return "", err
		}
		if err := m.NoteEvidence(a, oldest); err != nil {
			return "", err
		}
		if err := m.NoteEvidence(a, oldest.Add(time.Hour)); err != nil {
			return "", err
		}
		input := proposal()
		input.EvidenceFrom = now
		_, err := m.Submit(a, input)
		return "answer", err
	})
	first := must[string](t)(m.Start(Run{Kind: "analysis", EvidenceFrom: now.Add(-30 * 24 * time.Hour)}))
	m.wg.Wait()
	denied(t, m.NoteEvidence(access, oldest))
	m = must[*Manager](t)(New(m.st, m.now))
	s := must[State](t)(m.State())
	if len(s.Proposals) != 1 || !s.Runs[0].EvidenceFrom.Equal(oldest) || !s.Proposals[0].EvidenceFrom.Equal(oldest) {
		t.Fatal(s)
	}
	parent := s.Proposals[0].ID
	now = now.Add(24 * time.Hour)
	m.SetExecutor(func(_ context.Context, _ Settings, a Access, r Run) (string, error) {
		now = now.Add(time.Minute)
		if _, err := m.Previous(a, first); err == nil {
			t.Error("previous disclosed after window moved")
		}
		if _, err := m.Parent(a, parent); err == nil {
			t.Error("parent disclosed after window moved")
		}
		return "ok", nil
	})
	must[string](t)(m.Start(Run{Kind: "analysis", Previous: first, Proposal: parent}))
	m.wg.Wait()
	for _, in := range []Run{{Previous: first}, {Proposal: parent}} {
		in.Kind = "analysis"
		if _, err := m.Start(in); err == nil {
			m.wg.Wait()
			t.Fatal("accepted stale evidence")
		}
	}
}

func TestEvidenceGrantAndLegacyHistory(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)
	m := ready(t, func() time.Time { return now })
	_, a := token(t, m, config().Scope, true)
	from := now.Truncate(time.Minute).Add(-7 * 24 * time.Hour)
	ok(t, m.NoteEvidence(a, from))
	denied(t, m.NoteEvidence(a, from.Add(-time.Minute)))
	denied(t, m.NoteEvidence(a, now.Add(time.Minute)))
	denied(t, m.NoteEvidence(a, time.Time{}))
	id := must[string](t)(m.Submit(a, proposal()))
	if !must[Proposal](t)(m.Proposal(id)).EvidenceFrom.Equal(from) {
		t.Fatal("MCP proposal lost lookback")
	}
	ok(t, m.Revoke(a.TokenID))
	denied(t, m.NoteEvidence(a, from))
	m.SetExecutor(func(_ context.Context, _ Settings, a Access, r Run) (string, error) {
		_, err := m.Submit(a, proposal())
		return "ok", err
	})
	run := must[string](t)(m.Start(Run{Kind: "analysis"}))
	m.wg.Wait()
	parent := must[State](t)(m.State()).Proposals[0].ID
	ok(t, m.st.AssistantTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE ai_records SET body=json_remove(body,'$.evidenceFrom')`)
		return err
	}))
	for _, in := range []Run{{Previous: run}, {Proposal: parent}} {
		in.Kind = "analysis"
		if _, err := m.Start(in); err == nil {
			m.wg.Wait()
			t.Fatal("missing evidence window trusted")
		}
	}
}

func TestRetryFinishBounded(t *testing.T) {
	m := ready(t, nil)
	for _, want := range []int{2, 3} {
		ctx, cancel := context.WithCancel(t.Context())
		m.active, m.cancel = "job", cancel
		attempts := 0
		m.finalize("job", func() error {
			attempts++
			if want == 2 && attempts == 2 {
				return nil
			}
			return errors.New("storage failure")
		})
		if attempts != want || m.active != "" || ctx.Err() == nil {
			t.Fatalf("attempts=%d active=%q context=%v", attempts, m.active, ctx.Err())
		}
	}
}

func TestReconcileAbandonedRun(t *testing.T) {
	for _, via := range []string{"state", "tick", "start", "cancel", "fallback"} {
		t.Run(via, func(t *testing.T) {
			m := ready(t, nil)
			exec := func(query string) {
				t.Helper()
				ok(t, m.st.AssistantTx(func(tx *sql.Tx) error { _, err := tx.Exec(query); return err }))
			}
			when := "OLD.kind='run'"
			if via == "fallback" {
				when += " AND NEW.body->>'status'='completed'"
			}
			exec(`CREATE TRIGGER fail_finish BEFORE UPDATE ON ai_records WHEN ` + when + ` BEGIN SELECT RAISE(ABORT,'storage failure'); END`)
			var access Access
			m.SetExecutor(func(_ context.Context, _ Settings, a Access, r Run) (string, error) {
				access = a
				if _, err := m.Submit(a, proposal()); err != nil {
					t.Error(err)
				}
				return "answer", m.Suggest(a, Policy{Global: "staged"})
			})
			id := must[string](t)(m.Start(Run{Kind: "analysis"}))
			m.wg.Wait()
			denied(t, m.Check(access))
			if via == "start" {
				if _, err := m.Start(Run{Kind: "analysis"}); err == nil {
					m.wg.Wait()
					t.Fatal("accepted a run before reconciliation")
				}
			}
			if via != "fallback" {
				exec(`DROP TRIGGER fail_finish`)
			}
			want := "failed"
			switch via {
			case "state":
				must[State](t)(m.State())
			case "tick":
				ok(t, m.tick())
			case "start":
				m.SetExecutor(func(context.Context, Settings, Access, Run) (string, error) { return "next", nil })
				must[string](t)(m.Start(Run{Kind: "analysis"}))
				m.wg.Wait()
			case "cancel":
				ok(t, m.Cancel(id))
				want = "cancelled"
			}
			ok(t, m.st.AssistantTx(func(tx *sql.Tx) error {
				r, err := m.run(tx, id)
				if err != nil {
					return err
				}
				var count int
				if err := tx.QueryRow(`SELECT count(*) FROM ai_records WHERE kind<>'run'`).Scan(&count); err != nil {
					return err
				}
				if r.Status != want || r.Answer != "" || count != 0 {
					t.Errorf("run: %+v, staged/output records: %d", r, count)
				}
				return nil
			}))
		})
	}
}
