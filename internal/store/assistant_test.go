package store

import (
	"database/sql"
	"errors"
	"testing"
)

func TestAssistantSchemaAndRollback(t *testing.T) {
	s := open(t, t.TempDir())
	if err := s.SetSetting("unrelated", 123); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.InitAssistant(); err != nil {
			t.Fatal(err)
		}
	}
	rollback := errors.New("rollback")
	err := s.AssistantTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO ai_receipts(id,confirmation,version) VALUES ('proposal','stamp',1)`); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM ai_receipts`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if ok, err := s.Setting("unrelated", &n); !ok || err != nil || n != 123 {
		t.Fatal(n, err)
	}
}
