package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"subhub/internal/identity"
	"subhub/internal/model"
)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func addSource(t *testing.T, s *Store, id, prefix string) {
	t.Helper()
	if err := s.SaveSource(Source{ID: id, Name: "机场 " + id, Prefix: prefix, Enabled: true, Exclude: []string{"官网"}}); err != nil {
		t.Fatal(err)
	}
}

func TestFilesArePrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s := open(t, dir)
	addSource(t, s, "a", "A")
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v %v", info.Mode(), err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) == 0 {
		t.Fatal("no files")
	}
	for _, f := range files {
		if info, _ := f.Info(); info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", f.Name(), info.Mode())
		}
	}
}

func TestSourcesPersist(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	addSource(t, s, "a", "A")
	addSource(t, s, "b", "B")
	if err := s.SaveSource(Source{ID: "c", Name: "x", Prefix: "A"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate prefix: %v", err)
	}
	_ = s.Close()

	s = open(t, dir)
	list := must[[]Source](t)(s.Sources())
	if len(list) != 2 || list[0].ID != "a" || list[1].Exclude[0] != "官网" || !list[0].Enabled {
		t.Fatalf("%+v", list)
	}
}

func TestSnapshotsKeepFiveAndTheCurrentOne(t *testing.T) {
	s := open(t, t.TempDir())
	addSource(t, s, "a", "A")
	now := time.Now()
	first := must[int64](t)(s.AddSnapshot("a", Snapshot{Raw: []byte("one"), Nodes: 1, At: now}, true))
	for range 7 { // awaiting confirmation: must not push out the one in use
		must[int64](t)(s.AddSnapshot("a", Snapshot{Raw: []byte("later"), Nodes: 1, At: now}, false))
	}
	src := must[Source](t)(s.Source("a"))
	if src.Current != first || src.Pending == 0 {
		t.Fatalf("%+v", src)
	}
	if raw := must[[]byte](t)(s.SnapshotRaw(first)); string(raw) != "one" {
		t.Fatalf("current snapshot lost: %q", raw)
	}
	if n := len(must[[]Snapshot](t)(s.Snapshots("a"))); n > 6 {
		t.Fatalf("%d snapshots kept", n)
	}

	if err := s.UseSnapshot("a", src.Pending); err != nil {
		t.Fatal(err)
	}
	after := must[Source](t)(s.Source("a"))
	if after.Current != src.Pending || after.Pending != 0 {
		t.Fatalf("%+v", after)
	}
	addSource(t, s, "b", "B")
	if err := s.UseSnapshot("b", first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("used a snapshot of another source: %v", err)
	}
	if err := s.DeleteSource("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SnapshotRaw(after.Current); !errors.Is(err, ErrNotFound) {
		t.Fatalf("snapshots survive their source: %v", err)
	}
}

// Editing a source must not undo a refresh that finished in the meantime.
func TestSaveSourceKeepsCacheState(t *testing.T) {
	s := open(t, t.TempDir())
	addSource(t, s, "a", "A")
	stale := must[Source](t)(s.Source("a"))
	id := must[int64](t)(s.AddSnapshot("a", Snapshot{Raw: []byte("x"), Nodes: 1, At: time.Now()}, true))
	stale.Name = "renamed"
	if err := s.SaveSource(stale); err != nil {
		t.Fatal(err)
	}
	if got := must[Source](t)(s.Source("a")); got.Current != id || got.Name != "renamed" || got.LastSuccess.IsZero() {
		t.Fatalf("%+v", got)
	}
}

func TestDraftConflict(t *testing.T) {
	s := open(t, t.TempDir())
	_, rev, err := s.Draft()
	if err != nil {
		t.Fatal(err)
	}
	next := must[int64](t)(s.SaveDraft(model.Config{DefaultLine: "one"}, rev))
	if _, err := s.SaveDraft(model.Config{DefaultLine: "two"}, rev); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale save: %v", err)
	}
	cfg, got, _ := s.Draft()
	if cfg.DefaultLine != "one" || got != next {
		t.Fatalf("%+v %d", cfg, got)
	}
}

func TestPublishedVersions(t *testing.T) {
	s := open(t, t.TempDir())
	if _, v, err := s.Published(); err != nil || v != 0 {
		t.Fatalf("fresh store: %d %v", v, err)
	}
	var first, last int64
	for i := range 23 {
		last = must[int64](t)(s.Publish(model.Config{DefaultLine: string(rune('a' + i))}, time.Now()))
		if i == 0 {
			first = last
		}
	}
	history := must[[]Version](t)(s.History())
	if len(history) != 20 || history[0].Version != last {
		t.Fatalf("%d versions, newest %d", len(history), history[0].Version)
	}
	if _, err := s.ConfigVersion(first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old version kept: %v", err)
	}
	if cfg, v, _ := s.Published(); v != last || cfg.DefaultLine != "w" {
		t.Fatalf("%d %+v", v, cfg)
	}
}

