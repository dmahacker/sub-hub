package assistant

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
	_ "time/tzdata" // scheduling also works in minimal container images
)

func (s *Scope) normalize() error {
	if s.Days == 0 {
		s.Days = 7
	}
	if s.Days < 1 || s.Days > 35 {
		return errInvalid
	}
	for _, ids := range [][]string{s.Instances, s.Devices} {
		for _, id := range ids {
			if strings.TrimSpace(id) == "" {
				return errInvalid
			}
		}
	}
	return nil
}

func settings(tx *sql.Tx) (Settings, error) {
	s := Settings{Time: "03:00", Timezone: "UTC", Scope: Scope{Days: 7}}
	err := readJSON(tx.QueryRow(`SELECT settings FROM ai_control`), &s)
	return s, err
}

// Settings includes the server-only key. Use State for administrator responses.
func (m *Manager) Settings() (Settings, error) {
	var s Settings
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		var err error
		s, err = settings(tx)
		return err
	})
	return s, err
}

func (m *Manager) SaveSettings(s Settings) error {
	if err := s.Scope.normalize(); err != nil {
		return err
	}
	if s.Time == "" {
		s.Time = "03:00"
	}
	if s.Timezone == "" {
		s.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		return errInvalid
	}
	if _, err := time.Parse("15:04", s.Time); err != nil || len(s.Time) != 5 {
		return errInvalid
	}
	s.BaseURL = strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	s.Model = strings.TrimSpace(s.Model)
	if s.Enabled && (s.Model == "" || s.BaseURL == "") {
		return errInvalid
	}
	if s.BaseURL != "" {
		u, err := url.Parse(s.BaseURL)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.RawQuery != "" || u.Fragment != "" {
			return errInvalid
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var cancel bool
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		old, err := settings(tx)
		if err != nil {
			return err
		}
		if s.APIKey == "" {
			if old.APIKey != "" && s.BaseURL != old.BaseURL {
				return errors.New("更换模型地址时请重新输入密钥")
			}
			s.APIKey = old.APIKey
		}
		s.HasKey = s.APIKey != ""
		if old.MCPEnabled && !s.MCPEnabled {
			if _, err := tx.Exec(`UPDATE ai_tokens SET generation=generation+1`); err != nil {
				return err
			}
			if err := expire(tx, `body->>'tokenId' IS NOT NULL`); err != nil {
				return err
			}
		}
		if old.Enabled && (!s.Enabled || !old.Scope.equal(s.Scope) || old.BaseURL != s.BaseURL || old.Model != s.Model || old.APIKey != s.APIKey) {
			if err := expire(tx, `body->>'tokenId' IS NULL`); err != nil {
				return err
			}
			if m.active != "" {
				cancel = true
				if err := m.abort(tx, m.active); err != nil {
					return err
				}
			}
		}
		raw, err := json.Marshal(s)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE ai_control SET settings=?`, string(raw))
		return err
	})
	if err == nil && cancel {
		m.cancel()
	}
	return err
}

func expire(tx *sql.Tx, condition string, args ...any) error {
	_, err := tx.Exec(`UPDATE ai_records SET body=json_set(body,'$.status','expired') WHERE kind='proposal' AND body->>'status'='pending' AND `+condition, args...)
	return err
}

func (m *Manager) CreateToken(t Token) (string, error) {
	if strings.TrimSpace(t.Name) == "" || len(t.Name) > 256 {
		return "", errInvalid
	}
	if err := t.Scope.normalize(); err != nil {
		return "", err
	}
	t.ID = newID()
	secret := newID() + newID()
	digest := sha256.Sum256([]byte(secret))
	raw, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	err = m.st.AssistantTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ai_tokens(id,digest,body) VALUES(?,?,?)`, t.ID, digest[:], string(raw))
		return err
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

func (m *Manager) Revoke(id string) error {
	return m.st.AssistantTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM ai_tokens WHERE id=?`, id); err != nil {
			return err
		}
		return expire(tx, `body->>'tokenId'=?`, id)
	})
}

// Access is bound to one built-in execution or one authenticated MCP request.
// Never decode an Access from tool arguments.
type Access struct {
	Scope                  Scope
	Write                  bool
	RunID, TokenID, Source string
	generation             int64
	request                string
	principal              string
	ctx                    context.Context
}

func (m *Manager) Authenticate(secret string) (Access, error) {
	digest := sha256.Sum256([]byte(secret))
	var a Access
	err := m.st.AssistantTx(func(tx *sql.Tx) error {
		var raw []byte
		var t Token
		err := tx.QueryRow(`SELECT body,generation FROM ai_tokens WHERE digest=? AND (SELECT settings->>'mcpEnabled' FROM ai_control)=1`, digest[:]).Scan(&raw, &a.generation)
		if errors.Is(err, sql.ErrNoRows) {
			return errDenied
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			return err
		}
		a.request = newID()
		a.RunID = a.request
		a.TokenID = t.ID
		a.principal = t.ID
		a.Source = "mcp:" + t.ID
		a.Write = t.Write
		a.Scope = t.Scope
		return nil
	})
	return a, err
}

func tokenGrant(tx *sql.Tx, id string, generation int64) (Token, error) {
	var t Token
	err := readJSON(tx.QueryRow(`SELECT body FROM ai_tokens WHERE id=? AND (?<0 OR generation=?) AND (SELECT settings->>'mcpEnabled' FROM ai_control)=1`, id, generation, generation), &t)
	if err != nil {
		return Token{}, errDenied
	}
	return t, nil
}

func (m *Manager) check(tx *sql.Tx, a Access) (Run, error) {
	if a.request == "" || a.RunID != a.request || a.TokenID != a.principal {
		return Run{}, errDenied
	}
	if a.TokenID != "" {
		t, err := tokenGrant(tx, a.TokenID, a.generation)
		if err != nil || a.ctx != nil || a.Source != "mcp:"+t.ID || a.Write != t.Write || !a.Scope.equal(t.Scope) {
			return Run{}, errDenied
		}
		return Run{}, nil
	}
	if a.ctx == nil || a.ctx.Err() != nil || !a.Write {
		return Run{}, errDenied
	}
	r, err := m.run(tx, a.RunID)
	if err != nil || r.Status != "running" || r.Source != a.Source || !r.Scope.equal(a.Scope) {
		return Run{}, errDenied
	}
	return r, nil
}

func (m *Manager) Check(a Access) error {
	return m.st.AssistantTx(func(tx *sql.Tx) error { _, err := m.check(tx, a); return err })
}
