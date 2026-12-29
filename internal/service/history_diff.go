package service

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"subhub/internal/model"
)

// Snapshots contain structs, pointers, scalar fields and ordered slices only.
// Walk the typed document (not a resolved subscription) so that omitted fields,
// repeated operations and ID-bearing objects have the same semantics on undo.
func sameValue(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Struct:
		for i := 0; i < a.NumField(); i++ {
			if !sameValue(a.Field(i), b.Field(i)) {
				return false
			}
		}
	case reflect.Slice:
		if a.Len() != b.Len() {
			return false
		}
		for i := 0; i < a.Len(); i++ {
			if !sameValue(a.Index(i), b.Index(i)) {
				return false
			}
		}
	case reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		return sameValue(a.Elem(), b.Elem())
	default:
		return a.Equal(b)
	}
	return true
}

type itemID struct{ kind, owner, text string }
type itemKey struct {
	itemID
	occurrence int
}

func identify(v reflect.Value) itemID {
	switch x := v.Interface().(type) {
	case model.Line:
		return itemID{text: x.ID}
	case model.Device:
		return itemID{text: x.ID}
	case model.Layer:
		return itemID{text: x.ID}
	case model.SectionOp:
		return itemID{kind: x.Op, text: x.ID}
	case model.CategoryOp:
		return itemID{kind: x.Op, text: x.Name}
	case model.RuleOp:
		return itemID{kind: x.Op, owner: x.Section, text: x.Rule}
	case string:
		return itemID{text: x}
	default:
		panic("unhandled configuration list: " + v.Type().String())
	}
}

type sequence struct {
	keys  []itemKey
	index map[itemKey]int
	count map[itemID]int
}

func sequenceOf(v reflect.Value) sequence {
	s := sequence{index: map[itemKey]int{}, count: map[itemID]int{}}
	for i := 0; i < v.Len(); i++ {
		id := identify(v.Index(i))
		s.count[id]++
		key := itemKey{id, s.count[id]}
		s.keys = append(s.keys, key)
		s.index[key] = i
	}
	return s
}

// Pair an in-place rule edit only when the surrounding matched entries agree.
// Never pair a move with a deletion, or operations in different sections.
func alignRules(old, now sequence) {
	for i, j := 0, 0; i < len(old.keys) && j < len(now.keys); {
		a, b := old.keys[i], now.keys[j]
		if a == b {
			i++
			j++
			continue
		}
		if _, ok := now.index[a]; ok {
			i++
			continue
		}
		if _, ok := old.index[b]; ok {
			j++
			continue
		}
		if a.owner == b.owner && a.kind == b.kind && old.count[a.itemID] == 1 && now.count[b.itemID] == 1 &&
			((i == 0 && j == 0) || (i > 0 && j > 0 && old.keys[i-1] == now.keys[j-1])) &&
			((i+1 == len(old.keys) && j+1 == len(now.keys)) || (i+1 < len(old.keys) && j+1 < len(now.keys) && old.keys[i+1] == now.keys[j+1])) {
			delete(now.index, b)
			now.index[a] = j
			now.keys[j] = a
		}
		i++
		j++
	}
}

func (s sequence) shared(other sequence) []itemKey {
	var keys []itemKey
	for _, key := range s.keys {
		if _, ok := other.index[key]; ok {
			keys = append(keys, key)
		}
	}
	return keys
}

type HistoryChange struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

var fieldLabels = map[string]string{
	"Base": "基础库", "Lines": "线路", "Layers": "规则层", "Devices": "设备", "Test": "测速", "DefaultLine": "默认线路",
	"URL": "链接", "Interval": "间隔", "Tolerance": "容差", "IntervalHours": "更新间隔", "UseProxy": "使用代理",
	"Health": "健康检查", "TestOptions": "测速", "Timeout": "超时（毫秒）", "MaxFailedTimes": "触发复测的失败次数", "Lazy": "按需测速", "ExpectedStatus": "预期状态码",
	"Name": "名称", "Color": "颜色", "Sources": "机场", "Regions": "地区", "Include": "包含", "Exclude": "排除", "Mode": "模式",
	"Feed": "订阅", "Overlay": "覆盖", "Format": "格式", "Categories": "分类", "Sections": "规则段", "Rules": "规则",
	"Op": "操作", "Target": "去向", "Kind": "类型", "Line": "线路", "Category": "分类", "Before": "在此之前", "After": "在此之后",
	"Section": "所属规则段", "Position": "位置", "Rule": "内容", "ID": "标识",
}

