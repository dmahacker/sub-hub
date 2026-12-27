package stats

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestTrafficStoreInstances(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "one", "ws://router:9090", "sample-private-key", true))
	if in.ID == "" || in.Generation != 1 || !in.HasSecret || !in.Enabled || in.LastCommit != nil {
		t.Fatalf("unexpected instance: %+v", in)
	}
	instances := dbMust[[]Instance](t)(db.Instances(ctx))
	data := dbMust[[]byte](t)(json.Marshal(instances))
	if len(instances) != 1 || bytes.Contains(data, []byte("sample-private-key")) || bytes.Contains(data, []byte(`"secret"`)) {
		t.Fatal("unexpected instance output")
	}
	if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1}); err != nil {
		t.Fatal(err)
	}
	current := dbMust[Instance](t)(db.Instance(ctx, in.ID))
	if current.LastCommit == nil || current.Sequence != 1 {
		t.Fatal("missing commit checkpoint")
	}
	other := dbMust[Instance](t)(db.CreateInstance(ctx, "two", in.Address, "", false))
	if _, err := db.UpdateInstance(ctx, other.ID, "two", true, nil); err == nil {
		t.Fatal("enabled duplicate address")
	}
	updated := dbMust[Instance](t)(db.UpdateInstance(ctx, in.ID, "renamed", false, nil))
	if updated.Enabled || updated.Name != "renamed" || updated.Address != in.Address || dbMust[string](t)(db.Secret(ctx, in.ID)) != "sample-private-key" {
		t.Fatal("update did not preserve settings")
	}
	empty := ""
	updated = dbMust[Instance](t)(db.UpdateInstance(ctx, in.ID, "renamed", false, &empty))
	if updated.HasSecret {
		t.Fatal("secret not cleared")
	}
}
