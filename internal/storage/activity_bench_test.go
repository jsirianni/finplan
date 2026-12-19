package storage

import (
	"path/filepath"
	"testing"

	"finplan/internal/testutil"
)

// Use a file so each sample includes SQLite journal and pool costs.
func BenchmarkActivityStorage(b *testing.B) {
	for _, scenario := range []string{"append", "steady", "cleanup"} {
		b.Run(scenario, func(b *testing.B) {
			db, err := Open(filepath.Join(b.TempDir(), "keys.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer testutil.Close(b, db)
			_, secret, err := db.CreateAPIKey(b.Context(), "benchmark", PlansRead, 900, allowIssue)
			if err != nil {
				b.Fatal(err)
			}
			s, _, err := db.ForAPIKey(b.Context(), secret)
			if err != nil {
				b.Fatal(err)
			}
			if scenario != "append" {
				_, err = db.db.ExecContext(b.Context(), `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10000)
 INSERT INTO api_key_activity SELECT owner_id,i,id,created_at,'listPlans',200 FROM api_keys CROSS JOIN n;
 UPDATE users SET activity_seq=10000`)
				if err != nil {
					b.Fatal(err)
				}
			}
			before := db.db.Stats()
			b.ReportAllocs()
			for b.Loop() {
				if scenario == "cleanup" {
					err = db.CleanupAPIKeys(b.Context())
				} else {
					err = s.RecordAPIKeyUse(b.Context(), ListPlans, 200)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
			after := db.db.Stats()
			b.ReportMetric(float64(after.WaitCount-before.WaitCount), "waits")
			b.ReportMetric(float64(after.WaitDuration-before.WaitDuration), "wait-ns")
			var count int
			if err = db.db.QueryRowContext(b.Context(), "SELECT count(*) FROM api_key_activity").Scan(&count); err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(count), "retained")
		})
	}
}