func safeHistoryText(s string) string {
	if strings.Contains(s, "://") {
		return "（链接已隐藏）"
	}
	return s
}

func historyText(v reflect.Value) string {
	if v.Kind() == reflect.String {
		return safeHistoryText(v.String())
	}
	raw, _ := json.Marshal(v.Interface())
	if strings.Contains(string(raw), "://") {
		var value any
		_ = json.Unmarshal(raw, &value)
		raw, _ = json.Marshal(redactLinks(value))
	}
	return string(raw)
}

func itemPath(path string, i int, key itemKey) string {
	text := safeHistoryText(key.text)
	if key.owner != "" {
		text = safeHistoryText(key.owner) + " / " + text
	}
	return fmt.Sprintf("%s[%d] %s", path, i+1, strings.TrimSpace(safeHistoryText(key.kind)+" "+text))
}

func historyDiff(before, after model.Config) []HistoryChange {
	before.KnownCategories, after.KnownCategories = nil, nil
	var d historyChanges
	d.walk("配置", reflect.ValueOf(before), reflect.ValueOf(after))
	return d
}

type historyChanges []HistoryChange

func (d *historyChanges) walk(path string, a, b reflect.Value) {
	if sameValue(a, b) {
		return
	}
	switch a.Kind() {
	case reflect.Struct:
		for i := 0; i < a.NumField(); i++ {
			name := a.Type().Field(i).Name
			if name == "Before" || name == "After" || name == "Position" {
				if !sameValue(a.Field(i), b.Field(i)) {
					*d = append(*d, HistoryChange{"move", path + " / " + fieldLabels[name], historyText(a.Field(i)), historyText(b.Field(i))})
				}
				continue
			}
			child := path + " / " + fieldLabels[name]
			if a.Field(i).Kind() == reflect.Slice {
				d.list(child, a.Field(i), b.Field(i), name == "Rules")
			} else {
				d.walk(child, a.Field(i), b.Field(i))
			}
		}
	case reflect.Pointer:
		if !a.IsNil() && !b.IsNil() {
			d.walk(path, a.Elem(), b.Elem())
			return
		}
		if a.IsNil() {
			d.whole("add", path, b.Elem())
		} else {
			d.whole("remove", path, a.Elem())
		}
	default:
		old, next := historyText(a), historyText(b)
		if old == next {
			old, next = "", "链接已变化"
		}
		*d = append(*d, HistoryChange{"modify", path, old, next})
	}
}

// Show a whole addition/removal, including nested rules, but never serialize
// a link into the response (URLs can also be embedded in section IDs).
func (d *historyChanges) whole(kind, path string, v reflect.Value) {
	text := historyText(v)
	row := HistoryChange{Kind: kind, Path: path}
	if kind == "add" {
		row.After = text
	} else {
		row.Before = text
	}
	*d = append(*d, row)
}

func redactLinks(v any) any {
	switch x := v.(type) {
	case string:
		return safeHistoryText(x)
	case []any:
		for i, item := range x {
			x[i] = redactLinks(item)
		}
	case map[string]any:
		for k, item := range x {
			x[k] = redactLinks(item)
		}
	}
	return v
}

