package manifest

import "testing"

func TestMemoryBytes(t *testing.T) {
	valid := map[string]int64{
		"128Mi": 134217728, "256M": 256000000, "1.5Gi": 1610612736, "1048576": 1048576, "64k": 64000,
	}
	for in, want := range valid {
		if got, err := memoryBytes(in); err != nil || got != want {
			t.Errorf("memoryBytes(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-1Mi", "0", "12Xi", "1e3", "NaN", "Mi", "1 Mi", "0.1", "99999999999Ti"} {
		if got, err := memoryBytes(in); err == nil {
			t.Errorf("memoryBytes(%q) = %d, want an error", in, got)
		}
	}
}

func TestCPUCount(t *testing.T) {
	valid := map[string]string{"500m": "0.5", "1": "1", "0.25": "0.25", "1500m": "1.5", "1m": "0.01"}
	for in, want := range valid {
		if got, err := cpuCount(in); err != nil || got != want {
			t.Errorf("cpuCount(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-1", "0", "0m", "x", "Inf", "1e3", "1\n"} {
		if got, err := cpuCount(in); err == nil {
			t.Errorf("cpuCount(%q) = %q, want an error", in, got)
		}
	}
}
