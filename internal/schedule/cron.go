package schedule

import "jijm/internal/cron"

type Cron = cron.Cron

func Parse(expression, zone string) (Cron, error) {
	return cron.Parse(expression, zone)
}
