package assistant

import (
	"context"
	"errors"
	"testing"
	"time"

	"subhub/internal/aitrace"
)

func TestReportLifecycle(t *testing.T) {
	for _, ending := range []string{"failed", "cancelled", "restart", "clear"} {
		t.Run(ending, func(t *testing.T) {
			m := ready(t, nil)
			_, external := token(t, m, config().Scope, true)
			entered := make(chan Access, 1)
			release := make(chan struct{})
			m.SetExecutor(func(_ context.Context, _ Settings, a Access, _ Run) (string, error) {
				entered <- a
				<-release
				return "", errors.New("sensitive-provider-message")
			})
			id := must[string](t)(m.Start(Run{Kind: "analysis"}))
			a := <-entered
			defer func() { close(release); m.wg.Wait() }()
			step := aitrace.Step{Index: 1, Kind: "model", Name: "model", Status: "running", At: time.Now().UTC()}
			denied(t, m.Report(external, step))
			ok(t, m.Report(a, step))
			denied(t, m.Report(a, step))
			from := time.Now().Add(-time.Hour).Truncate(time.Minute)
			ok(t, m.NoteEvidence(a, from))
			step.Status = "completed"
			ok(t, m.Report(a, step))
			denied(t, m.Report(a, step))
			step.Index, step.Status = 2, "running"
			ok(t, m.Report(a, step))
			switch ending {
			case "failed":
				ok(t, m.finish(context.Background(), id, "", aitrace.New("permission")))
			case "cancelled":
				ok(t, m.Cancel(id))
			case "restart":
				must[*Manager](t)(New(m.st, nil))
			case "clear":
				ok(t, m.Clear())
			}
			step.Status = "completed"
			denied(t, m.Report(a, step))
			s := must[State](t)(m.State())
			if ending == "clear" {
				if len(s.Runs) != 0 {
					t.Fatal("resurrected run")
				}
				return
			}
			r := s.Runs[0]
			if len(r.Steps) != 2 || r.Steps[1].Status == "running" || !r.EvidenceFrom.Equal(from) || r.Status == "running" {
				t.Fatal(r)
			}
			if ending == "failed" && r.Error != aitrace.Public(aitrace.New("permission")) {
				t.Fatal(r.Error)
			}
		})
	}
}