func (d *historyChanges) list(path string, a, b reflect.Value, rules bool) {
	if sameValue(a, b) {
		return
	}
	old, now := sequenceOf(a), sequenceOf(b)
	if rules {
		alignRules(old, now)
	}
	common := old.shared(now)
	for i, key := range old.keys {
		if _, ok := now.index[key]; !ok {
			d.whole("remove", itemPath(path, i, key), a.Index(i))
		}
	}
	rank := 0
	for j, key := range now.keys {
		item := itemPath(path, j, key)
		i, ok := old.index[key]
		if !ok {
			d.whole("add", item, b.Index(j))
			continue
		}
		if common[rank] != key {
			*d = append(*d, HistoryChange{"move", item, strconv.Itoa(i + 1), strconv.Itoa(j + 1)})
		}
		rank++
		d.walk(item, a.Index(i), b.Index(j))
	}
}

// Only the first active occurrence of a condition can select a route. Use
// the same cached base, layer order and activation rules as generation.
type historyRoute struct {
	section, category string
	target            model.Target
	conditionalPrefix string
}

func (s *Service) historyRoutes(cfg model.Config, device string) (map[string]historyRoute, error) {
	i := slices.IndexFunc(cfg.Devices, func(d model.Device) bool { return d.ID == device })
	if i < 0 {
		return nil, nil
	}
	resolved, err := s.resolve(cfg, cfg.Devices[i].Layers)
	if err != nil {
		return nil, err
	}
	targets := make(map[string]model.Target)
	for _, c := range resolved.Categories {
		target := c.Target
		if target.Kind == model.ToDefault {
			target = model.Target{Kind: model.ToLine, Line: cfg.DefaultLine}
		}
		targets[c.Name] = target
	}
	first := make(map[string]historyRoute)
	var keywords []string
	var conditionalPrefix string
	// Walk in render order. An exact rule can win only if no earlier
	// suffix or keyword already matches. Preserve the ordered prefix of
	// conditions we cannot evaluate (including regex) rather than guessing
	// that an unfamiliar condition will miss. Unchanged prefixes are safe.
	shadowed := func(domain string) bool {
		for name, more := domain, true; more; _, name, more = strings.Cut(name, ".") {
			if _, ok := first["DOMAIN-SUFFIX,"+name]; ok {
				return true
			}
		}
		return slices.ContainsFunc(keywords, func(k string) bool { return strings.Contains(domain, k) })
	}
	for _, section := range resolved.Sections {
		for _, rule := range section.Rules {
			route := historyRoute{section: section.ID, category: section.Category, target: targets[section.Category]}
			condition := rule.String()
			switch rule.Type {
			case "DOMAIN":
				if shadowed(rule.Value) {
					continue
				}
				condition = "DOMAIN," + rule.Value
				route.conditionalPrefix = conditionalPrefix
			case "DOMAIN-SUFFIX":
				condition = "DOMAIN-SUFFIX," + rule.Value
			case "DOMAIN-KEYWORD":
				keywords = append(keywords, rule.Value)
			default:
				conditionalPrefix = stampFor(conditionalPrefix, condition, section.ID, section.Category, route.target)
			}
			if _, seen := first[condition]; !seen {
				first[condition] = route
			}
		}
	}
	return first, nil
}

func sameRouting(a, b model.Config) bool {
	return a.Base.URL == b.Base.URL && a.DefaultLine == b.DefaultLine &&
		sameValue(reflect.ValueOf(a.Layers), reflect.ValueOf(b.Layers)) &&
		sameValue(reflect.ValueOf(a.Lines), reflect.ValueOf(b.Lines)) &&
		sameValue(reflect.ValueOf(a.Devices), reflect.ValueOf(b.Devices))
}

// A structural merge can still shadow a route enabled by a later publication.
// Protect only later winners that the undo would displace on that same device.
func (s *Service) undoSnapshot(parent, target, current model.Config) (model.Config, error) {
	restored, err := undoConfig(parent, target, current)
	if err != nil || sameRouting(target, current) || sameRouting(current, restored) {
		return restored, err
	}
	for _, device := range current.Devices {
		live, err := s.historyRoutes(current, device.ID)
		if err != nil {
			return current, err
		}
		before, err := s.historyRoutes(target, device.ID)
		if err != nil {
			return current, err
		}
		after, err := s.historyRoutes(restored, device.ID)
		if err != nil {
			return current, err
		}
		for condition, route := range live {
			if before[condition] != route && after[condition] != route {
				return current, conflict("设备 " + safeHistoryText(device.Name) + " / 规则去向")
			}
		}
	}
	return restored, nil
}

