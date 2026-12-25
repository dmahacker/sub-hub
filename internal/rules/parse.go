// Package rules imports rule documents, stacks layers on top of a base and
// answers which rule a host hits.
package rules

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dlclark/regexp2"
	"go.yaml.in/yaml/v3"

	"subhub/internal/model"
)

// Rule is a single condition. Origin is the layer that added it, empty when it
// comes from the section's own document.
type Rule struct {
	Type      string `json:"type"`
	Value     string `json:"value"`
	NoResolve bool   `json:"noResolve,omitempty"`
	Origin    string `json:"origin,omitempty"`
}

func (r Rule) String() string {
	s := r.Type + "," + r.Value
	if r.NoResolve {
		s += ",no-resolve"
	}
	return s
}

// List is a parsed .list file. Skipped counts unsupported lines by type.
type List struct {
	Rules   []Rule
	Skipped map[string]int
}

const invalidLine = "无效规则"

// ParseRule reads TYPE,VALUE[,no-resolve].
func ParseRule(s string) (Rule, error) {
	s = strings.TrimSpace(s)
	typ, rest, ok := strings.Cut(s, ",")
	r := Rule{Type: strings.ToUpper(strings.TrimSpace(typ)), Value: strings.TrimSpace(rest)}
	if !ok || r.Value == "" || strings.ContainsAny(s, "\r\n") {
		return r, errors.New("格式应为 类型,内容")
	}
	if r.Type != "DOMAIN-REGEX" {
		parts := strings.Split(r.Value, ",")
		r.Value = strings.TrimSpace(parts[0])
		for _, p := range parts[1:] {
			if strings.EqualFold(strings.TrimSpace(p), "no-resolve") {
				r.NoResolve = true
			} else {
				return r, fmt.Errorf("不支持的参数 %q", strings.TrimSpace(p))
			}
		}
	}
	valid := false
	switch r.Type {
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD":
		r.Value = strings.ToLower(r.Value)
		valid = r.Value != "" && !strings.ContainsAny(r.Value, " \t/")
	case "DOMAIN-REGEX":
		_, err := regexp2.Compile(r.Value, regexp2.IgnoreCase)
		valid = err == nil
	case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR":
		_, err := netip.ParsePrefix(r.Value)
		valid = err == nil
	case "IP-ASN":
		_, err := strconv.ParseUint(r.Value, 10, 32)
		valid = err == nil
	case "DST-PORT", "SRC-PORT":
		valid = validPorts(r.Value)
	case "GEOIP", "GEOSITE", "PROCESS-NAME":
		valid = r.Value != ""
	default:
		return r, fmt.Errorf("不支持的规则类型 %s", r.Type)
	}
	if !valid {
		return r, fmt.Errorf("%s 的内容无效：%s", r.Type, r.Value)
	}
	return r, nil
}

func validPorts(s string) bool {
	for _, part := range strings.Split(s, "/") {
		from, to, isRange := strings.Cut(part, "-")
		a, err := strconv.ParseUint(strings.TrimSpace(from), 10, 16)
		if err != nil {
			return false
		}
		if isRange {
			b, err := strconv.ParseUint(strings.TrimSpace(to), 10, 16)
			if err != nil || b < a {
				return false
			}
		}
	}
	return true
}

func lines(b []byte) []string {
	return strings.Split(strings.TrimPrefix(string(b), "\ufeff"), "\n")
}

// ParseList reads a .list file, one rule per line.
func ParseList(b []byte) List {
	l := List{Skipped: map[string]int{}}
	for _, line := range lines(b) {
		line = strings.TrimSpace(line)
		for _, mark := range []string{" #", "\t#", " //"} {
			line, _, _ = strings.Cut(line, mark)
		}
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "//") {
			continue
		}
		r, err := ParseRule(line)
		if err == nil {
			l.Rules = append(l.Rules, r)
			continue
		}
		key := invalidLine
		if strings.Contains(line, ",") && len(r.Type) < 30 {
			key = r.Type
		}
		l.Skipped[key]++
	}
	return l
}

// INI is the part of an ACL4SSR style document that matters here.
type INI struct {
	Sections []INISection
	Final    string                  // category of the final rule
	Defaults map[string]model.Target // initial target of each category
	Skipped  map[string]int
}

