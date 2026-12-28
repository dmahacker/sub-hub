package assistant

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"subhub/internal/model"
	"subhub/internal/store"
)

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T { t.Helper(); ok(t, err); return v }
}

func denied(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("unexpected success")
	}
}

func setup(t *testing.T, now func() time.Time) *Manager {
	t.Helper()
	st := must[*store.Store](t)(store.Open(t.TempDir()))
	t.Cleanup(func() { ok(t, st.Close()) })
	must[int64](t)(st.Publish(model.Config{}, time.Now()))
	return must[*Manager](t)(New(st, now))
}

func config() Settings {
	return Settings{Enabled: true, MCPEnabled: true, Model: "model", APIKey: "secret-key", BaseURL: "https://model.example", Scope: Scope{Devices: []string{"d"}, Instances: []string{"i"}, Days: 7}}
}

func ready(t *testing.T, now func() time.Time) *Manager {
	m := setup(t, now)
	ok(t, m.SaveSettings(config()))
	ok(t, m.Confirm(Policy{Global: "global", Lines: map[string]string{"l": "line"}}))
	return m
}

func token(t *testing.T, m *Manager, scope Scope, write bool) (string, Access) {
	secret := must[string](t)(m.CreateToken(Token{Name: "client", Scope: scope, Write: write}))
	return secret, must[Access](t)(m.Authenticate(secret))
}

func proposal() Proposal {
	return Proposal{Base: 1, PolicyVersion: 1, Title: "test", Reason: "reason", Risk: "risk", Fingerprint: "fp", Changes: json.RawMessage(`[{"domain":"a.example"},{"domain":"b.example"}]`)}
}

func TestSettingsAndDigestOnlyTokens(t *testing.T) {
	m := setup(t, nil)
	s := must[Settings](t)(m.Settings())
	if s.Enabled || s.MCPEnabled || s.Schedule || s.Time != "03:00" || s.Scope.Days != 7 {
		t.Fatalf("defaults: %+v", s)
	}
	for _, bad := range []Settings{{Scope: Scope{Days: 36}}, {Time: "25:00"}, {Timezone: "invalid/zone"}} {
		denied(t, m.SaveSettings(bad))
	}
	cfg := config()
	cfg.Enabled = false
	ok(t, m.SaveSettings(cfg))
	cfg.APIKey = ""
	ok(t, m.SaveSettings(cfg))
	if must[Settings](t)(m.Settings()).APIKey != "secret-key" {
		t.Fatal("lost key")
	}
	cfg.BaseURL = "https://other.example"
	denied(t, m.SaveSettings(cfg))
	secret, a := token(t, m, Scope{}, false)
	if a.Write || len(a.Scope.Instances) > 0 || a.Scope.AllTraffic || a.Scope.Days != 7 {
		t.Fatalf("expanded scope: %+v", a.Scope)
	}
	ok(t, m.st.AssistantTx(func(tx *sql.Tx) error {
		var digest []byte
		if err := tx.QueryRow(`SELECT digest FROM ai_tokens`).Scan(&digest); err != nil {
			return err
		}
		want := sha256.Sum256([]byte(secret))
		if string(digest) != string(want[:]) {
			t.Error("not a SHA256 digest")
		}
		return nil
	}))
	state := must[State](t)(m.State())
	raw := string(must[[]byte](t)(json.Marshal(state)))
	if !state.Settings.HasKey || strings.Contains(raw, "secret-key") || strings.Contains(raw, secret) || len(state.Tokens) != 1 {
		t.Fatal("admin state exposed credentials or lost token")
	}
	_, err := m.Authenticate(a.TokenID)
	denied(t, err)
	denied(t, m.Suggest(a, Policy{Global: "global"}))
	_, err = m.Submit(a, proposal())
	denied(t, err)
	a.Write = true
	denied(t, m.Check(a))
	ok(t, m.Revoke(a.TokenID))
	_, err = m.Authenticate(secret)
	denied(t, err)
}