func undoConfig(parent, target, current model.Config) (model.Config, error) {
	parent.KnownCategories, target.KnownCategories = nil, nil
	known := current.KnownCategories
	current.KnownCategories = nil
	result, err := reverseChange("配置", reflect.ValueOf(parent), reflect.ValueOf(target), reflect.ValueOf(current))
	if err != nil {
		return model.Config{}, err
	}
	cfg := result.Interface().(model.Config)
	cfg.KnownCategories = known
	return cfg, nil
}

func conflict(path string) error {
	return fmt.Errorf("撤销冲突：%s 已被修改、重复或顺序不明确", path)
}

func reverseChange(path string, a, b, c reflect.Value) (reflect.Value, error) {
	if sameValue(a, b) {
		return c, nil
	}
	if sameValue(b, c) {
		return a, nil
	}
	// Kind and line form one destination. Combining fields from two versions
	// could silently manufacture a target that neither publication selected.
	if a.Type() == reflect.TypeFor[model.Target]() {
		return c, conflict(path)
	}
	switch a.Kind() {
	case reflect.Struct:
		result := reflect.New(c.Type()).Elem()
		for i := 0; i < a.NumField(); i++ {
			name := a.Type().Field(i).Name
			child := path + " / " + fieldLabels[name]
			var field reflect.Value
			var err error
			if a.Field(i).Kind() == reflect.Slice {
				field, err = reverseList(child, a.Field(i), b.Field(i), c.Field(i), name == "Rules")
			} else {
				field, err = reverseChange(child, a.Field(i), b.Field(i), c.Field(i))
			}
			if err != nil {
				return c, err
			}
			result.Field(i).Set(field)
		}
		return result, nil
	case reflect.Pointer:
		if !a.IsNil() && !b.IsNil() && !c.IsNil() {
			value, err := reverseChange(path, a.Elem(), b.Elem(), c.Elem())
			if err != nil {
				return c, err
			}
			result := reflect.New(value.Type())
			result.Elem().Set(value)
			return result, nil
		}
	}
	return c, conflict(path)
}

func reverseList(path string, a, b, c reflect.Value, rules bool) (reflect.Value, error) {
	if sameValue(a, b) {
		return c, nil
	}
	if sameValue(b, c) {
		return a, nil
	}
	parent, target, current := sequenceOf(a), sequenceOf(b), sequenceOf(c)
	if rules {
		alignRules(target, parent)
		alignRules(target, current)
	}
	crossed := target.crossings(current)
	keep := map[itemKey]reflect.Value{}
	for i, key := range current.keys {
		keep[key] = c.Index(i)
	}
	for i, key := range target.keys {
		j, existed := parent.index[key]
		if existed && sameValue(a.Index(j), b.Index(i)) {
			continue
		}
		value, present := keep[key]
		if !present || target.count[key.itemID] > 1 || current.count[key.itemID] > 1 {
			return c, conflict(itemPath(path, i, key))
		}
		if (!existed || rules) && crossed[key] {
			return c, conflict(itemPath(path, i, key))
		}
		if rules && existed {
			old := identify(a.Index(j))
			if old != key.itemID && current.count[old] > 0 {
				return c, conflict(itemPath(path, i, key))
			}
		}
		if !existed {
			if !sameValue(value, b.Index(i)) {
				return c, conflict(itemPath(path, i, key))
			}
			delete(keep, key)
			continue
		}
		next, err := reverseChange(itemPath(path, i, key), a.Index(j), b.Index(i), value)
		if err != nil {
			return c, err
		}
		keep[key] = next
	}
	order := slices.DeleteFunc(slices.Clone(current.keys), func(key itemKey) bool { _, ok := keep[key]; return !ok })
	if !restoreMoves(order, parent, target, current, crossed) {
		return c, conflict(path)
	}
	order, ok := restoreRemoved(order, parent, target, current)
	if !ok {
		return c, conflict(path)
	}
	for i, key := range parent.keys {
		if _, exists := target.index[key]; !exists {
			keep[key] = a.Index(i)
		}
	}
	result := reflect.MakeSlice(c.Type(), len(order), len(order))
	for i, key := range order {
		result.Index(i).Set(keep[key])
	}
	return result, nil
}

