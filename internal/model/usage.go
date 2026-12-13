// Package model holds the rules every client shares: how a usage window is read and
// projected, what the signal bars are, and how the SCR01's Wi-Fi is shared.
package model

import (
	"math"
	"strconv"
	"strings"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// UsageRaw is one usage window as the device reports it.
type UsageRaw struct {
	Cycle          string
	UsedGB         float64
	MaximumGB      float64
	WarningGB      float64
	LimitExceeded  bool
	WarningReached bool
	TodayGB        *float64
	YesterdayGB    *float64
}

// Usage turns a raw window into what clients show, at time now.
func Usage(raw UsageRaw, now time.Time) *pb.UsagePeriod {
	cycle := strings.NewReplacer("(", "", ")", "").Replace(raw.Cycle)
	period := &pb.UsagePeriod{
		Available:   true,
		Cycle:       cycle,
		UsedGb:      raw.UsedGB,
		MaximumGb:   raw.MaximumGB,
		WarningGb:   raw.WarningGB,
		OverLimit:   raw.LimitExceeded || (raw.MaximumGB > 0 && raw.UsedGB > raw.MaximumGB),
		OverWarning: raw.WarningReached || (raw.WarningGB > 0 && raw.UsedGB >= raw.WarningGB),
		TodayGb:     raw.TodayGB,
		YesterdayGb: raw.YesterdayGB,
	}
	if raw.MaximumGB > 0 {
		period.RemainingGb = ptr(math.Max(raw.MaximumGB-raw.UsedGB, 0))
	}
	if raw.TodayGB != nil && raw.YesterdayGB != nil {
		rest := raw.UsedGB - *raw.YesterdayGB - *raw.TodayGB
		if rest <= 0.005 {
			rest = 0
		}
		period.EarlierGb = ptr(rest)
	}
	if start, end, ok := CycleInterval(cycle, now); ok {
		duration := end.Sub(start)
		elapsed := now.Sub(start)
		if duration > 0 {
			period.ElapsedFraction = ptr(math.Min(math.Max(elapsed.Seconds()/duration.Seconds(), 0), 1))
		}
		// The pace says little in the cycle's first 12 hours.
		if elapsed >= 12*time.Hour && duration > elapsed {
			period.ProjectedGb = ptr(raw.UsedGB * duration.Seconds() / elapsed.Seconds())
		}
	}
	return period
}

// CycleInterval reads the device's "MM.dd~MM.dd" into dates around now. The end day
// counts in full.
func CycleInterval(cycle string, now time.Time) (start, end time.Time, ok bool) {
	parts := strings.Split(cycle, "~")
	if len(parts) != 2 {
		return
	}
	startMonth, startDay, ok1 := monthDay(parts[0])
	endMonth, endDay, ok2 := monthDay(parts[1])
	if !ok1 || !ok2 {
		return
	}
	loc := now.Location()
	start = time.Date(now.Year(), time.Month(startMonth), startDay, 0, 0, 0, 0, loc)
	if start.After(now.Add(24 * time.Hour)) {
		start = start.AddDate(-1, 0, 0)
	}
	last := time.Date(start.Year(), time.Month(endMonth), endDay, 0, 0, 0, 0, loc)
	if last.Before(start) {
		last = last.AddDate(1, 0, 0)
	}
	return start, last.AddDate(0, 0, 1), true
}

func monthDay(text string) (month, day int, ok bool) {
	fields := strings.FieldsFunc(text, func(r rune) bool { return r < '0' || r > '9' })
	if len(fields) < 2 {
		return 0, 0, false
	}
	month, err1 := strconv.Atoi(fields[0])
	day, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil || month < 1 || month > 12 || day < 1 || day > 31 {
		return 0, 0, false
	}
	return month, day, true
}

func ptr[T any](value T) *T { return &value }
