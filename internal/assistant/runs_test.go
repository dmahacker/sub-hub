package assistant

import (
	"context"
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
