// Package model holds the configuration document shared by all packages.
package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Config is stored whole, once for the draft and once per publish.
type Config struct {
	Base            Feed        `json:"base"`
	Lines           []Line      `json:"lines"`
	Layers          []Layer     `json:"layers"` // bottom to top
	Devices         []Device    `json:"devices"`
	DefaultLine     string      `json:"defaultLine"`     // Line.ID
	KnownCategories []string    `json:"knownCategories"` // base categories the user has seen
	Test            TestOptions `json:"test"`
}

type TestOptions struct {
	URL       string `json:"url"`
	Interval  int    `json:"interval"`
	Tolerance int    `json:"tolerance"`
}

// LineHealth is a complete override, independent of future global changes.
type LineHealth struct {
	TestOptions
	Timeout        int    `json:"timeout"` // milliseconds
	MaxFailedTimes int    `json:"maxFailedTimes"`
	Lazy           bool   `json:"lazy"`
	ExpectedStatus string `json:"expectedStatus"`
}

// Only lazy and tolerance have valid zero values. Reject missing/null fields
// rather than silently enabling continuous checks or removing hysteresis.
func (h *LineHealth) UnmarshalJSON(data []byte) error {
	type plain LineHealth
	var wire struct {
		plain
		Lazy      *bool `json:"lazy"`
		Tolerance *int  `json:"tolerance"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Lazy == nil || wire.Tolerance == nil {
		return fmt.Errorf("线路健康检查缺少按需测速或容差设置")
	}
	*h = LineHealth(wire.plain)
	h.Lazy, h.Tolerance = *wire.Lazy, *wire.Tolerance
	return nil
}

// Feed is a remote rule document. IntervalHours 0 means manual updates only.
type Feed struct {
	URL           string `json:"url"`
	IntervalHours int    `json:"intervalHours"`
	UseProxy      bool   `json:"useProxy"`
}

const (
	ModeAuto     = "auto"
	ModeFallback = "fallback"
	ModeManual   = "manual"
)

type Line struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Color   string      `json:"color"`
	Sources []string    `json:"sources"` // ordered source IDs
	Regions []string    `json:"regions"`
	Include string      `json:"include"`
	Exclude string      `json:"exclude"`
	Mode    string      `json:"mode"`
	Health  *LineHealth `json:"health,omitempty"`
}

// Layer changes the rules below it. When Feed is set, Overlay is ignored and
// the cached overlay document of that feed is used instead.
type Layer struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Feed    *Feed   `json:"feed,omitempty"`
	Overlay Overlay `json:"overlay"`
}

type Device struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Layers []string `json:"layers"` // enabled layer IDs, order comes from Config.Layers
	Format string   `json:"format"`
}

const (
	ToLine    = "line"
	ToDirect  = "direct"
	ToReject  = "reject"
	ToDefault = "default"
)

// Target says where a category goes. Line is a line ID in layers edited on the
// page and a line name in overlay documents.
type Target struct {
	Kind string `json:"kind"`
	Line string `json:"line,omitempty"`
}

// MarshalYAML writes the short form used in overlay documents.
func (t Target) MarshalYAML() (any, error) {
	if t.Kind == ToLine {
		return "line:" + t.Line, nil
	}
	return t.Kind, nil
}

func (t *Target) UnmarshalYAML(unmarshal func(any) error) error {
	var s string
	if err := unmarshal(&s); err != nil {
		return err
	}
	if name, ok := strings.CutPrefix(s, "line:"); ok && strings.TrimSpace(name) != "" {
		*t = Target{Kind: ToLine, Line: strings.TrimSpace(name)}
		return nil
	}
	switch s {
	case ToDirect, ToReject, ToDefault:
		*t = Target{Kind: s}
		return nil
	}
	return fmt.Errorf("去向 %q 无效，应为 direct、reject、default 或 line:线路名", s)
}

const (
	OpAdd     = "add"
	OpSet     = "set"
	OpDisable = "disable"
	OpMove    = "move"
	OpRemove  = "remove"
)

// Overlay is a list of differences to apply on top of the layers below.
type Overlay struct {
	Categories []CategoryOp `json:"categories,omitempty" yaml:"categories,omitempty"`
	Sections   []SectionOp  `json:"sections,omitempty" yaml:"sections,omitempty"`
	Rules      []RuleOp     `json:"rules,omitempty" yaml:"rules,omitempty"`
}

// CategoryOp: add | set | disable.
type CategoryOp struct {
	Op     string  `json:"op" yaml:"op"`
	Name   string  `json:"name" yaml:"name"`
	Target *Target `json:"target,omitempty" yaml:"target,omitempty"`
}

// SectionOp: add | disable | move. Before or After names another section; an
// added section without either goes right before the final rule.
type SectionOp struct {
	Op       string   `json:"op" yaml:"op"`
	ID       string   `json:"id" yaml:"id"`
	Category string   `json:"category,omitempty" yaml:"category,omitempty"`
	URL      string   `json:"url,omitempty" yaml:"url,omitempty"`
	Rules    []string `json:"rules,omitempty" yaml:"rules,omitempty"`
	Before   string   `json:"before,omitempty" yaml:"before,omitempty"`
	After    string   `json:"after,omitempty" yaml:"after,omitempty"`
}

// RuleOp: add | remove. Position is start or end (default) for add.
type RuleOp struct {
	Op       string `json:"op" yaml:"op"`
	Section  string `json:"section" yaml:"section"`
	Position string `json:"position,omitempty" yaml:"position,omitempty"`
	Rule     string `json:"rule" yaml:"rule"`
}
