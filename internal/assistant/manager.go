// Package assistant persists administrator-controlled AI workflows. It does not
// execute model calls or publish configuration itself.
package assistant

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"subhub/internal/aitrace"
	"subhub/internal/store"
)

type Scope struct {
	Instances  []string `json:"instances"`
	Devices    []string `json:"devices"`
	Days       int      `json:"days"`
	AllTraffic bool     `json:"allTraffic"`
}

type Settings struct {
	Enabled    bool   `json:"enabled"`
	MCPEnabled bool   `json:"mcpEnabled"`
	BaseURL    string `json:"baseUrl"`
	APIKey     string `json:"apiKey,omitempty"`
	HasKey     bool   `json:"hasKey"`
	Model      string `json:"model"`
	Scope      Scope  `json:"scope"`
	Schedule   bool   `json:"schedule"`
	Time       string `json:"time"`
	Timezone   string `json:"timezone"`
}

type Token struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Scope Scope  `json:"scope"`
	Write bool   `json:"write"`
}

type Policy struct {
	Version int64             `json:"version"`
	Global  string            `json:"global"`
	Lines   map[string]string `json:"lines"`
}

type Run struct {
	ID           string         `json:"id"`
	Kind         string         `json:"kind"`
	Prompt       string         `json:"prompt"`
	Answer       string         `json:"answer"`
	Status       string         `json:"status"`
	Error        string         `json:"error"`
	At           time.Time      `json:"at"`
	Steps        []aitrace.Step `json:"steps,omitempty"`
	DurationMs   int64          `json:"durationMs,omitempty"`
	EvidenceFrom time.Time      `json:"evidenceFrom"`
	Source       string         `json:"source"`
	Previous     string         `json:"previous,omitempty"`
	Proposal     string         `json:"proposal,omitempty"`
	Scope        Scope          `json:"scope"`
}

type Proposal struct {
	ID            string          `json:"id"`
	Title         string          `json:"title"`
	Reason        string          `json:"reason"`
	Risk          string          `json:"risk"`
	Source        string          `json:"source"`
	Status        string          `json:"status"`
	At            time.Time       `json:"at"`
	EvidenceFrom  time.Time       `json:"evidenceFrom"`
	Base          int64           `json:"base"`
	Manual        bool            `json:"manual"`
	Changes       json.RawMessage `json:"changes"`
	Version       int64           `json:"version,omitempty"`
	Feedback      string          `json:"feedback,omitempty"`
	PolicyVersion int64           `json:"policyVersion"`
	Scope         Scope           `json:"scope"`
	RunID         string          `json:"runId,omitempty"`
	TokenID       string          `json:"tokenId,omitempty"`
	ParentID      string          `json:"parentId,omitempty"`
	Fingerprint   string          `json:"fingerprint"`
}

type State struct {
	Settings    Settings   `json:"settings"`
	Tokens      []Token    `json:"tokens"`
	Policy      Policy     `json:"policy"`
	Suggestions []Policy   `json:"suggestions"`
	Runs        []Run      `json:"runs"`
	Proposals   []Proposal `json:"proposals"`
}

type Executor func(context.Context, Settings, Access, Run) (string, error)

type Manager struct {
	st  *store.Store
	now func() time.Time
	// Coordinate worker lifecycle with disabling, clearing and shutdown. Tool
	// and publish transactions never take mu, avoiding inverse lock ordering.
	mu        sync.Mutex
	wg        sync.WaitGroup
	execute   Executor
	active    string
	abandoned string // finished worker awaiting durable cleanup; blocks the next start
	cancel    context.CancelFunc
	stopped   bool
}

const retention = 35 * 24 * time.Hour

var (
	errDenied  = errors.New("AI 授权不足或已失效")
	errStale   = errors.New("AI 记录已变更或过期，请刷新后重试")
	errInvalid = errors.New("AI 参数不正确")
)

