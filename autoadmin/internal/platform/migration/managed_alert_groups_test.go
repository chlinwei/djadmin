package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestManagedAlertGroupsMigration(t *testing.T) {
	for _, dialect := range []string{"mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("ALERT_GROUP_MIGRATION_" + strings.ToUpper(dialect) + "_DSN")
			if dsn == "" {
				t.Skip("set the alert group migration DSN for this dialect")
			}
			driver, jsonType := "mysql", "json"
			if dialect == "postgres" {
				driver, jsonType = "pgx", "jsonb"
			}
			db, err := sql.Open(driver, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			// MySQL cannot refer to the same temporary table twice in one statement.
			table := "test_alert_groups_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			exec := func(statement string) {
				t.Helper()
				if _, err := db.ExecContext(ctx, strings.ReplaceAll(statement, "monitor_managed_alert_draft", table)); err != nil {
					t.Fatal(err)
				}
			}
			exec("CREATE TABLE monitor_managed_alert_draft (id bigint PRIMARY KEY, rules " + jsonType + " NOT NULL)")
			defer func() {
				cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := db.ExecContext(cleanup, "DROP TABLE "+table); err != nil {
					t.Error(err)
				}
			}()
			const populated = `[{"id":"a","group":"系统","enabled":false,"interval_seconds":15},{"id":"b","group":"系统","enabled":true,"interval_seconds":60},{"id":"c","group":"系统","enabled":true,"interval_seconds":45},{"id":"d","group":"Other","enabled":false,"interval_seconds":30}]`
			exec("INSERT INTO monitor_managed_alert_draft VALUES (1, '" + populated + "'), (2, '[]')")
			exec(readRepoFile(t, "db/migrations/"+dialect+"/000076_managed_alert_groups.up.sql"))
			for _, row := range []struct {
				id     string
				groups map[string]int
			}{{"1", map[string]int{"系统": 45, "Other": 30}}, {"2", map[string]int{}}} {
				var raw []byte
				if err := db.QueryRowContext(ctx, "SELECT rules FROM "+table+" WHERE id="+row.id).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				var draft struct {
					Rules  []json.RawMessage
					Groups []struct {
						ID, Name        string
						IntervalSeconds int `json:"interval_seconds"`
					}
				}
				if err := json.Unmarshal(raw, &draft); err != nil || draft.Rules == nil || draft.Groups == nil {
					t.Fatalf("invalid draft after migration: %s (%v)", raw, err)
				}
				got := make(map[string]int)
				for _, group := range draft.Groups {
					if _, err := uuid.Parse(group.ID); err != nil {
						t.Fatalf("invalid group ID: %q", group.ID)
					}
					got[group.Name] = group.IntervalSeconds
				}
				if !reflect.DeepEqual(got, row.groups) || (row.id == "1" && len(draft.Rules) != 4) {
					t.Fatalf("unexpected migrated draft: %s", raw)
				}
			}
			exec(readRepoFile(t, "db/migrations/"+dialect+"/000076_managed_alert_groups.down.sql"))
			var raw []byte
			if err := db.QueryRowContext(ctx, "SELECT rules FROM "+table+" WHERE id=1").Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var restored, original []map[string]any
			if err := json.Unmarshal(raw, &restored); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(populated), &original); err != nil || !reflect.DeepEqual(restored, original) {
				t.Fatalf("migration rollback did not preserve draft rules: %s", raw)
			}
		})
	}
}
