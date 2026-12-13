package walkie

import (
	"os"
	"testing"
	"time"
)

func TestAgyRenderFromFile(t *testing.T) {
	db := os.Getenv("AGY_TEST_DB")
	if db == "" {
		t.Skip("AGY_TEST_DB (a copy of an agy conversation database) not set")
	}
	r := newAgyRender(agyConv{ID: "4267dcea-1e0c-488f-b10e-30b1b4597bf7", dbPath: db, Cwd: `C:\Users\User\src\d0m1.com`, Bypass: true})
	t0 := time.Now()
	if _, err := r.update(); err != nil {
		t.Fatal(err)
	}
	t.Logf("first read %v, %d bytes, %d pending, status %s", time.Since(t0), len(r.text()), len(r.pending), r.status())
	t1 := time.Now()
	_, _ = r.update()
	t.Logf("second read %v", time.Since(t1))
	_ = os.WriteFile(os.Getenv("AGY_TEST_OUT"), r.text(), 0o644)
}
