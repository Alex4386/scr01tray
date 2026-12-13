package model

import (
	"strconv"
	"strings"
)

// Newer reports whether candidate is a newer version than current: dotted numbers
// with an optional pre-release suffix, such as 0.2.0 or 0.3.0-beta.1. A pre-release
// comes before its release. "dev" and anything unreadable are never newer, and
// anything is newer than them.
func Newer(candidate, current string) bool {
	a, preA, okA := parseVersion(candidate)
	b, preB, okB := parseVersion(current)
	if !okA {
		return false
	}
	if !okB {
		return true
	}
	for i := range 3 {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	switch {
	case preA == preB:
		return false
	case preA == "":
		return true
	case preB == "":
		return false
	default:
		return preReleaseAfter(preA, preB)
	}
}

// preReleaseAfter compares pre-release suffixes as semver does: dot-separated parts,
// numbers as numbers (beta.10 after beta.9), numbers before words, more parts after fewer.
func preReleaseAfter(a, b string) bool {
	partsA, partsB := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(partsA) && i < len(partsB); i++ {
		x, y := partsA[i], partsB[i]
		if x == y {
			continue
		}
		nx, errX := strconv.Atoi(x)
		ny, errY := strconv.Atoi(y)
		switch {
		case errX == nil && errY == nil:
			return nx > ny
		case errX == nil:
			return false
		case errY == nil:
			return true
		default:
			return x > y
		}
	}
	return len(partsA) > len(partsB)
}

func parseVersion(text string) ([3]int, string, bool) {
	var parts [3]int
	text = strings.TrimPrefix(strings.TrimSpace(text), "v")
	text, pre, _ := strings.Cut(text, "-")
	fields := strings.Split(text, ".")
	if len(fields) == 0 || len(fields) > 3 {
		return parts, "", false
	}
	for i, field := range fields {
		n, err := strconv.Atoi(field)
		if err != nil || n < 0 {
			return parts, "", false
		}
		parts[i] = n
	}
	return parts, pre, true
}
