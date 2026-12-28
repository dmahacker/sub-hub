package assistant

import (
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"subhub/internal/routing"
)

func policy(tx *sql.Tx) (Policy, error) {
	p := Policy{Lines: map[string]string{}}
	err := readJSON(tx.QueryRow(`SELECT policy FROM ai_control`), &p)
	return p, err
}

func (m *Manager) Policy() (Policy, error) {
	var p Policy
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		var err error
		p, err = policy(tx)
		return err
	})
	return p, err
}

func validatePolicy(p *Policy) error {
	if strings.TrimSpace(p.Global) == "" || len(p.Global) > 16384 || len(p.Lines) > 1000 {
		return errInvalid
	}
	if p.Lines == nil {
		p.Lines = map[string]string{}
	}
	for id, text := range p.Lines {
		if strings.TrimSpace(id) == "" || len(text) > 4096 {
			return errInvalid
		}
	}
	return nil
}

func (m *Manager) Confirm(p Policy) error {
	if err := validatePolicy(&p); err != nil {
		return err
	}
	return m.st.AssistantTx(func(tx *sql.Tx) error {
		old, err := policy(tx)
		if err != nil {
			return err
		}
		if old.Version != p.Version {
			return errStale
		}
		p.Version++
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE ai_control SET policy=?`, string(raw)); err != nil {
			return err
		}
		return expire(tx, `1`)
	})
}

// Record the original scope alongside suggestions for targeted erasure. Only
// the policy fields are returned in State.Suggestions.
type suggestion struct {
	Policy
	Scope  Scope  `json:"scope"`
	Source string `json:"source"`
	RunID  string `json:"runId"`
}

func (m *Manager) Suggest(a Access, p Policy) error {
	if !a.Write {
		return errDenied
	}
	if err := validatePolicy(&p); err != nil {
		return err
	}
	return m.st.AssistantTx(func(tx *sql.Tx) error {
		run, err := m.check(tx, a)
		if err != nil {
			return err
		}
		current, err := policy(tx)
		if err != nil {
			return err
		}
		p.Version = current.Version
		body := suggestion{p, a.Scope, a.Source, a.RunID}
		_, err = insertRecord(tx, "suggestion", newID(), m.now(), body, run.ID, body)
		return err
	})
}

// staged is the ID of the built-in run that must complete successfully before
// the record becomes visible. MCP calls commit immediately.
func insertRecord(tx *sql.Tx, kind, id string, at time.Time, body any, staged string, key any) (string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	var dedupe any
	if key != nil {
		data, err := json.Marshal(key)
		if err != nil {
			return "", err
		}
		dedupe = hash(data)
		var prior string
		err = tx.QueryRow(`SELECT id FROM ai_records WHERE dedupe=?`, dedupe).Scan(&prior)
		if err == nil {
			return prior, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	_, err = tx.Exec(`INSERT INTO ai_records(kind,id,at,body,staged,dedupe) VALUES(?,?,?,?,?,?)`, kind, id, at.UnixMilli(), string(raw), staged, dedupe)
	return id, err
}

func updateRecord(tx *sql.Tx, id string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE ai_records SET body=? WHERE id=?`, string(raw), id)
	return err
}

func (m *Manager) Submit(a Access, in Proposal) (string, error) {
	if !a.Write {
		return "", errDenied
	}
	var changes []json.RawMessage
	if in.Base < 1 || in.PolicyVersion < 1 || in.Fingerprint == "" || len(in.Changes) > 256<<10 || json.Unmarshal(in.Changes, &changes) != nil || len(changes) == 0 || len(in.Title)+len(in.Reason)+len(in.Risk) > 32768 {
		return "", errInvalid
	}
	var id string
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		run, err := m.check(tx, a)
		if err != nil {
			return err
		}
		current, err := policy(tx)
		if err != nil {
			return err
		}
		if in.PolicyVersion != current.Version {
			return errStale
		}
		var base int64
		if err := tx.QueryRow(`SELECT coalesce(max(version),0) FROM versions`).Scan(&base); err != nil {
			return err
		}
		if base != in.Base {
			return errStale
		}
		p := Proposal{ID: newID(), At: m.now().UTC(), Status: "pending", Base: base, PolicyVersion: current.Version,
			Scope: a.Scope, RunID: a.RunID, Source: a.Source, TokenID: a.TokenID, ParentID: run.Proposal,
			Title: in.Title, Reason: in.Reason, Risk: in.Risk, Manual: in.Manual, Changes: in.Changes, Fingerprint: in.Fingerprint}
		p.EvidenceFrom = run.EvidenceFrom
		if a.TokenID != "" {
			// MCP clients can use evidence from separate authenticated requests.
			p.EvidenceFrom = a.Scope.earliest(p.At)
		}
		// A model retry may rephrase its justification. Identity is the operation,
		// not the prose, within this authenticated run and baseline.
		var ops []routing.Change
		if err := json.Unmarshal(p.Changes, &ops); err != nil {
			return errInvalid
		}
		for i := range ops {
			ops[i].Name = ""
		}
		key := []any{a.RunID, base, current.Version, p.Manual, ops}
		id, err = insertRecord(tx, "proposal", p.ID, p.At, p, run.ID, key)
		return err
	})
	return id, err
}