type INISection struct {
	ID, Category, URL string
	Inline            *Rule
}

// URLs lists the referenced rule files once each, in order.
func (i INI) URLs() []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range i.Sections {
		if s.URL != "" && !seen[s.URL] {
			seen[s.URL] = true
			out = append(out, s.URL)
		}
	}
	return out
}

// Policies used directly as a category would collide with built-in names.
var builtinCategory = map[string]string{"DIRECT": "直接连接", "REJECT": "拦截规则"}

func ParseINI(b []byte) (INI, error) {
	ini := INI{Defaults: map[string]model.Target{}, Skipped: map[string]int{}}
	first := map[string]string{} // group -> first option
	count := map[string]int{}
	id := func(key string) string {
		count[key]++
		return fmt.Sprintf("%s#%d", key, count[key])
	}
	for _, line := range lines(b) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch strings.TrimSpace(key) {
		case "ruleset", "surge_ruleset":
			category, src, ok := strings.Cut(value, ",")
			category, src = strings.TrimSpace(category), strings.TrimSpace(src)
			if !ok || category == "" {
				return ini, fmt.Errorf("无法识别这一行：%s", line)
			}
			if name, ok := builtinCategory[category]; ok {
				first[name] = category
				category = name
			}
			if inline, ok := strings.CutPrefix(src, "[]"); ok {
				if t := strings.ToUpper(strings.TrimSpace(inline)); t == "FINAL" || t == "MATCH" {
					if ini.Final != "" {
						return ini, errors.New("配置里有多条兜底规则")
					}
					ini.Final = category
					continue
				}
				r, err := ParseRule(inline)
				if err != nil {
					ini.Skipped[r.Type]++
					continue
				}
				ini.Sections = append(ini.Sections, INISection{ID: id("inline:" + r.String()), Category: category, Inline: &r})
				continue
			}
			if at := strings.LastIndex(src, ","); at > 0 { // optional update interval
				if _, err := strconv.Atoi(strings.TrimSpace(src[at+1:])); err == nil {
					src = src[:at]
				}
			}
			if !validURL(src) {
				return ini, fmt.Errorf("规则文件需要完整的 http(s) 链接：%s", src)
			}
			ini.Sections = append(ini.Sections, INISection{ID: id(src), Category: category, URL: src})
		case "custom_proxy_group":
			parts := strings.Split(value, "`")
			if len(parts) >= 3 && parts[1] == "select" {
				if opt, ok := strings.CutPrefix(parts[2], "[]"); ok {
					first[strings.TrimSpace(parts[0])] = strings.TrimSpace(opt)
				}
			}
		}
	}
	if ini.Final == "" || len(ini.Sections) == 0 && len(first) == 0 {
		return ini, errors.New("这不是可用的规则配置：没有找到兜底规则（FINAL）")
	}
	for _, s := range ini.Sections {
		ini.Defaults[s.Category] = defaultTarget(first, s.Category)
	}
	ini.Defaults[ini.Final] = defaultTarget(first, ini.Final)
	return ini, nil
}

// defaultTarget follows the first option of each group.
func defaultTarget(first map[string]string, name string) model.Target {
	for range len(first) + 1 {
		next, ok := first[name]
		if !ok {
			break
		}
		switch {
		case next == "DIRECT":
			return model.Target{Kind: model.ToDirect}
		case strings.HasPrefix(next, "REJECT"):
			return model.Target{Kind: model.ToReject}
		}
		name = next
	}
	return model.Target{Kind: model.ToDefault}
}

func validURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

type overlayDoc struct {
	Version       int `yaml:"version"`
	model.Overlay `yaml:",inline"`
}

// ParseOverlay reads an overlay document. Targets in it use line names.
func ParseOverlay(b []byte) (model.Overlay, error) {
	var doc overlayDoc
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			err = errors.New("内容为空")
		}
		return model.Overlay{}, fmt.Errorf("覆盖文件格式不正确：%w", err)
	}
	if doc.Version != 1 {
		return model.Overlay{}, errors.New("覆盖文件需要写明 version: 1")
	}
	return doc.Overlay, CheckOverlay(doc.Overlay)
}

