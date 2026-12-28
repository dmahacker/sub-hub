package assistant

import (
	"database/sql"
	"time"

	"subhub/internal/aitrace"
)

// Report accepts only the runtime's sanitized, serial events. Re-read within
// the grant transaction: a tool may have moved EvidenceFrom since its start.
func (m *Manager) Report(a Access, step aitrace.Step) error {
	if a.TokenID != "" {
		return errDenied
	}
	return m.st.AssistantTx(func(tx *sql.Tx) error {
		r, err := m.check(tx, a)
		if err != nil {
			return err
		}
		n := len(r.Steps)
		switch step.Status {
		case "running":
			if step.Index != n+1 || (n > 0 && r.Steps[n-1].Status == "running") {
				return errInvalid
			}
			r.Steps = append(r.Steps, step)
		case "completed", "failed", "recoverable":
			if n == 0 || step.Index != n {
				return errInvalid
			}
			last := r.Steps[n-1]
			if last.Status != "running" || last.Kind != step.Kind || last.Name != step.Name {
				return errInvalid
			}
			r.Steps[n-1] = step
		default:
			return errInvalid
		}
		return updateRecord(tx, r.ID, r)
	})
}

// Cancellation, a failed progress write or a process restart can leave an
// unfinished step. End it without inventing time spent while offline.
func (r *Run) interrupt(status string, now time.Time) {
	if !now.IsZero() {
		r.DurationMs = max(0, now.Sub(r.At).Milliseconds())
	}
	if n := len(r.Steps); n > 0 && r.Steps[n-1].Status == "running" {
		step := &r.Steps[n-1]
		step.Status = status
		if !now.IsZero() {
			step.DurationMs = max(0, now.Sub(step.At).Milliseconds())
		}
	}
}
