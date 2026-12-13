package model

import (
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// bytesPerGB: the SCR01's page counts in GB of 1024³ bytes, as carriers do.
const bytesPerGB = 1 << 30

// UsageWindows are the windows Android is asked to count, for the page's last
// reading of the month (its cycle) at time now: the cycle so far, the last three days,
// today and yesterday. Without a cycle from the page, the calendar month.
func UsageWindows(month *pb.UsagePeriod, now time.Time) (cycle, threeDays, today, yesterday [2]time.Time, label string) {
	start, end, ok := CycleInterval(month.GetCycle(), now)
	if !ok {
		start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		end = start.AddDate(0, 1, -1)
	}
	label = month.GetCycle()
	if label == "" {
		label = start.Format("01.02") + "~" + end.Format("01.02")
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	cycle = [2]time.Time{start, now}
	threeDays = [2]time.Time{midnight.AddDate(0, 0, -2), now}
	today = [2]time.Time{midnight, now}
	yesterday = [2]time.Time{midnight.AddDate(0, 0, -1), midnight}
	return
}

// AndroidUsage turns Android's byte counts for UsageWindows into the two periods
// clients show, with the limits the page last gave (month and threeDay may be nil).
func AndroidUsage(cycleBytes, threeDayBytes, todayBytes, yesterdayBytes int64, label string, month, threeDay *pb.UsagePeriod, now time.Time) (*pb.UsagePeriod, *pb.UsagePeriod) {
	gb := func(b int64) float64 { return float64(b) / bytesPerGB }
	monthly := Usage(UsageRaw{
		Cycle: label, UsedGB: gb(cycleBytes),
		MaximumGB: month.GetMaximumGb(), WarningGB: month.GetWarningGb(),
	}, now)
	todayGB, yesterdayGB := gb(todayBytes), gb(yesterdayBytes)
	three := Usage(UsageRaw{
		Cycle: threeDay.GetCycle(), UsedGB: gb(threeDayBytes),
		MaximumGB: threeDay.GetMaximumGb(), WarningGB: threeDay.GetWarningGb(),
		TodayGB: &todayGB, YesterdayGB: &yesterdayGB,
	}, now)
	return monthly, three
}