func TestPolicyCASSubmissionAndRevocation(t *testing.T) {
	m := setup(t, nil)
	ok(t, m.SaveSettings(config()))
	_, a := token(t, m, config().Scope, true)
	p := proposal()
	p.PolicyVersion = 0
	_, err := m.Submit(a, p)
	denied(t, err)
	pol := Policy{Global: "intent"}
	ok(t, m.Suggest(a, pol))
	ok(t, m.Suggest(a, pol))
	if s := must[State](t)(m.State()); len(s.Suggestions) != 1 || s.Policy.Version != 0 {
		t.Fatal("suggestions should not commit")
	}
	ok(t, m.Confirm(pol))
	denied(t, m.Confirm(pol))
	p = proposal()
	p.Source = "spoof"
	p.Scope.AllTraffic = true
	p.Status = "published"
	p.Version = 7
	id := must[string](t)(m.Submit(a, p))
	p.Reason = "new reason"
	p.Changes = json.RawMessage(`[{"domain":"a.example","name":"用途"},{"domain":"b.example"}]`)
	if must[string](t)(m.Submit(a, p)) != id {
		t.Fatal("duplicate proposal")
	}
	saved := must[Proposal](t)(m.Proposal(id))
	if saved.Source != "mcp:"+a.TokenID || saved.Status != "pending" || saved.Version != 0 || saved.Scope.AllTraffic || saved.TokenID != a.TokenID {
		t.Fatal(saved)
	}
	ok(t, m.Reviewable(saved))
	ok(t, m.Reject(id, "feedback"))
	denied(t, m.Reviewable(saved))
	if p := must[Proposal](t)(m.Proposal(id)); p.Status != "rejected" || p.Feedback != "feedback" {
		t.Fatal(p)
	}
	if must[Policy](t)(m.Policy()).Global != "intent" {
		t.Fatal("automatic policy change")
	}
	_, b := token(t, m, config().Scope, true)
	id = must[string](t)(m.Submit(b, proposal()))
	saved = must[Proposal](t)(m.Proposal(id))
	ok(t, m.Revoke(b.TokenID))
	denied(t, m.Check(b))
	denied(t, m.Reviewable(saved))
	if must[Proposal](t)(m.Proposal(id)).Status != "expired" {
		t.Fatal("live after revoke")
	}
}

func TestAccessBoundToAuthenticatedToken(t *testing.T) {
	m := ready(t, nil)
	_, read := token(t, m, config().Scope, false)
	_, write := token(t, m, config().Scope, true)
	read.TokenID, read.Source, read.Write = write.TokenID, write.Source, true
	denied(t, m.Check(read))
	_, err := m.Submit(read, proposal())
	denied(t, err)
}

func TestRetrySameGuardAfterRollback(t *testing.T) {
	m := ready(t, nil)
	_, a := token(t, m, config().Scope, true)
	in := proposal()
	in.Manual = true
	id := must[string](t)(m.Submit(a, in))
	p := must[Proposal](t)(m.Proposal(id))
	guard := m.Guard(p, []int{0, 1}, "confirmed", true)
	rollback := errors.New("rollback")
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		if err := guard(tx, 2); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	ok(t, m.st.AssistantTx(func(tx *sql.Tx) error { return guard(tx, 2) }))
	if s := must[State](t)(m.State()); len(s.Proposals) != 1 || s.Proposals[0].Status != "published" {
		t.Fatal(s)
	}
}

func TestClearAndRetention(t *testing.T) {
	now := time.Now()
	m := ready(t, func() time.Time { return now })
	_, a := token(t, m, config().Scope, true)
	_, b := token(t, m, Scope{Instances: []string{"other"}}, true)
	ok(t, m.Suggest(a, Policy{Global: "remove"}))
	ok(t, m.Suggest(b, Policy{Global: "keep"}))
	id := must[string](t)(m.Submit(a, proposal()))
	other := must[string](t)(m.Submit(b, proposal()))
	ok(t, m.ClearInstance("i"))
	denied(t, m.Check(a))
	_, err := m.Proposal(id)
	denied(t, err)
	s := must[State](t)(m.State())
	if len(s.Suggestions) != 1 || s.Suggestions[0].Global != "keep" || len(s.Proposals) != 1 || s.Proposals[0].ID != other {
		t.Fatal(s)
	}
	now = now.Add(35 * 24 * time.Hour)
	_, err = m.Proposal(other)
	denied(t, err)
	s = must[State](t)(m.State())
	if len(s.Suggestions)+len(s.Proposals) != 0 || s.Policy.Version != 1 {
		t.Fatal(s)
	}
	_, c := token(t, m, config().Scope, true)
	must[string](t)(m.Submit(c, proposal()))
	ok(t, m.Clear())
	s = must[State](t)(m.State())
	if len(s.Proposals) != 0 || len(s.Tokens) != 3 || s.Policy.Version != 1 {
		t.Fatal(s)
	}
}

