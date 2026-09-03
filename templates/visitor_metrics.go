package templates

import "fmt"

func TrafficShare(count, total int) string {
	if total <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", float64(count)*100/float64(total))
}

func ViewsPerVisitor(views, visitors int) string {
	if visitors <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.2f", float64(views)/float64(visitors))
}

func MetricChange(current, previous int, unit string) string {
	change := fmt.Sprintf("%+d%s", current-previous, unit)
	if previous == 0 {
		return change + " · no non-zero baseline"
	}
	return fmt.Sprintf("%s · %+.1f%%", change, float64(current-previous)*100/float64(previous))
}

func MetricChangeClass(current, previous int) string {
	if current > previous {
		return "stat-delta up"
	}
	if current < previous {
		return "stat-delta down"
	}
	return "stat-delta neutral"
}