func (m *Manager) proposal(tx *sql.Tx, id string) (Proposal, error) {
	var p Proposal
	err := readJSON(tx.QueryRow(`SELECT body FROM ai_records WHERE kind='proposal' AND id=? AND staged='' AND at>?`, id, m.now().Add(-retention).UnixMilli()), &p)
	return p, err
}

func (m *Manager) Proposal(id string) (Proposal, error) {
	var p Proposal
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		var err error
		p, err = m.proposal(tx, id)
		return err
	})
	return p, err
}

func (m *Manager) Reject(id, feedback string) error {
	if len(feedback) > 16384 {
		return errInvalid
	}
	return m.st.AssistantTx(func(tx *sql.Tx) error {
		p, err := m.proposal(tx, id)
		if err != nil {
			return err
		}
		if p.Status != "pending" {
			return errStale
		}
		p.Status = "rejected"
		p.Feedback = feedback
		return updateRecord(tx, id, p)
	})
}

func (m *Manager) reviewable(tx *sql.Tx, p Proposal) error {
	stored, err := m.proposal(tx, p.ID)
	if err != nil {
		return err
	}
	if p.Status != "pending" || !reflect.DeepEqual(stored, p) {
		return errStale
	}
	var retained bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM versions WHERE version=?)`, p.Base).Scan(&retained); err != nil {
		return err
	}
	if !retained {
		return errStale
	}
	current, err := policy(tx)
	if err != nil {
		return err
	}
	if p.PolicyVersion != current.Version || current.Version == 0 {
		return errStale
	}
	if p.TokenID != "" {
		t, err := tokenGrant(tx, p.TokenID, -1)
		if err != nil || !t.Write || !t.Scope.equal(p.Scope) {
			return errDenied
		}
	} else {
		cfg, err := settings(tx)
		if err != nil {
			return err
		}
		if !cfg.Enabled || !cfg.Scope.equal(p.Scope) || p.Source != "builtin:"+cfg.Model {
			return errDenied
		}
	}
	return nil
}

func (m *Manager) Reviewable(p Proposal) error {
	return m.st.AssistantTx(func(tx *sql.Tx) error { return m.reviewable(tx, p) })
}

func confirmation(selected []int, stamp string, manual bool) string {
	data, _ := json.Marshal([]any{selected, stamp, manual})
	return hash(data)
}

// Receipt returns zero if unpublished. It survives analysis erasure and
// contains no cleartext changes, prompt, or evidence.
func (m *Manager) Receipt(id string, selected []int, stamp string, manual bool) (int64, error) {
	var v int64
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		var digest string
		err := tx.QueryRow(`SELECT confirmation,version FROM ai_receipts WHERE id=?`, id).Scan(&digest, &v)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if digest != confirmation(selected, stamp, manual) {
			return errStale
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return v, nil
}

// Guard runs inside the caller's publication transaction. The caller must
// recompute and compare the stamp and guard config/revision/cache inputs;
// this callback verifies AI-owned state and consumes the selected groups.
func (m *Manager) Guard(p Proposal, selected []int, stamp string, manual bool) func(*sql.Tx, int64) error {
	return func(tx *sql.Tx, version int64) error {
		if stamp == "" || manual != p.Manual || len(selected) == 0 || version <= p.Base {
			return errInvalid
		}
		if err := m.reviewable(tx, p); err != nil {
			return err
		}
		var groups []json.RawMessage
		if err := json.Unmarshal(p.Changes, &groups); err != nil {
			return err
		}
		chosen := make([]bool, len(groups))
		for _, i := range selected {
			if i < 0 || i >= len(groups) || chosen[i] {
				return errInvalid
			}
			chosen[i] = true
		}
		var accepted, remaining []json.RawMessage
		for i, g := range groups {
			if chosen[i] {
				accepted = append(accepted, g)
			} else {
				remaining = append(remaining, g)
			}
		}
		if len(remaining) > 0 {
			next := p
			next.ParentID = p.ID
			next.ID = newID()
			next.Base = version
			// Do not extend evidence retention by repeatedly splitting a proposal.
			raw, err := json.Marshal(remaining)
			if err != nil {
				return err
			}
			next.Changes = raw
			if _, err = insertRecord(tx, "proposal", next.ID, next.At, next, "", nil); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(accepted)
		if err != nil {
			return err
		}
		published := p
		published.Changes = raw
		published.Version = version
		published.Status = "published"
		if err := updateRecord(tx, p.ID, published); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO ai_receipts(id,confirmation,version) VALUES(?,?,?)`, p.ID, confirmation(selected, stamp, manual), version)
		return err
	}
}