// A later move is relevant only when it crosses a touched item. Track both
// endpoints of each inversion in linear time, even for large local rule lists.
func (s sequence) crossings(other sequence) map[itemKey]bool {
	changed := map[itemKey]bool{}
	high, low := -1, len(other.keys)
	for i, key := range s.keys {
		if at, ok := other.index[key]; ok {
			if at < high {
				changed[key] = true
			}
			high = max(high, at)
		}
		rev := s.keys[len(s.keys)-i-1]
		if at, ok := other.index[rev]; ok {
			if at > low {
				changed[rev] = true
			}
			low = min(low, at)
		}
	}
	return changed
}

// Restore only permutations whose span contains no ambiguous later insertions.
func restoreMoves(order []itemKey, parent, target, current sequence, crossed map[itemKey]bool) bool {
	before, after := parent.shared(target), target.shared(parent)
	if slices.Equal(before, after) {
		return true
	}
	positions := map[itemKey]int{}
	for i, key := range order {
		positions[key] = i
	}
	ranks := map[itemKey]int{}
	for i, key := range after {
		ranks[key] = i
	}
	// Partition the permutation into minimal independent spans. Even a key
	// that kept its rank inside a span is crossed by the moving endpoints.
	for start := 0; start < len(after); {
		end := start
		for i := start; i <= end; i++ {
			end = max(end, ranks[before[i]])
		}
		if end > start {
			pos, ok := positions[after[start]]
			if !ok || pos+end-start >= len(order) || !slices.Equal(order[pos:pos+end-start+1], after[start:end+1]) {
				return false
			}
			for _, key := range after[start : end+1] {
				// alignRules may reuse a key for a replacement, but the raw
				// occurrence count still reflects the actual rule identity.
				if crossed[key] || target.count[key.itemID] != 1 || current.count[key.itemID] != 1 {
					return false
				}
			}
			copy(order[pos:], before[start:end+1])
		}
		start = end + 1
	}
	return true
}

// A removed run can only be reinserted into the same unambiguous gap, bounded
// on both sides by a surviving neighbor or the start/end of the sequence.
func restoreRemoved(order []itemKey, parent, target, current sequence) ([]itemKey, bool) {
	positions := map[itemKey]int{}
	for i, key := range order {
		positions[key] = i
	}
	gaps := map[int][]itemKey{}
	for i := 0; i < len(parent.keys); {
		if _, exists := target.index[parent.keys[i]]; exists {
			i++
			continue
		}
		start := i
		for i < len(parent.keys) {
			key := parent.keys[i]
			if _, exists := target.index[key]; exists {
				break
			}
			if current.count[key.itemID] != 0 || parent.count[key.itemID] > 1 {
				return nil, false
			}
			i++
		}
		at := 0
		if start > 0 {
			prev := parent.keys[start-1]
			pos, ok := positions[prev]
			if !ok || current.count[prev.itemID] > 1 {
				return nil, false
			}
			at = pos + 1
		}
		if i < len(parent.keys) {
			next := parent.keys[i]
			if at >= len(order) || order[at] != next || current.count[next.itemID] > 1 {
				return nil, false
			}
		} else if at != len(order) {
			return nil, false
		}
		gaps[at] = parent.keys[start:i]
	}
	if len(gaps) == 0 {
		return order, true
	}
	var out []itemKey
	for i, key := range order {
		out = append(out, gaps[i]...)
		out = append(out, key)
	}
	return append(out, gaps[len(order)]...), true
}