// New recovers abandoned executions before serving requests. Use one manager
// per database; only the scheduler and explicitly started runs spawn workers.
func New(st *store.Store, now func() time.Time) (*Manager, error) {
	if now == nil {
		now = time.Now
	}
	m := &Manager{st: st, now: now}
	if err := st.InitAssistant(); err != nil {
		return nil, err
	}
	err := st.AssistantTx(func(tx *sql.Tx) error {
		if err := recoverRuns(tx); err != nil {
			return err
		}
		return m.prune(tx)
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// Only when no worker is running: on startup or after exhausting finish retries.
func recoverRuns(tx *sql.Tx) error {
	if _, err := tx.Exec(`DELETE FROM ai_records WHERE staged<>''`); err != nil {
		return err
	}
	runs, err := list[Run](tx, `SELECT body FROM ai_records WHERE kind='run' AND body->>'status'='running'`)
	if err != nil {
		return err
	}
	for _, r := range runs {
		r.Status, r.Error = "failed", "运行中断"
		// Downtime is not execution time. Never estimate the missing duration.
		r.interrupt("interrupted", time.Time{})
		if err := updateRecord(tx, r.ID, r); err != nil {
			return err
		}
	}
	return nil
}

// Caller holds mu. Keep the abandoned id until cleanup commits, so cancellation
// and the next scheduler tick, state read or start can retry without a restart.
func (m *Manager) reconcile() error {
	if m.abandoned == "" {
		return nil
	}
	if err := m.st.AssistantTx(recoverRuns); err != nil {
		return err
	}
	m.abandoned = ""
	return nil
}

func (m *Manager) prune(tx *sql.Tx) error {
	_, err := tx.Exec(`DELETE FROM ai_records WHERE at<=?`, m.now().Add(-retention).UnixMilli())
	return err
}

func newID() string { return rand.Text() }

func hash(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func readJSON(row *sql.Row, dst any) error {
	var data []byte
	if err := row.Scan(&data); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		return err
	}
	return json.Unmarshal(data, dst)
}

func list[T any](tx *sql.Tx, query string) ([]T, error) {
	rows, err := tx.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var data []byte
		var v T
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (m *Manager) State() (State, error) {
	var s State
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reconcile(); err != nil {
		return s, err
	}
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		if err := m.prune(tx); err != nil {
			return err
		}
		var err error
		if s.Settings, err = settings(tx); err != nil {
			return err
		}
		s.Settings.APIKey = ""
		if s.Policy, err = policy(tx); err != nil {
			return err
		}
		if s.Tokens, err = list[Token](tx, `SELECT body FROM ai_tokens ORDER BY rowid DESC`); err != nil {
			return err
		}
		if s.Suggestions, err = list[Policy](tx, `SELECT body FROM ai_records WHERE kind='suggestion' AND staged='' ORDER BY rowid DESC`); err != nil {
			return err
		}
		if s.Runs, err = list[Run](tx, `SELECT body FROM ai_records WHERE kind='run' ORDER BY rowid DESC`); err != nil {
			return err
		}
		s.Proposals, err = list[Proposal](tx, `SELECT body FROM ai_records WHERE kind='proposal' AND staged='' ORDER BY rowid DESC`)
		return err
	})
	return s, err
}

func (m *Manager) Clear() error { return m.clear("") }
func (m *Manager) ClearInstance(instance string) error {
	if instance == "" {
		return errInvalid
	}
	return m.clear(instance)
}

func (m *Manager) clear(instance string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var cancel bool
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		// Include staged data, and invalidate in-flight MCP calls that could put
		// evidence back after deletion. Receipts contain no analysis or raw text.
		if _, err := tx.Exec(`DELETE FROM ai_records WHERE ?='' OR ? IN (SELECT value FROM json_each(body,'$.scope.instances'))`, instance, instance); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE ai_tokens SET generation=generation+1 WHERE ?='' OR ? IN (SELECT value FROM json_each(body,'$.scope.instances'))`, instance, instance); err != nil {
			return err
		}
		if m.active != "" {
			return tx.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM ai_records WHERE id=?)`, m.active).Scan(&cancel)
		}
		return nil
	})
	if err == nil && cancel {
		m.cancel()
	}
	return err
}

func (s Scope) equal(v Scope) bool {
	return s.Days == v.Days && s.AllTraffic == v.AllTraffic && slices.Equal(s.Devices, v.Devices) && slices.Equal(s.Instances, v.Instances)
}