func TestFeedSnapshots(t *testing.T) {
	s := open(t, t.TempDir())
	const url = "https://x.example.com/base.ini"
	for i := range 7 {
		if err := s.SaveFeed(url, map[string][]byte{url: {byte('a' + i)}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FeedFailed(url, "服务器返回 500", time.Now()); err != nil {
		t.Fatal(err)
	}
	f := must[Feed](t)(s.Feed(url))
	if string(f.Files[url]) != "g" || f.LastError != "服务器返回 500" {
		t.Fatalf("%+v", f)
	}
	if n := len(must[[]FeedVersion](t)(s.FeedHistory(url))); n != 5 {
		t.Fatalf("%d versions kept", n)
	}
	if _, err := s.Feed("https://x.example.com/none"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestOutputsAndTokens(t *testing.T) {
	s := open(t, t.TempDir())
	now := time.Now()
	token := must[string](t)(s.DeviceToken("d1"))
	if len(token) < 22 { // 128 bits in base64
		t.Fatalf("short token %q", token)
	}
	if again := must[string](t)(s.DeviceToken("d1")); again != token {
		t.Fatal("token is not stable")
	}
	if out, err := s.OutputByToken(token); err != nil || out.Content != nil {
		t.Fatalf("%+v %v", out, err)
	}
	if err := s.SaveOutput(Output{Device: "d1", Content: []byte("good"), ETag: "e", ConfigVersion: 3, At: now}, identity.Output{Device: "d1", ID: "id", ContentKey: "key"}); err != nil {
		t.Fatal(err)
	}
	if err := s.OutputFailed("d1", "线路没有节点", now); err != nil {
		t.Fatal(err)
	}
	out := must[Output](t)(s.OutputByToken(token))
	if string(out.Content) != "good" || out.Error != "线路没有节点" || out.ConfigVersion != 3 {
		t.Fatalf("a failure must keep the content: %+v", out)
	}
	fresh := must[string](t)(s.ResetDeviceToken("d1"))
	if _, err := s.OutputByToken(token); fresh == token || !errors.Is(err, ErrNotFound) {
		t.Fatalf("old token still works: %v", err)
	}
	if err := s.PruneDevices([]string{"d2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OutputByToken(fresh); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed device still served: %v", err)
	}
}

func TestOutputIdentity(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	// A legacy database has cached content and no identity table.
	token := must[string](t)(s.DeviceToken("d"))
	if _, err := s.db.Exec(`UPDATE devices SET content = 'legacy'; DROP TABLE output_identities`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s = open(t, dir)
	if got := must[Output](t)(s.OutputByToken(token)); string(got.Content) != "legacy" {
		t.Fatal("lost cached legacy output")
	}
	if _, err := s.IdentityByContent("d", "legacy"); !errors.Is(err, ErrNotFound) {
		t.Fatal("invented an identity for legacy content")
	}
	now := time.Now().Truncate(time.Second)
	day := 24 * time.Hour
	save := func(device, id string, at time.Time) {
		t.Helper()
		err := s.SaveOutput(Output{Device: device, Content: []byte(id), At: at}, identity.Output{Device: device, ID: id, ContentKey: id})
		if err != nil {
			t.Fatal(err)
		}
	}
	save("other", "current", now.Add(-100*day))
	save("d", "expired", now.Add(-90*day))
	save("d", "old", now.Add(-40*day))
	if _, err := s.Identity("expired"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired marker matched before physical cleanup: %v", err)
	}
	if _, err := s.IdentityByContent("d", "expired"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired marker reused: %v", err)
	}
	save("d", "new", now.Add(-34*day))
	save("d", "new", now)
	if got := must[identity.Output](t)(s.Identity("old")); got.LatestID != "new" || !got.LatestGeneratedAt.Equal(now) {
		t.Fatal("retention must start at replacement, not generation")
	}
	if got := must[identity.Output](t)(s.Identity("current")); got.ID != got.LatestID {
		t.Fatal("expired an old current output")
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM output_identities WHERE id = 'expired'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("retained %d expired snapshots: %v", n, err)
	}
	if err := s.SaveOutput(Output{Device: "d", Content: []byte("bad"), At: now}, identity.Output{ID: "current", Device: "d", ContentKey: "bad"}); err == nil {
		t.Fatal("reused a marker belonging to another device")
	}
	if got := must[identity.Output](t)(s.Identity("current")); got.Device != "other" || got.LatestID != got.ID {
		t.Fatal("marker collision changed the other device")
	}
	// Force a failure inside the transaction, after updating the cached bytes.
	if _, err := s.db.Exec(`CREATE TRIGGER fail_snapshot BEFORE INSERT ON output_identities BEGIN SELECT RAISE(ABORT, 'failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOutput(Output{Device: "d", Content: []byte("bad"), At: now}, identity.Output{ID: "bad", Device: "d", ContentKey: "bad"}); err == nil {
		t.Fatal("expected snapshot failure")
	}
	if got := must[Output](t)(s.OutputByToken(token)); string(got.Content) != "new" {
		t.Fatal("failed transaction changed cached bytes")
	}
	if got := must[identity.Output](t)(s.Identity("new")); got.LatestID != "new" {
		t.Fatal("failed transaction changed current marker")
	}
	if err := s.PruneDevices([]string{"other"}); err != nil {
		t.Fatal(err)
	}
	if got := must[identity.Output](t)(s.Identity("new")); got.LatestID != "" {
		t.Fatal("pruned device still has a current output")
	}
	// Expired rows must also be removed if the service was stopped for weeks.
	if _, err := s.db.Exec(`UPDATE output_identities SET replaced_at = ? WHERE device = 'd'`, now.Add(-36*day).Unix()); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s = open(t, dir)
	if err := s.db.QueryRow(`SELECT count(*) FROM output_identities`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("expected just the current snapshot after reopening: %d, %v", n, err)
	}
}

func TestSaveOutputsRollback(t *testing.T) {
	s := open(t, t.TempDir())
	now := time.Now().Truncate(time.Second)
	if err := s.SaveOutput(Output{Device: "d1", Content: []byte("old"), At: now}, identity.Output{Device: "d1", ID: "old", ContentKey: "old"}); err != nil {
		t.Fatal(err)
	}
	// The second device cannot reuse the first device's marker.
	at := now.Add(time.Minute)
	err := s.SaveOutputs(must[string](t)(s.InputsFingerprint()),
		OutputUpdate{Output: Output{Device: "d1", Content: []byte("new"), ConfigVersion: 2, At: at}, Identity: identity.Output{Device: "d1", ID: "new", ContentKey: "new"}},
		OutputUpdate{Output: Output{Device: "d2", Content: []byte("bad"), ConfigVersion: 2, At: at}, Identity: identity.Output{Device: "d2", ID: "new", ContentKey: "bad"}},
	)
	if err == nil {
		t.Fatal("accepted a marker collision")
	}
	if out := must[Output](t)(s.Output("d1")); string(out.Content) != "old" || !out.At.Equal(now) {
		t.Fatal("first output changed")
	}
	if _, err := s.Output("d2"); !errors.Is(err, ErrNotFound) {
		t.Fatal("second device link persisted", err)
	}
	if old := must[identity.Output](t)(s.Identity("old")); old.LatestID != old.ID {
		t.Fatal("current marker changed")
	}
	if _, err := s.Identity("new"); !errors.Is(err, ErrNotFound) {
		t.Fatal("new marker persisted", err)
	}
	if version := must[int64](t)(s.GenerationVersion("new", at)); version != 0 {
		t.Fatal("new generation persisted", version)
	}
}

func TestOutputGenerationHistory(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	at := time.Now().Truncate(time.Second)
	meta := identity.Output{ID: "shared", ContentKey: "content", Device: "d"}
	out := Output{Device: "d", At: at, ConfigVersion: 1, Content: []byte("original")}
	if err := s.SaveOutput(out, meta); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE output_generations`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s = open(t, dir)
	if got := must[int64](t)(s.GenerationVersion(meta.ID, at)); got != 0 {
		t.Fatal("inferred pre-migration evidence", got)
	}
	out.ConfigVersion = 2
	if err := s.SaveOutput(out, meta); err != nil {
		t.Fatal(err)
	}
	if got := must[int64](t)(s.GenerationVersion(meta.ID, at)); got != 0 {
		t.Fatal("old generation became unambiguous after marker reuse", got)
	}
	out.At = at.Add(time.Minute)
	if err := s.SaveOutput(out, meta); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s = open(t, dir)
	if got := must[int64](t)(s.GenerationVersion(meta.ID, out.At)); got != 2 {
		t.Fatal("lost generation on restart", got)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER fail_generation BEFORE INSERT ON output_generations BEGIN SELECT RAISE(ABORT,'failed'); END`); err != nil {
		t.Fatal(err)
	}
	out.Content, out.At = []byte("changed"), at.Add(2*time.Minute)
	if err := s.SaveOutput(out, meta); err == nil || string(must[Output](t)(s.Output("d")).Content) != "original" {
		t.Fatal("generation history and output were not atomic")
	}
}

func TestBackupCanBeOpened(t *testing.T) {
	s := open(t, t.TempDir())
	addSource(t, s, "a", "A")
	dir := t.TempDir()
	if err := s.Backup(filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(filepath.Join(dir, FileName)); info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %v", info.Mode())
	}
	if list := must[[]Source](t)(open(t, dir).Sources()); len(list) != 1 {
		t.Fatalf("%+v", list)
	}
}

// The default data directory is relative, and paths may hold any character.
func TestOpenAcceptsAnyPath(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"data", "./x/y", "with space", "100%?#", "数据"} {
		addSource(t, open(t, dir), "a", "A")
		if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
}