// FormatOverlay writes a page layer as an overlay document.
func FormatOverlay(o model.Overlay, all []model.Line) ([]byte, error) {
	names := map[string]string{}
	for _, l := range all {
		names[l.ID] = l.Name
	}
	cats := make([]model.CategoryOp, len(o.Categories))
	copy(cats, o.Categories)
	for i, c := range cats {
		if c.Target != nil && c.Target.Kind == model.ToLine {
			name, ok := names[c.Target.Line]
			if !ok {
				return nil, fmt.Errorf("分类“%s”指向的线路已不存在", c.Name)
			}
			cats[i].Target = &model.Target{Kind: model.ToLine, Line: name}
		}
	}
	o.Categories = cats
	var doc yaml.Node
	if err := doc.Encode(overlayDoc{Version: 1, Overlay: o}); err != nil {
		return nil, err
	}
	for _, list := range doc.Content {
		for _, item := range list.Content { // one line each, except lists of rules
			if !slices.ContainsFunc(item.Content, func(n *yaml.Node) bool { return n.Kind == yaml.SequenceNode }) {
				item.Style = yaml.FlowStyle
			}
		}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	// The encoder escapes emoji, which category names are full of.
	readable := escaped.ReplaceAllFunc(buf.Bytes(), func(b []byte) []byte {
		if n, err := strconv.ParseInt(string(b[2:]), 16, 32); len(b) == 10 && err == nil {
			return []byte(string(rune(n)))
		}
		return b
	})
	var a, b overlayDoc
	if yaml.Unmarshal(buf.Bytes(), &a) == nil && yaml.Unmarshal(readable, &b) == nil && reflect.DeepEqual(a, b) {
		return readable, nil
	}
	return buf.Bytes(), nil
}

// escaped matches any escape, so that the U of an escaped backslash is not
// taken for the start of one.
var escaped = regexp.MustCompile(`\\(U[0-9A-F]{8}|.)`)

// CheckOverlay reports structural mistakes. Whether the objects still exist is
// checked by Resolve.
func CheckOverlay(o model.Overlay) error {
	for _, c := range o.Categories {
		switch {
		case c.Name == "":
			return errors.New("有一项分类改动没有写名称")
		case c.Op == model.OpDisable:
		case c.Op != model.OpAdd && c.Op != model.OpSet:
			return fmt.Errorf("分类“%s”的操作 %q 无效", c.Name, c.Op)
		case c.Target == nil:
			return fmt.Errorf("分类“%s”没有写去向", c.Name)
		case c.Target.Kind != model.ToLine && c.Target.Kind != model.ToDirect && c.Target.Kind != model.ToReject && c.Target.Kind != model.ToDefault:
			return fmt.Errorf("分类“%s”的去向无效", c.Name)
		}
	}
	for _, s := range o.Sections {
		switch {
		case s.ID == "":
			return errors.New("有一项规则段改动没有写 id")
		case s.Before != "" && s.After != "":
			return fmt.Errorf("规则段“%s”不能同时写 before 和 after", s.ID)
		case s.Op == model.OpDisable:
		case s.Op == model.OpMove:
			if s.Before == "" && s.After == "" {
				return fmt.Errorf("移动规则段“%s”需要写 before 或 after", s.ID)
			}
		case s.Op == model.OpAdd:
			if s.Category == "" || s.URL == "" && len(s.Rules) == 0 {
				return fmt.Errorf("新增规则段“%s”需要写分类，以及链接或规则", s.ID)
			}
			if s.URL != "" && !validURL(s.URL) {
				return fmt.Errorf("规则段“%s”的链接无效", s.ID)
			}
		default:
			return fmt.Errorf("规则段“%s”的操作 %q 无效", s.ID, s.Op)
		}
	}
	for _, r := range o.Rules {
		if r.Section == "" || r.Rule == "" {
			return errors.New("有一项规则改动没有写规则段或规则")
		}
		if r.Op != model.OpAdd && r.Op != model.OpRemove {
			return fmt.Errorf("规则“%s”的操作 %q 无效", r.Rule, r.Op)
		}
		if r.Position != "" && r.Position != "start" && r.Position != "end" {
			return fmt.Errorf("规则“%s”的位置应为 start 或 end", r.Rule)
		}
	}
	return nil
}
