package collector

import "time"

// trafficUsage retention constants mirror the pruning policy in internal/storage:
// hourly detail rows live for 7 days, daily aggregates for 90 days. The stats
// below therefore only need to scan a bounded window of months.
const (
	usageHourKeepDays     = 7
	usageCollapseDays     = 30
	usageCollapseMaxHosts = 20
)

// trafficUsageStats builds the GET /api/jbox/traffic/usage payload from real
// SQLite traffic tables (traffic_daily + traffic_hourly_detail), matching the
// Open-Box (*TrafficCollector).handleUsage contract.
func (s *Service) trafficUsageStats() map[string]any {
	now := time.Now()
	today := now.Format("2006-01-02")

	var (
		dayRows   int64 // rows in traffic_daily
		dayBytes  int64
		oldestDay string
		newestDay string
	)
	daySet := map[string]struct{}{}
	// Daily aggregates are pruned after 90 days — 4 months covers the window.
	for off := 0; off < 4; off++ {
		month := now.AddDate(0, 0, -30*off).Format("2006-01")
		days, err := s.store.ListTrafficMonth(month)
		if err != nil {
			continue
		}
		for _, d := range days {
			dayRows++
			dayBytes += d.Upload + d.Download
			daySet[d.Day] = struct{}{}
			if oldestDay == "" || d.Day < oldestDay {
				oldestDay = d.Day
			}
			if d.Day > newestDay {
				newestDay = d.Day
			}
		}
	}
	days := int64(len(daySet))

	var (
		hourRows  int64 // rows in traffic_hourly_detail
		hourBytes int64
	)
	hourDaySet := map[string]struct{}{}
	// Detail rows are pruned after 7 days — 2 months is enough.
	for off := 0; off < 2; off++ {
		month := now.AddDate(0, 0, -30*off).Format("2006-01")
		det, err := s.store.ListTrafficMonthDetails(month, false)
		if err != nil {
			continue
		}
		for day, d := range det {
			hourBytes += d.Upload + d.Download
			if _, seen := hourDaySet[day]; !seen {
				hourDaySet[day] = struct{}{}
			}
		}
	}
	for day := range hourDaySet {
		rows, err := s.store.ListTrafficDetailsByDay(day, false)
		if err != nil {
			continue
		}
		hourRows += int64(len(rows))
	}
	hourDays := int64(len(hourDaySet))

	// "old" = daily aggregates older than the collapse window.
	cutoff := now.AddDate(0, 0, -usageCollapseDays).Format("2006-01-02")
	var oldBytes, oldDays int64
	for day := range daySet {
		if day < cutoff {
			oldDays++
			old, err := s.store.ListTrafficMonth(day[:7])
			if err != nil {
				continue
			}
			for _, d := range old {
				if d.Day == day {
					oldBytes += d.Upload + d.Download
				}
			}
		}
	}

	perDay := int64(0)
	if recentDays := days - oldDays; recentDays >= 1 {
		perDay = (dayBytes + hourBytes - oldBytes) / recentDays
	}
	oldPerDay := int64(0)
	if oldDays >= 1 {
		oldPerDay = oldBytes / oldDays
	}
	hourPerDay := int64(0)
	if hourDays >= 1 {
		hourPerDay = hourBytes / hourDays
	}

	return map[string]any{
		"rows":              hourRows,
		"days":              days,
		"bytes":             dayBytes + hourBytes,
		"dayBytes":          dayBytes,
		"hourBytes":         hourBytes,
		"hourDays":          hourDays,
		"oldBytes":          oldBytes,
		"oldDays":           oldDays,
		"perDay":            perDay,
		"oldPerDay":         oldPerDay,
		"hourPerDay":        hourPerDay,
		"hourKeepDays":      usageHourKeepDays,
		"collapseAfterDays": usageCollapseDays,
		"collapseKeepHosts": usageCollapseMaxHosts,
		"oldestDay":         oldestDay,
		"newestDay":         newestDay,
		"today":             today,
	}
}
