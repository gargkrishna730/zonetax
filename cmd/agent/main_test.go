package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/gargkrishna730/zonetax/internal/conntrack"
	"github.com/gargkrishna730/zonetax/internal/metrics"
)

func TestByteAccountingState(t *testing.T) {
	off := conntrack.Flow{OrigBytes: -1, ReplyBytes: -1}
	on := conntrack.Flow{OrigBytes: 0, ReplyBytes: 0}
	cases := []struct {
		name  string
		flows []conntrack.Flow
		want  int
	}{
		{"empty table tells us nothing", nil, accountingUnknown},
		{"all flows without bytes", []conntrack.Flow{off, off}, accountingOff},
		{"any flow with bytes", []conntrack.Flow{off, on}, accountingOn},
	}
	for _, c := range cases {
		if got := byteAccountingState(c.flows); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// The gauge must reflect the last known state, and an empty sample must not overwrite it.
func TestAccountingTrackerSetsGauge(t *testing.T) {
	restoreAccounting(t)
	acctSysctlPath = filepath.Join(t.TempDir(), "missing") // force the flow-based fallback
	metrics.ByteAccountingEnabled.Set(accountingUnknown)
	a := &accountingTracker{last: accountingUnknown}

	a.observe([]conntrack.Flow{{OrigBytes: -1, ReplyBytes: -1}})
	if got := testutil.ToFloat64(metrics.ByteAccountingEnabled); got != accountingOff {
		t.Fatalf("gauge = %v after accounting-off sample, want 0", got)
	}
	a.observe(nil)
	if got := testutil.ToFloat64(metrics.ByteAccountingEnabled); got != accountingOff {
		t.Fatalf("gauge = %v after empty sample, want it to stay 0", got)
	}
	a.observe([]conntrack.Flow{{OrigBytes: 5, ReplyBytes: 5}})
	if got := testutil.ToFloat64(metrics.ByteAccountingEnabled); got != accountingOn {
		t.Fatalf("gauge = %v after accounting-on sample, want 1", got)
	}
}

// The sysctl wins over flows: a fresh install whose live flows all predate the sysctl (so carry
// no bytes) is "on", and a node switched off at runtime is "off" even if old flows have bytes.
func TestAccountingTrackerPrefersSysctl(t *testing.T) {
	restoreAccounting(t)
	path := filepath.Join(t.TempDir(), "nf_conntrack_acct")
	acctSysctlPath = path
	write := func(v string) {
		if err := os.WriteFile(path, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("1\n")
	a := &accountingTracker{last: accountingUnknown}
	if got := a.observe([]conntrack.Flow{{OrigBytes: -1, ReplyBytes: -1}}); got != accountingOn {
		t.Errorf("sysctl=1 with byte-less old flows: got %d, want on", got)
	}
	write("0\n")
	if got := a.observe([]conntrack.Flow{{OrigBytes: 9, ReplyBytes: 9}}); got != accountingOff {
		t.Errorf("sysctl=0 with old counted flows: got %d, want off", got)
	}
	if got := testutil.ToFloat64(metrics.ByteAccountingEnabled); got != accountingOff {
		t.Errorf("gauge = %v, want 0", got)
	}
}

// restoreAccounting puts the package-level sysctl path and gauge back after a test.
func restoreAccounting(t *testing.T) {
	t.Helper()
	orig := acctSysctlPath
	t.Cleanup(func() {
		acctSysctlPath = orig
		metrics.ByteAccountingEnabled.Set(accountingUnknown)
	})
}
