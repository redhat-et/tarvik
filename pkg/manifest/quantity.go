package manifest

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
)

var (
	memoryPattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)([kMGT]|[KMGT]i)?$`)
	cpuPattern    = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(m)?$`)
)

const minCPUs = 0.01

var memoryUnits = map[string]float64{
	"": 1, "k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12,
	"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40,
}

// memoryBytes converts a Kubernetes memory value to bytes. Podman reads "M"
// as 1024*1024 and Kubernetes as 1000*1000, so units can't be passed on.
func memoryBytes(s string) (int64, error) {
	match := memoryPattern.FindStringSubmatch(s)
	if match == nil {
		return 0, fmt.Errorf("invalid memory value %q (for example 128Mi)", s)
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid memory value %q", s)
	}
	bytes := math.Round(number * memoryUnits[match[2]])
	if bytes < 1 || bytes >= math.MaxInt64 {
		return 0, fmt.Errorf("memory value %q is out of range", s)
	}
	return int64(bytes), nil
}

// cpuCount converts a Kubernetes CPU value to the number for podman --cpus.
func cpuCount(s string) (string, error) {
	match := cpuPattern.FindStringSubmatch(s)
	if match == nil {
		return "", fmt.Errorf("invalid CPU value %q (for example 500m)", s)
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return "", fmt.Errorf("invalid CPU value %q", s)
	}
	if match[2] == "m" {
		number /= 1000
	}
	if number <= 0 {
		return "", fmt.Errorf("CPU value %q must be more than 0", s)
	}
	// The kernel doesn't accept less than 1 ms per 100 ms.
	number = max(number, minCPUs)
	return strconv.FormatFloat(number, 'f', -1, 64), nil
}
