//go:build !windows

package walkie

import "testing"

func TestEtimeSecs(t *testing.T) {
	if etimeSecs("08:51:44") != 8*3600+51*60+44 || etimeSecs("2-01:00:05") != 2*86400+3605 || etimeSecs("02:05") != 125 {
		t.Fatal("etime")
	}
}