func TestGuardRollbackReplayAndPartial(t *testing.T) {
	m := ready(t, nil)
	_, a := token(t, m, config().Scope, true)
	id := must[string](t)(m.Submit(a, proposal()))
	p := must[Proposal](t)(m.Proposal(id))
	approve := func(selected []int, manual, rollback bool) error {
		return m.st.AssistantTx(func(tx *sql.Tx) error {
			if err := m.Guard(p, selected, "stamp", manual)(tx, 2); err != nil {
				return err
			}
			if rollback {
				return errors.New("rollback")
			}
			return nil
		})
	}
	for _, bad := range [][]int{nil, {-1}, {2}, {0, 0}} {
		denied(t, approve(bad, false, false))
	}
	sel := []int{1}
	denied(t, approve(sel, true, false))
	denied(t, approve(sel, false, true))
	if must[int64](t)(m.Receipt(id, sel, "stamp", false)) != 0 {
		t.Fatal("phantom publish")
	}
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { errs <- approve(sel, false, false) })
	}
	wg.Wait()
	if (<-errs == nil) == (<-errs == nil) {
		t.Fatal("expected exactly one successful approval")
	}
	s := must[State](t)(m.State())
	if len(s.Proposals) != 2 {
		t.Fatal(s)
	}
	for _, r := range s.Proposals {
		if r.ID == id {
			if r.Status != "published" || r.Version != 2 || string(r.Changes) != `[{"domain":"b.example"}]` {
				t.Fatal(r)
			}
		} else if r.Status != "pending" || r.ParentID != id || r.Base != 2 || string(r.Changes) != `[{"domain":"a.example"}]` {
			t.Fatal(r)
		}
	}
	ok(t, m.Clear())
	if must[int64](t)(m.Receipt(id, sel, "stamp", false)) != 2 {
		t.Fatal("lost receipt")
	}
	_, err := m.Receipt(id, sel, "wrong", false)
	denied(t, err)
	_, err = m.Receipt(id, []int{0}, "stamp", false)
	denied(t, err)
	_, err = m.Receipt(id, sel, "stamp", true)
	denied(t, err)
}

func TestGuardRevalidatesProposalPolicyAndPermission(t *testing.T) {
	for _, test := range []string{"tamper", "policy", "disable", "revoke", "reject", "clear", "expire", "pruned"} {
		t.Run(test, func(t *testing.T) {
			now := time.Now()
			m := ready(t, func() time.Time { return now })
			_, a := token(t, m, config().Scope, true)
			id := must[string](t)(m.Submit(a, proposal()))
			p := must[Proposal](t)(m.Proposal(id))
			switch test {
			case "tamper":
				p.Changes = json.RawMessage(`[{}]`)
			case "policy":
				ok(t, m.Confirm(Policy{Version: 1, Global: "new"}))
			case "disable":
				cfg := config()
				cfg.MCPEnabled = false
				ok(t, m.SaveSettings(cfg))
				ok(t, m.SaveSettings(config()))
				denied(t, m.Check(a))
			case "revoke":
				ok(t, m.Revoke(a.TokenID))
			case "reject":
				ok(t, m.Reject(id, ""))
			case "clear":
				ok(t, m.Clear())
			case "expire":
				now = now.Add(36 * 24 * time.Hour)
			case "pruned":
				for range 20 {
					must[int64](t)(m.st.Publish(model.Config{}, now))
				}
				denied(t, m.Reviewable(p))
			}
			denied(t, m.st.AssistantTx(func(tx *sql.Tx) error { return m.Guard(p, []int{0}, "stamp", false)(tx, 2) }))
		})
	}
}
