package main

import (
	"fmt"
	"math"
	"time"
)

func formatBytes(n int64) string {
	if n < 0 {
		return "0 B"
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB", "EB"}
	value := float64(n)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	label := units[unit-1]
	switch {
	case value >= 100:
		return fmt.Sprintf("%.0f %s", value, label)
	case value >= 10:
		return fmt.Sprintf("%.1f %s", value, label)
	default:
		return fmt.Sprintf("%.2f %s", value, label)
	}
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return "<1s"
	}
	total := int64(math.Round(d.Seconds()))
	if total < 60 {
		return fmt.Sprintf("%ds", total)
	}
	if total < 3600 {
		return fmt.Sprintf("%dm %ds", total/60, total%60)
	}
	return fmt.Sprintf("%dh %dm", total/3600, (total%3600)/60)
}

func formatETA(remaining int64, speed float64) string {
	if speed <= 0 || remaining <= 0 {
		return "—"
	}
	seconds := float64(remaining) / speed
	if math.IsInf(seconds, 0) || math.IsNaN(seconds) {
		return "—"
	}
	if seconds > 99*3600*24 {
		return ">99d"
	}
	return formatDuration(time.Duration(seconds * float64(time.Second)))
}

// truncateLeft keeps the end of s (usually the file name and extension) and
// prefixes it with an ellipsis when it does not fit in max cells.
func truncateLeft(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return "…" + string(runes[len(runes)-(max-1):])
}

// truncateRight keeps the start of s and appends an ellipsis when needed.
func truncateRight(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(runes[:max-1]) + "…"
}
