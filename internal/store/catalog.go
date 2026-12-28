package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"subhub/internal/model"
	"subhub/internal/routing"
)

// One small sidecar per retained configuration. Never put labels in generated
// subscriptions, nor copy free-form analysis or traffic samples into history.
type RuleOrigin struct {
	Name       string     `json:"name,omitempty"`
	Line       string     `json:"line"`
	Previous   string     `json:"previous,omitempty"`
	Source     string     `json:"source,omitempty"`
	ProposalID string     `json:"proposalId,omitempty"`
	Version    int64      `json:"version,omitempty"`
	At         *time.Time `json:"at,omitempty"`
}

type PublishedRule struct {
	RuleOrigin
	Section string `json:"section"`
	Domain  string `json:"domain"`
	Match   string `json:"match,omitempty"`
	Pattern string `json:"pattern,omitempty"`
	Rule    string `json:"rule"`
}

type origins map[string]RuleOrigin

func readOrigins(row *sql.Row) (origins, error) {
	var data string
	if err := row.Scan(&data); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var out origins
	err := json.Unmarshal([]byte(data), &out)
	return out, err
}

func writeOrigins(tx *sql.Tx, v int64, o origins) error {
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO ai_rule_origins(version,origins) VALUES(?,?)`, v, string(raw))
	return err
}

// Section IDs are stable for the entire match scope (including the parent
// domain), not the destination. Always derive membership from the config.
func catalog(cfg model.Config, saved origins) []PublishedRule {
	out := []PublishedRule{}
	for _, l := range cfg.Layers {
		if l.ID != routing.LayerID {
			continue
		}
		targets := map[string]string{}
		for _, cat := range l.Overlay.Categories {
			if t := cat.Target; t != nil {
				targets[cat.Name] = t.Kind
				if t.Kind == model.ToLine {
					targets[cat.Name] = t.Line
				}
			}
		}
		for _, s := range l.Overlay.Sections {
			if len(s.Rules) != 1 {
				continue
			}
			line := targets[s.Category]
			o := saved[s.ID]
			if o.Line != line {
				o = RuleOrigin{Line: line}
			}
			p := routing.DescribeRule(s.Rules[0])
			out = append(out, PublishedRule{RuleOrigin: o, Section: s.ID, Domain: p.Domain, Match: p.Match, Pattern: p.Pattern, Rule: s.Rules[0]})
		}
	}
	return out
}

func (s *Store) PublishedRules(cfg model.Config, v int64) ([]PublishedRule, error) {
	saved, err := readOrigins(s.db.QueryRow(`SELECT origins FROM ai_rule_origins WHERE version=?`, v))
	if err != nil {
		return nil, err
	}
	return catalog(cfg, saved), nil
}

func snapshotOrigins(tx *sql.Tx, v, base int64, at time.Time, m PublishMeta, cfg model.Config) error {
	get := func(n int64) (origins, error) {
		return readOrigins(tx.QueryRow(`SELECT origins FROM ai_rule_origins WHERE version=?`, n))
	}
	if m.Rollback != 0 {
		base = m.Rollback
	}
	prior, err := get(base)
	if err != nil {
		return err
	}
	var restored origins
	if m.Undo != 0 {
		restored, err = readOrigins(tx.QueryRow(`SELECT origins FROM ai_rule_origins WHERE version=(SELECT parent FROM version_meta WHERE version=?)`, m.Undo))
		if err != nil {
			return err
		}
	}
	next := origins{}
	for _, r := range catalog(cfg, prior) {
		o := r.RuleOrigin
		if prev, ok := prior[r.Section]; !ok || prev.Line != r.Line {
			if old, ok := restored[r.Section]; ok && old.Line == r.Line {
				o = old
			} else if m.ProposalID != "" && (base == 0 || prior != nil) {
				o.Version, o.At, o.ProposalID = v, &at, m.ProposalID
				if strings.HasPrefix(m.Source, "mcp:") {
					o.Source = "MCP"
				} else if strings.HasPrefix(m.Source, "builtin:") {
					o.Source = "内置 AI"
				}
				o.Previous = prev.Line
			}
		}
		next[r.Section] = o
	}
	return writeOrigins(tx, v, next)
}

// Called from the approval guard, in the same transaction as the new version.
// Only decorate new/retargeted entries of the accepted subset.
func LabelRules(tx *sql.Tx, v int64, cfg model.Config, changes []routing.Change, routes []routing.Route) error {
	saved, err := readOrigins(tx.QueryRow(`SELECT origins FROM ai_rule_origins WHERE version=?`, v))
	if err != nil {
		return err
	}
	for _, r := range catalog(cfg, saved) {
		if r.Version != v {
			continue
		}
		for _, c := range changes {
			if c.Action != "set" || !strings.EqualFold(c.Domain, r.Domain) || c.Match != r.Match || c.Pattern != r.Pattern || c.Line != r.Line {
				continue
			}
			o := r.RuleOrigin
			o.Name = c.Name
			// Only show a single simulated previous path if the reviewed examples agree.
			if o.Previous == "" {
				for _, route := range routes {
					if c.Match == "" && !strings.EqualFold(route.Domain, c.Domain) {
						continue
					}
					if route.Uncertain || route.Shadowed || route.After != r.Line || o.Previous != "" && o.Previous != route.Before {
						o.Previous = ""
						break
					}
					o.Previous = route.Before
				}
			}
			saved[r.Section] = o
		}
	}
	return writeOrigins(tx, v, saved)
}

// Replay only missing snapshots, oldest first. The first retained version may
// lack its parent; don't guess which of its rules came from that publication.
func backfillOrigins(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT version,parent,at,source,proposal_id,undo,rollback,config FROM versions JOIN version_meta USING(version) LEFT JOIN ai_rule_origins USING(version) WHERE origins IS NULL ORDER BY version`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v, base, at int64
		var m PublishMeta
		var raw string
		if err := rows.Scan(&v, &base, &at, &m.Source, &m.ProposalID, &m.Undo, &m.Rollback, &raw); err != nil {
			return err
		}
		var cfg model.Config
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return err
		}
		if err := snapshotOrigins(tx, v, base, fromUnix(at), m, cfg); err != nil {
			return err
		}
	}
	return rows.Err()
}
